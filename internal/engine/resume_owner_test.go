package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const ownerFlow = "name: w\nsteps:\n  - {id: a, run: one}\n  - {id: b, run: two}"

// ownerDeferFlow registers a defer first: if a taken-over engine unwound, it
// would run cleanup and tear down what the resumed run uses.
const ownerDeferFlow = "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: one}\n  - {id: b, run: two}"

// A resume gives the run a new owner. The engine that was paused, not dead,
// notices at its next save and stops: it runs no defer, marks nothing failed and
// writes nothing more, whether its step succeeded or failed, in the middle of
// the run or at its last save.
func TestPausedEngineStopsAfterAResumeTookTheRunOver(t *testing.T) {
	tests := []struct {
		name     string
		takeOver string // the command during which another process resumes the run
		fail     bool   // that command fails
		want     string
	}{
		{"first step", "one", false, "one"},
		{"first step fails", "one", true, "one"},
		{"last step", "two", false, "one,two"},
		{"last step fails", "two", true, "one,two"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &memStore{}
			var atTakeOver, updates, updatesAtTakeOver atomic.Int32
			ex := &scriptExec{}
			ex.fn = func(c call, _ int) (string, error) {
				if c.command != tt.takeOver {
					return "", nil
				}
				atTakeOver.Store(int32(st.takeOver("resumer")))
				updatesAtTakeOver.Store(updates.Load())
				if tt.fail {
					return "", errors.New("boom")
				}
				return "", nil
			}
			e := Engine{Exec: ex, Store: st, OnUpdate: func(store.Run) { updates.Add(1) }}
			run, err := e.Run(context.Background(), wf(t, ownerDeferFlow), nil)
			if !errors.Is(err, store.ErrTakenOver) || !strings.Contains(err.Error(), run.ID) {
				t.Fatalf("err = %v, want store.ErrTakenOver naming run %s", err, run.ID)
			}
			if got := strings.Join(cmds(ex), ","); got != tt.want {
				t.Errorf("calls = %s, want %s (no defer, no step after the takeover)", got, tt.want)
			}
			if got := st.last(); got.Owner != "resumer" || got.Status != store.Running {
				t.Errorf("stored = owner %q status %s, the paused engine overwrote the resumed run", got.Owner, got.Status)
			}
			if got := st.saveCount(); got != int(atTakeOver.Load()) {
				t.Errorf("%d saves, want %d: the engine saved after the takeover", got, atTakeOver.Load())
			}
			if updates.Load() != updatesAtTakeOver.Load() {
				t.Errorf("OnUpdate called %d times, want %d: it was called after the takeover", updates.Load(), updatesAtTakeOver.Load())
			}
		})
	}
}

// A takeover while parallel branches save at the same time stops the whole
// block, runs no defer and leaves the resumed run's state in place.
func TestPausedEngineStopsDuringParallelBranches(t *testing.T) {
	st := &memStore{}
	ex := &scriptExec{}
	var atTakeOver atomic.Int32
	wait := barrier(2)
	ex.ctxFn = func(ctx context.Context, c call) (string, error) {
		if err := wait(ctx); err != nil {
			return "", err
		}
		if c.command == "one" {
			atTakeOver.Store(int32(st.takeOver("resumer")))
		}
		return "", nil
	}
	y := `
name: w
steps:
  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
  - {id: after, run: later}
`
	_, err := Engine{Exec: ex, Store: st}.Run(context.Background(), wf(t, y), nil)
	if !errors.Is(err, store.ErrTakenOver) {
		t.Fatalf("err = %v, want store.ErrTakenOver", err)
	}
	if got := cmds(ex); slices.Contains(got, "cleanup") || slices.Contains(got, "later") {
		t.Errorf("calls = %v, want no defer and no later step", got)
	}
	if got := st.last(); got.Owner != "resumer" || got.Status != store.Running {
		t.Errorf("stored = owner %q status %s, want the resumed run untouched", got.Owner, got.Status)
	}
	if got := st.saveCount(); got != int(atTakeOver.Load()) {
		t.Errorf("%d saves, want %d: a branch saved after the takeover", got, atTakeOver.Load())
	}
}

// Every run gets an owner when it starts and a resume replaces it, so the engine
// that held the run before loses it.
func TestRunsHaveAnOwnerAndAResumeReplacesIt(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, ownerFlow, "two")
	if prev.Owner == "" {
		t.Fatalf("a new run has no owner: %+v", prev)
	}
	run, err := Engine{Exec: &scriptExec{}, Store: storeOf(prev)}.Resume(context.Background(), wf(t, ownerFlow), prev)
	if err != nil || run.Owner == "" || run.Owner == prev.Owner {
		t.Errorf("owner = %q (was %q) err = %v, want a new one", run.Owner, prev.Owner, err)
	}
}

// A run stored without a fingerprint (an older version) cannot be checked
// against the workflow, so it is not resumed, and the message says what to do.
func TestResumeRefusedWithoutAFingerprint(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, ownerFlow, "two")
	prev.Def = ""
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: storeOf(prev)}.Resume(context.Background(), wf(t, ownerFlow), prev)
	calls := cmds(ex)
	if err == nil || !strings.Contains(err.Error(), "fingerprint") || !strings.Contains(err.Error(), "start a new run") || run.ID != "" || len(calls) != 0 {
		t.Errorf("run = %+v err = %v calls = %v", run, err, calls)
	}
}

// A defer step that failed on its own has already unwound the run: it undid
// what the finished steps made, so the run cannot be resumed.
func TestResumeRefusedAfterADeferFailedOnItsOwn(t *testing.T) {
	y := "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: one}"
	st := &memStore{}
	run, err := Engine{Exec: failing("cleanup"), Store: st}.Run(context.Background(), wf(t, y), nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v, want a failed run", run, err)
	}
	ex := &scriptExec{}
	got, err := Engine{Exec: ex, Store: st}.Resume(context.Background(), wf(t, y), run)
	if err == nil || !strings.Contains(err.Error(), "already ran") || got.ID != "" || len(cmds(ex)) != 0 {
		t.Errorf("run = %+v err = %v calls = %v", got, err, cmds(ex))
	}
}
