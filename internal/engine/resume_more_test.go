package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// stopOn cancels ctx when command runs and reports the cancellation like a
// killed process; every command in fail fails with an ordinary error.
func stopOn(command string, cancel context.CancelFunc, fail ...string) *scriptExec {
	return &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		for _, f := range fail {
			if c.command == f {
				return "", errors.New("exit status 1")
			}
		}
		if c.command == command {
			cancel()
			return "", ctx.Err()
		}
		return "", nil
	}}
}

// runStopping runs yaml on st, stopping the run when command runs.
func runStopping(t *testing.T, st *memStore, yaml, command string, fail ...string) (store.Run, *scriptExec) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ex := stopOn(command, cancel, fail...)
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(wf(t, calleeYAML))}.Run(ctx, wf(t, yaml), nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	return run, ex
}

func TestResumeKeepsSkippedAndAllowedFailures(t *testing.T) {
	yaml := `
name: w
steps:
  - {id: s, run: skipped, when: '{{ eq "a" "b" }}'}
  - {id: f, run: flaky, allow_failure: true}
  - {id: c, run: stopme}
  - {id: z, run: last}
`
	prev, _ := runStopping(t, &memStore{}, yaml, "stopme", "flaky")
	if prev.Steps[0].Status != store.Skipped || prev.Steps[1].Status != store.Failed {
		t.Fatalf("steps = %+v", prev.Steps)
	}
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: storeOf(prev)}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "stopme,last" {
		t.Errorf("calls = %s, the skipped and the allowed failure must not run again", got)
	}
}

func TestResumeStartsAStoppedParallelStepAgain(t *testing.T) {
	yaml := `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: x, run: px}
        - {id: y, run: py}
  - {id: e, run: end}
`
	ctx, cancel := context.WithCancel(context.Background())
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "px" {
			cancel()
			return "", ctx.Err()
		}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	prev, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, wf(t, yaml), nil)
	if !errors.Is(err, context.Canceled) || prev.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	ex2 := &syncExec{}
	run, err := Engine{Exec: ex2, Store: storeOf(prev)}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(ex2.started(), ","); got != "px,py,end" && got != "py,px,end" {
		t.Errorf("calls = %s, both branches must run from their start", got)
	}
}

func TestResumeStartsAStoppedCallAgainAsANewChild(t *testing.T) {
	yaml := "name: caller\nsteps:\n  - {id: c, call: callee, with: {tag: t}}\n  - {id: e, run: end}"
	st := &memStore{}
	prev, _ := runStopping(t, st, yaml, "echo two")
	oldChild := ""
	for _, r := range st.saves {
		if r.Parent == prev.ID {
			oldChild = r.ID
		}
	}
	if oldChild == "" {
		t.Fatal("no child run was saved")
	}
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(wf(t, calleeYAML))}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "echo one t fast,echo two,end" {
		t.Errorf("calls = %s, the child must run from its first step", got)
	}
	children := map[string]bool{}
	for _, r := range st.saves {
		if r.Parent == prev.ID {
			children[r.ID] = true
		}
	}
	if len(children) != 2 {
		t.Errorf("child runs = %v, want a new one next to %s", children, oldChild)
	}
	if old, _ := savedRun(st, oldChild); old.Status != store.Stopped {
		t.Errorf("the old child = %s, it must stay as stored", old.Status)
	}
}

// Defers in a loop iteration unwind when the run is stopped: only the
// top-level defers stay pending, because a resume registers those again.
func TestStopUnwindsDefersInsideALoop(t *testing.T) {
	yaml := `
name: w
steps:
  - {id: top, defer: {steps: [{id: tc, run: top-cleanup}]}}
  - id: l
    loop:
      max: 2
      steps:
        - {id: d, defer: {steps: [{id: c, run: loop-cleanup}]}}
        - {id: s, run: work}
`
	run, ex := runStopping(t, &memStore{}, yaml, "work")
	if got := strings.Join(cmds(ex), ","); got != "work,loop-cleanup" {
		t.Errorf("calls = %s", got)
	}
	if run.Steps[0].Deferred[0].Status != store.Pending {
		t.Errorf("top-level defer = %+v, want it pending", run.Steps[0])
	}
}

func TestResumeStaleRun(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, resumeFlow, "two")
	prev.Status, prev.Error, prev.Stale = store.Running, "", true // its process died
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: storeOf(prev)}.Resume(context.Background(), wf(t, resumeFlow), prev)
	if err != nil || run.Status != store.Success || run.Stale {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "two,three,cleanup" {
		t.Errorf("calls = %s", got)
	}
}

func TestStopTwiceKeepsEarlierResults(t *testing.T) {
	yaml := "name: w\nrun_name: my job\nsteps: [{id: a, run: one}, {id: b, run: two}, {id: c, run: three}]"
	st := &memStore{}
	prev, _ := runStopping(t, st, yaml, "two")

	ctx, cancel := context.WithCancel(context.Background())
	ex2 := stopOn("three", cancel)
	second, err := Engine{Exec: ex2, Store: st}.Resume(ctx, wf(t, yaml), prev)
	if !errors.Is(err, context.Canceled) || second.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", second, err)
	}
	if got := strings.Join(cmds(ex2), ","); got != "two,three" {
		t.Errorf("second run = %s", got)
	}

	ex3 := &scriptExec{}
	run, err := Engine{Exec: ex3, Store: st}.Resume(context.Background(), wf(t, yaml), second)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex3), ","); got != "three" {
		t.Errorf("third run = %s, finished steps must be kept", got)
	}
	if run.Name != "my job" || run.ID != prev.ID {
		t.Errorf("name = %q id = %q", run.Name, run.ID)
	}
}

// A cancelled context only stops the run when the step reports the kill; any
// other step error is a failure, with its defers run.
func TestStopDecision(t *testing.T) {
	tests := []struct {
		name       string
		stepErr    func(ctx context.Context) error
		wantStatus string
		wantClean  bool
	}{
		{"kill", func(ctx context.Context) error { return ctx.Err() }, store.Stopped, false},
		{"other error", func(context.Context) error { return errors.New("boom") }, store.Failed, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
				if c.command == "work" {
					cancel()
					return "", tt.stepErr(ctx)
				}
				return "", nil
			}}
			w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}")
			run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil)
			if err == nil || run.Status != tt.wantStatus || run.Error == "" {
				t.Errorf("run = %+v err = %v, want %s with an error", run, err, tt.wantStatus)
			}
			if ran := count(ex.calls, "cleanup") == 1; ran != tt.wantClean {
				t.Errorf("cleanup ran = %v, want %v", ran, tt.wantClean)
			}
		})
	}
}

func TestResumeRefusedWhenUnsafe(t *testing.T) {
	ex := &fakeExec{fail: map[string]error{"two": errors.New("exit status 1")}}
	failed, _ := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, resumeFlow), nil)
	stopped, _ := runStopping(t, &memStore{}, resumeFlow, "two")
	live := stopped.Clone()
	live.Status = store.Running // alive: not stale

	loopFlow := "name: w\nsteps:\n  - {id: l, loop: {max: 2, steps: [{id: s, run: work}]}}"
	loopStopped, _ := runStopping(t, &memStore{}, loopFlow, "work")
	changedLoop := strings.Replace(loopFlow, "work", "other", 1)

	tests := []struct {
		name string
		prev store.Run
		yaml string
		want string
	}{
		{"failed run whose defers ran", failed, resumeFlow, "already ran"},
		{"live run", live, resumeFlow, "cannot be resumed"},
		{"changed loop body", loopStopped, changedLoop, "changed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &scriptExec{}
			run, err := Engine{Exec: ex, Store: storeOf(tt.prev)}.Resume(context.Background(), wf(t, tt.yaml), tt.prev)
			if err == nil || !strings.Contains(err.Error(), tt.want) || run.ID != "" || len(ex.calls) != 0 {
				t.Errorf("run = %+v err = %v calls = %v", run, err, ex.calls)
			}
		})
	}
}

func TestSecondResumeIsRefusedWhileTheFirstHoldsTheClaim(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, resumeFlow, "two")
	st := storeOf(prev)
	unlock, err := st.Lock(prev.ID) // a resume in progress
	if err != nil {
		t.Fatal(err)
	}
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: st}.Resume(context.Background(), wf(t, resumeFlow), prev)
	if err == nil || run.ID != "" || len(ex.calls) != 0 {
		t.Errorf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
	unlock()
	if run, err = (Engine{Exec: ex, Store: st}).Resume(context.Background(), wf(t, resumeFlow), prev); err != nil || run.Status != store.Success {
		t.Errorf("after the claim ended: run = %+v err = %v", run, err)
	}
	// once restarted the run is alive, so a late second resume is refused
	late := prev.Clone()
	late.Status = store.Running
	st.saves = append(st.saves, late)
	if _, err := (Engine{Exec: &scriptExec{}, Store: st}).Resume(context.Background(), wf(t, resumeFlow), prev); err == nil {
		t.Error("a resume of a live run must be refused")
	}
}
