package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

const fixOld = "name: w\nsteps: [{id: a, run: one}, {id: b, run: broken}, {id: z, run: three}]"

// failedAt runs yaml with command failing and returns the failed run.
func failedAt(t *testing.T, yaml, command string) store.Run {
	t.Helper()
	ex := &fakeExec{fail: map[string]error{command: errors.New("exit status 1")}}
	prev, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, yaml), nil)
	if err == nil || prev.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	return prev
}

// commands lists the commands the fake executed.
func commands(ex *fakeExec) []string {
	var got []string
	for _, c := range ex.calls {
		got = append(got, c.command)
	}
	return got
}

func TestResumeFix(t *testing.T) {
	const removedOld = "name: w\nsteps: [{id: a, run: one}, {id: b, run: two}, {id: c, run: broken}]"
	tests := []struct {
		name      string
		old       string
		yaml      string
		wantErr   string
		wantCalls string
	}{
		{"fixed step runs again", fixOld, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]", "", "fixed,three"},
		{"unchanged workflow", fixOld, fixOld, "", "broken,three"},
		{"step added after the failure", fixOld, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}, {id: y, run: four}]", "", "fixed,three,four"},
		{"step removed after the failure", fixOld, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}]", "", "fixed"},
		{"step inserted before the failed one", fixOld, "name: w\nsteps: [{id: a, run: one}, {id: n, run: new}, {id: b, run: broken}]", "", "new,broken"},
		{"allow_failure added to the failed step does not keep the failure", fixOld, "name: w\nsteps: [{id: a, run: one}, {id: b, run: broken, allow_failure: true}, {id: z, run: three}]", "", "broken,three"},
		{"failed step turned into a defer", fixOld, "name: w\nsteps: [{id: a, run: one}, {id: b, defer: {steps: [{id: c, run: cleanup}]}}, {id: z, run: three}]", "", "three,cleanup"},
		{"skipped step is kept", "name: w\nsteps: [{id: a, run: skipped, when: '{{ eq \"a\" \"b\" }}'}, {id: b, run: broken}]", "name: w\nsteps: [{id: a, run: skipped, when: '{{ eq \"a\" \"b\" }}'}, {id: b, run: fixed}]", "", "fixed"},
		{"finished step changed", fixOld, "name: w\nsteps: [{id: a, run: changed}, {id: b, run: fixed}, {id: z, run: three}]", "step 1 (\"a\") already ran and must stay as it was", ""},
		{"finished step id changed", fixOld, "name: w\nsteps: [{id: x, run: one}, {id: b, run: fixed}, {id: z, run: three}]", "step 1 (\"a\") already ran and must stay as it was", ""},
		{"first finished step removed", fixOld, "name: w\nsteps: [{id: b, run: fixed}, {id: z, run: three}]", "step 1 (\"a\") already ran and must stay as it was", ""},
		{"last finished step removed", removedOld, "name: w\nsteps: [{id: a, run: one}]", "step 2 (\"b\") already ran and was removed", ""},
		{"vars changed", fixOld, "name: w\nvars: {k: v}\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]", "params, vars, run_name or agent changed", ""},
		{"agent changed", fixOld, "name: w\nagent: other\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]", "params, vars, run_name or agent changed", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev := failedAt(t, tt.old, "broken")
			ex := &fakeExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev), Fix: true}.Resume(context.Background(), wf(t, tt.yaml), prev)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || run.ID != "" || len(ex.calls) != 0 {
					t.Fatalf("run = %+v err = %v calls = %v, want %q", run, err, ex.calls, tt.wantErr)
				}
				return
			}
			if err != nil || run.Status != store.Success {
				t.Fatalf("run = %+v err = %v", run, err)
			}
			if got := strings.Join(commands(ex), ","); got != tt.wantCalls {
				t.Errorf("calls = %s, want %s", got, tt.wantCalls)
			}
			if a, _ := run.Step("a"); a.Output != prev.Steps[0].Output || a.Status != prev.Steps[0].Status {
				t.Errorf("kept step = %+v, was %+v", a, prev.Steps[0])
			}
		})
	}
}

// Without --fix the same edit is refused.
func TestResumeWithoutFixRefusesTheChange(t *testing.T) {
	prev := failedAt(t, fixOld, "broken")
	changed := wf(t, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]")
	run, err := Engine{Exec: &fakeExec{}, Store: storeOf(prev)}.Resume(context.Background(), changed, prev)
	if err == nil || !strings.Contains(err.Error(), "changed since") || run.ID != "" {
		t.Errorf("run = %+v err = %v", run, err)
	}
}

// A failed allow_failure step is kept when it is unchanged and runs again when
// it was edited.
func TestResumeFixAllowFailureStep(t *testing.T) {
	const old = "name: w\nsteps: [{id: a, run: broken, allow_failure: true}, {id: b, run: two}, {id: c, run: bad}]"
	tests := []struct {
		name      string
		yaml      string
		wantCalls string
	}{
		{"unchanged is kept", "name: w\nsteps: [{id: a, run: broken, allow_failure: true}, {id: b, run: two}, {id: c, run: fixed}]", "fixed"},
		{"changed runs again", "name: w\nsteps: [{id: a, run: broken2, allow_failure: true}, {id: b, run: two}, {id: c, run: fixed}]", "broken2,two,fixed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &fakeExec{fail: map[string]error{"broken": errors.New("exit status 1"), "bad": errors.New("exit status 1")}}
			prev, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, old), nil)
			if err == nil || prev.Status != store.Failed {
				t.Fatalf("run = %+v err = %v", prev, err)
			}
			ex = &fakeExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev), Fix: true}.Resume(context.Background(), wf(t, tt.yaml), prev)
			if err != nil || run.Status != store.Success {
				t.Fatalf("run = %+v err = %v", run, err)
			}
			if got := strings.Join(commands(ex), ","); got != tt.wantCalls {
				t.Errorf("calls = %s, want %s", got, tt.wantCalls)
			}
		})
	}
}

// A run that stopped (also at a gate or inside a loop, parallel or call step)
// is fixed like a failed one: the cut-off step and everything after it run again.
func TestResumeFixStoppedRuns(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: w, run: inner}]")
	tests := []struct {
		name      string
		old       string
		stopAt    string
		yaml      string
		wantCalls []string
	}{
		{"stopped run", "name: w\nsteps: [{id: a, run: one}, {id: b, run: two}, {id: z, run: three}]", "two",
			"name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]", []string{"fixed", "three"}},
		{"loop cut off", "name: w\nsteps: [{id: l, loop: {max: 2, steps: [{id: s, run: work}]}}]", "work",
			"name: w\nsteps: [{id: l, loop: {max: 1, steps: [{id: s, run: fixed}]}}]", []string{"fixed"}},
		{"nested step of a parallel step edited", "name: w\nsteps: [{id: a, run: one}, {id: p, parallel: {steps: [{id: x, run: work}, {id: y, run: no, when: '{{ eq \"a\" \"b\" }}'}]}}]", "work",
			"name: w\nsteps: [{id: a, run: one}, {id: p, parallel: {steps: [{id: x, run: fixed}, {id: y, run: no, when: '{{ eq \"a\" \"b\" }}'}]}}]", []string{"fixed"}},
		{"call cut off", "name: w\nsteps: [{id: a, run: one}, {id: c, call: callee}, {id: z, run: three}]", "inner",
			"name: w\nsteps: [{id: a, run: one}, {id: c, call: callee}, {id: z, run: fixed}]", []string{"inner", "fixed"}},
		{"defer in the kept prefix", "name: w\nsteps: [{id: d, defer: {steps: [{id: c, run: cleanup}]}}, {id: a, run: one}, {id: b, run: work}]", "work",
			"name: w\nsteps: [{id: d, defer: {steps: [{id: c, run: cleanup}]}}, {id: a, run: one}, {id: b, run: fixed}]", []string{"fixed", "cleanup"}},
		{"defer after the cut off step", "name: w\nsteps: [{id: a, run: one}, {id: b, run: work}, {id: d, defer: {steps: [{id: c, run: cleanup}]}}, {id: z, run: three}]", "work",
			"name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: d, defer: {steps: [{id: c, run: cleanup}]}}, {id: z, run: three}]", []string{"fixed", "three", "cleanup"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev, _ := stoppedRun(t, tt.old, tt.stopAt, Engine{Resolver: resolverOf(callee)})
			ex := &fakeExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev), Fix: true, Resolver: resolverOf(callee)}.Resume(context.Background(), wf(t, tt.yaml), prev)
			if err != nil || run.Status != store.Success {
				t.Fatalf("run = %+v err = %v", run, err)
			}
			if got := commands(ex); !slices.Equal(got, tt.wantCalls) {
				t.Errorf("calls = %v, want %v", got, tt.wantCalls)
			}
		})
	}
}

func TestResumeFixAtAGate(t *testing.T) {
	const old = "name: w\nsteps: [{id: a, run: one}, {id: g, input: 'name?'}, {id: b, run: two}]"
	ctx, cancel := context.WithCancel(context.Background())
	prev, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Answers: newBox(), Poll: time.Millisecond,
		OnUpdate: func(r store.Run) {
			if _, ok := r.Waiting(); ok {
				cancel()
			}
		}}.Run(ctx, wf(t, old), nil)
	if !errors.Is(err, context.Canceled) || prev.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	box, ex := newBox(), &fakeExec{}
	run, err := Engine{Exec: ex, Store: storeOf(prev), Answers: box, Poll: time.Millisecond, Fix: true,
		OnUpdate: func(r store.Run) {
			if w, ok := r.Waiting(); ok {
				box.put(w.ID, store.Answer{Text: "bob"})
			}
		}}.Resume(context.Background(), wf(t, strings.Replace(old, "two", "fixed", 1)), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := commands(ex); !slices.Equal(got, []string{"fixed"}) {
		t.Errorf("calls = %v", got)
	}
}

func TestResumeFixUpdatesTheDefinition(t *testing.T) {
	const fixedYAML = "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]"
	prev := failedAt(t, fixOld, "broken")
	fixed := wf(t, fixedYAML)
	run, err := Engine{Exec: &fakeExec{}, Store: storeOf(prev), Fix: true}.Resume(context.Background(), fixed, prev)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := definition(fixed)
	if run.Def != want || run.Def == prev.Def {
		t.Errorf("def = %s, want the new one %s", run.Def, want)
	}
	if defs, _ := stepDefs(fixed.Steps); !slices.Equal(run.StepDefs, defs) {
		t.Errorf("step defs = %v, want %v", run.StepDefs, defs)
	}
	if len(run.Warnings) != 1 || !strings.Contains(run.Warnings[0], "changed workflow") {
		t.Errorf("warnings = %v", run.Warnings)
	}
}

// An unchanged workflow adds no warning, and fixing twice adds it only once.
func TestResumeFixWarnsOnlyAboutAChange(t *testing.T) {
	const second = "name: w\nsteps: [{id: a, run: one}, {id: b, run: broken2}, {id: z, run: three}]"
	const third = "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]"
	prev := failedAt(t, fixOld, "broken")

	same, err := Engine{Exec: &fakeExec{}, Store: storeOf(prev), Fix: true}.Resume(context.Background(), wf(t, fixOld), prev)
	if err != nil || len(same.Warnings) != 0 {
		t.Fatalf("unchanged: run = %+v err = %v", same, err)
	}

	// fix, fail again, fix again: the second fix compares with the new fingerprints
	st := storeOf(prev)
	ex := &fakeExec{fail: map[string]error{"broken2": errors.New("exit status 1")}}
	again, err := Engine{Exec: ex, Store: st, Fix: true}.Resume(context.Background(), wf(t, second), prev)
	if err == nil || again.Status != store.Failed {
		t.Fatalf("second run = %+v err = %v", again, err)
	}
	if defs, _ := stepDefs(wf(t, second).Steps); !slices.Equal(again.StepDefs, defs) {
		t.Errorf("step defs = %v, want %v", again.StepDefs, defs)
	}
	run, err := Engine{Exec: &fakeExec{}, Store: st, Fix: true}.Resume(context.Background(), wf(t, third), again)
	if err != nil || run.Status != store.Success {
		t.Fatalf("third run = %+v err = %v", run, err)
	}
	if len(run.Warnings) != 1 {
		t.Errorf("warnings = %v, want one", run.Warnings)
	}
	// a flaky retry with --fix of the unchanged workflow keeps the single warning
	run.Status = store.Failed
	flaky, err := Engine{Exec: &fakeExec{}, Store: storeOf(run), Fix: true}.Resume(context.Background(), wf(t, third), run)
	if err != nil || len(flaky.Warnings) != 1 {
		t.Errorf("flaky: run = %+v err = %v", flaky, err)
	}
}

func TestResumeFixRefusals(t *testing.T) {
	deferYAML := "name: w\nsteps: [{id: d, defer: {steps: [{id: c, run: cleanup}]}}, {id: a, run: one}, {id: b, run: broken}]"
	tests := []struct {
		name    string
		yaml    string // the stored run
		fixed   string // the workflow to resume with
		prepare func(*store.Run)
		want    string
	}{
		{name: "defers already ran", yaml: deferYAML, fixed: strings.Replace(deferYAML, "broken", "fixed", 1), want: "defer \"d\" already ran"},
		{name: "run without step fingerprints", yaml: fixOld, fixed: fixOld,
			prepare: func(r *store.Run) { r.StepDefs = nil }, want: "no step fingerprints"},
		{name: "step fingerprints of another length", yaml: fixOld, fixed: fixOld,
			prepare: func(r *store.Run) { r.StepDefs = r.StepDefs[:1] }, want: "no step fingerprints"},
		{name: "run without setup fingerprint", yaml: fixOld, fixed: fixOld,
			prepare: func(r *store.Run) { r.Setup = "" }, want: "no step fingerprints"},
		{name: "finished run", yaml: fixOld, fixed: fixOld,
			prepare: func(r *store.Run) { r.Status = store.Success }, want: "cannot be resumed"},
		{name: "run alive elsewhere", yaml: fixOld, fixed: fixOld,
			prepare: func(r *store.Run) { r.Status = store.Running }, want: "cannot be resumed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev := failedAt(t, tt.yaml, "broken")
			if tt.prepare != nil {
				tt.prepare(&prev)
			}
			ex := &fakeExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev), Fix: true}.Resume(context.Background(), wf(t, tt.fixed), prev)
			if err == nil || !strings.Contains(err.Error(), tt.want) || run.ID != "" || len(ex.calls) != 0 {
				t.Errorf("run = %+v err = %v calls = %v, want %q", run, err, ex.calls, tt.want)
			}
		})
	}

	t.Run("a second fix resume of the running run", func(t *testing.T) {
		prev := failedAt(t, fixOld, "broken")
		fixed := wf(t, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]")
		st := storeOf(prev)
		// the first resume only claims the run: it now shows as running
		if _, err := (Engine{Exec: &fakeExec{}, Store: st, Fix: true}).claim(fixed, prev); err != nil {
			t.Fatal(err)
		}
		run, err := Engine{Exec: &fakeExec{}, Store: st, Fix: true}.Resume(context.Background(), fixed, prev)
		if err == nil || !strings.Contains(err.Error(), "cannot be resumed") || run.ID != "" {
			t.Errorf("run = %+v err = %v", run, err)
		}
	})
}
