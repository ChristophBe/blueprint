package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// An allow_failure step that failed on its own and finished before the
// cancellation arrived between two steps keeps its recorded failure.
func TestFinishedAllowedFailureIsKeptWhenCancelArrivesBetweenSteps(t *testing.T) {
	const yaml = `
name: w
steps:
  - {id: a, run: one}
  - {id: b, run: two, allow_failure: true}
  - {id: c, run: three}
`
	ctx, cancel := context.WithCancel(context.Background())
	ex := &scriptExec{ctxFn: func(_ context.Context, c call) (string, error) {
		if c.command == "two" {
			cancel() // arrives after the step failed by itself
			return "", errors.New("exit status 1")
		}
		return "", nil
	}}
	st := &memStore{}
	prev, err := Engine{Exec: ex, Store: st}.Run(ctx, wf(t, yaml), nil)
	if !errors.Is(err, context.Canceled) || prev.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	if b, _ := prev.Step("b"); b.Status != store.Failed {
		t.Fatalf("b = %+v, want its allowed failure kept", b)
	}
	ex2 := &scriptExec{}
	run, err := Engine{Exec: ex2, Store: storeOf(prev)}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex2), ","); got != "three" {
		t.Errorf("calls = %s, want three", got)
	}
}

// A run that failed before its defer was registered has nothing to undo: the
// unregistered defer did not run, so the run can be resumed.
func TestResumeAfterFailureBeforeTheDeferStep(t *testing.T) {
	const yaml = `
name: w
steps:
  - {id: a, run: one}
  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}
  - {id: b, run: two}
`
	ex := &fakeExec{fail: map[string]error{"one": errors.New("exit status 1")}}
	prev, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, yaml), nil)
	if err == nil || prev.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	ex2 := &scriptExec{}
	run, err := Engine{Exec: ex2, Store: storeOf(prev)}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex2), ","); got != "one,two,cleanup" {
		t.Errorf("calls = %s", got)
	}
}

func TestDeferRan(t *testing.T) {
	tests := []struct {
		status string
		want   bool
	}{
		{store.Pending, false}, {store.Skipped, false},
		{store.Running, true}, {store.Success, true}, {store.Failed, true},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			res := store.StepResult{Status: tt.status, Deferred: []store.StepResult{{Status: store.Skipped}}}
			if got := deferRan(res); got != tt.want {
				t.Errorf("deferRan(%s) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}

// A resumed run keeps its stored name and ignores the name override; a
// set_name step that finished is not run again, one that is re-run renames.
func TestResumeNameWithSetNameInKeptAndRerunSteps(t *testing.T) {
	const yaml = `
name: w
steps:
  - {id: a, run: one, set_name: 'first'}
  - {id: b, run: two, set_name: 'second'}
`
	prev, _ := stoppedRun(t, yaml, "two", Engine{RunName: "mine"})
	if prev.Name != "mine" {
		t.Fatalf("name = %q", prev.Name)
	}
	run, err := Engine{Exec: &scriptExec{}, Store: storeOf(prev), RunName: "ignored"}.Resume(context.Background(), wf(t, yaml), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	// the override is ignored on resume, so the re-run set_name takes effect
	if run.Name != "second" {
		t.Errorf("name = %q, want second", run.Name)
	}
}

// wrapper matches a kill only through its own Is, not through Unwrap.
type killWrapper struct{}

func (killWrapper) Error() string        { return "wrapper" }
func (killWrapper) Is(target error) bool { return target == context.Canceled }
func (killWrapper) Unwrap() error        { return errors.New("real") }

func TestIsKillChecksTheOuterErrorFirst(t *testing.T) {
	if !isKill(killWrapper{}) {
		t.Error("a wrapper that is a kill through its own Is must be a kill")
	}
}
