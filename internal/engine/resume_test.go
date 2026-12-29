package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// stopAt returns an executor that cancels the run (a user stop) when it is asked
// to run command, and fails the command with the context error like a killed process.
func stopAt(command string, cancel context.CancelFunc) *scriptExec {
	return &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if c.command == command {
			cancel()
			return "", ctx.Err()
		}
		return "out of " + c.command, nil
	}}
}

const resumeFlow = `
name: w
vars: {k: v, x: "", obj: ""}
steps:
  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}
  - {id: a, run: one, set: {x: "{{.steps.a.output}}"}, set_json: {obj: '{"n": 1}'}}
  - {id: b, run: two}
  - {id: z, run: three}
`

func stoppedRun(t *testing.T, yaml, command string, e Engine) (store.Run, *scriptExec) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ex := stopAt(command, cancel)
	e.Exec, e.Store = ex, &memStore{}
	run, err := e.Run(ctx, wf(t, yaml), nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	return run, ex
}

func TestResumeContinuesAStoppedRun(t *testing.T) {
	prev, ex := stoppedRun(t, resumeFlow, "two", Engine{RunName: "my job"})
	if got := strings.Join(cmds(ex), ","); got != "one,two" {
		t.Fatalf("before the stop: %s (the defer must not run)", got)
	}

	ex2 := &scriptExec{}
	var seen []store.Run
	e := Engine{Exec: ex2, Store: storeOf(prev), OnUpdate: func(r store.Run) { seen = append(seen, r) }}
	run, err := e.Resume(context.Background(), wf(t, resumeFlow), prev)
	if err != nil || run.Status != store.Success || run.Error != "" {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	// "one" is kept; "two" and "three" run; the defer registered again runs last
	if got := strings.Join(cmds(ex2), ","); got != "two,three,cleanup" {
		t.Errorf("after the resume: %s", got)
	}
	if run.ID != prev.ID || run.Name != "my job" || run.Started != prev.Started {
		t.Errorf("identity lost: %+v", run)
	}
	if run.Vars["k"] != "v" || run.Vars["x"] != "out of one" || fmt.Sprint(run.VarData["obj"]) != "map[n:1]" {
		t.Errorf("vars = %v data = %v", run.Vars, run.VarData)
	}
	if len(seen) == 0 || seen[0].Status != store.Running || seen[0].Error != "" {
		t.Errorf("first snapshot must be running without the old error: %+v", seen)
	}
	if a, _ := run.Step("a"); a.Output != "out of one" || a.Status != store.Success {
		t.Errorf("kept step = %+v", a)
	}
	if d, _ := run.Step("d"); d.Status != store.Success {
		t.Errorf("defer = %+v", d)
	}
}

func TestResumeFailedRunRerunsFailedAndLaterSteps(t *testing.T) {
	plain := "name: w\nsteps: [{id: a, run: one}, {id: b, run: two}, {id: z, run: three}]"
	ex := &fakeExec{fail: map[string]error{"two": errors.New("exit status 1")}}
	prev, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, plain), nil)
	if err == nil || prev.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	if z, _ := prev.Step("z"); z.Status == store.Success {
		t.Fatalf("z = %+v, want it unreached", z)
	}
	ex2 := &fakeExec{}
	run, err := Engine{Exec: ex2, Store: storeOf(prev)}.Resume(context.Background(), wf(t, plain), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	var got []string
	for _, c := range ex2.calls {
		got = append(got, c.command)
	}
	if strings.Join(got, ",") != "two,three" {
		t.Errorf("calls = %v", got)
	}
}

func TestResumeAtAGateTakesTheAnswer(t *testing.T) {
	yaml := "name: w\nsteps: [{id: a, run: one}, {id: g, input: 'name?'}, {id: b, run: two}]"
	ctx, cancel := context.WithCancel(context.Background())
	e := Engine{Exec: &fakeExec{}, Store: &memStore{}, Answers: newBox(), Poll: time.Millisecond,
		OnUpdate: func(r store.Run) {
			if _, ok := r.Waiting(); ok {
				cancel() // the user stops while the question is open
			}
		}}
	prev, err := e.Run(ctx, wf(t, yaml), nil)
	if !errors.Is(err, context.Canceled) || prev.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", prev, err)
	}

	// the question is asked again (an old answer is cleared) and answered now
	box := newBox()
	ex := &fakeExec{}
	run, err := Engine{Exec: ex, Store: storeOf(prev), Answers: box, Poll: time.Millisecond,
		OnUpdate: func(r store.Run) {
			if w, ok := r.Waiting(); ok {
				box.put(w.ID, store.Answer{Text: "bob"})
			}
		}}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if g, _ := run.Step("g"); g.Output != "bob" || g.Status != store.Success {
		t.Errorf("gate = %+v", g)
	}
	if len(ex.calls) != 1 || ex.calls[0].command != "two" {
		t.Errorf("calls = %v", ex.calls)
	}
}

func TestResumeStartsAnUnfinishedLoopAgain(t *testing.T) {
	yaml := "name: w\nsteps:\n  - {id: l, loop: {max: 3, steps: [{id: s, run: work}]}}\n  - {id: e, run: end}"
	n := 0
	ctx, cancel := context.WithCancel(context.Background())
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if n++; n == 2 { // the second iteration
			cancel()
			return "", ctx.Err()
		}
		return "", nil
	}}
	prev, _ := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, wf(t, yaml), nil)
	if prev.Status != store.Stopped || len(prev.Steps[0].Iterations) != 2 {
		t.Fatalf("run = %+v", prev)
	}
	ex2 := &scriptExec{}
	run, err := Engine{Exec: ex2, Store: storeOf(prev)}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex2), ","); got != "work,work,work,end" {
		t.Errorf("calls = %s", got)
	}
	if it := run.Steps[0].Iterations; len(it) != 3 || it[0].Index != 1 {
		t.Errorf("iterations = %+v", it)
	}
}

func TestResumeRefusals(t *testing.T) {
	ok, err := runWith(t, &fakeExec{}, resumeFlow, nil)
	if err != nil {
		t.Fatal(err)
	}
	stopped, _ := stoppedRun(t, resumeFlow, "two", Engine{})
	renamed := stopped.Clone()
	renamed.Steps[1].ID = "other"
	shorter := stopped.Clone()
	shorter.Steps = shorter.Steps[:2]
	tests := []struct {
		name string
		prev store.Run
		want string
	}{
		{"finished run", ok, "cannot be resumed"},
		{"step renamed", renamed, "changed"},
		{"step count", shorter, "changed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &fakeExec{}
			run, err := Engine{Exec: ex, Store: storeOf(tt.prev)}.Resume(context.Background(), wf(t, resumeFlow), tt.prev)
			if err == nil || !strings.Contains(err.Error(), tt.want) || run.ID != "" || len(ex.calls) != 0 {
				t.Errorf("run = %+v err = %v calls = %v", run, err, ex.calls)
			}
		})
	}
}
