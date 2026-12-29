package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const ownerFlow = "name: w\nsteps:\n  - {id: a, run: one}\n  - {id: b, run: two}"

// A resume gives the run a new owner. The engine that was paused, not dead,
// notices at its next save and stops instead of overwriting the resumed run.
func TestPausedEngineStopsAfterAResumeTookTheRunOver(t *testing.T) {
	st := &memStore{}
	ex := &scriptExec{}
	ex.fn = func(c call, _ int) (string, error) {
		if c.command == "one" { // while step a runs, another process resumes the run
			taken := st.saves[len(st.saves)-1].Clone()
			taken.Owner = "resumer"
			st.saves = append(st.saves, taken)
		}
		return "", nil
	}
	_, err := Engine{Exec: ex, Store: st}.Run(context.Background(), wf(t, ownerFlow), nil)
	if !errors.Is(err, errTakenOver) {
		t.Fatalf("err = %v, want errTakenOver", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "one" {
		t.Errorf("calls = %s, want only the step that was running", got)
	}
	if last := st.saves[len(st.saves)-1]; last.Owner != "resumer" {
		t.Errorf("last save = %+v, the paused engine overwrote the resumed run", last)
	}
}

// A resume sets a new owner, so the engine that held the run before loses it.
func TestResumeSetsANewOwner(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, ownerFlow, "two")
	run, err := Engine{Exec: &scriptExec{}, Store: storeOf(prev)}.Resume(context.Background(), wf(t, ownerFlow), prev)
	if err != nil || run.Owner == "" || run.Owner == prev.Owner {
		t.Errorf("owner = %q (was %q) err = %v, want a new one", run.Owner, prev.Owner, err)
	}
}

// A run stored before the fingerprint existed cannot be checked against the
// workflow, so it is not resumed.
func TestResumeRefusedWithoutAFingerprint(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, ownerFlow, "two")
	prev.Def = ""
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: storeOf(prev)}.Resume(context.Background(), wf(t, ownerFlow), prev)
	if err == nil || !strings.Contains(err.Error(), "fingerprint") || run.ID != "" || len(ex.calls) != 0 {
		t.Errorf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
}
