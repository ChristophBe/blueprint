package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// shortOwnerWait shortens how long a save waits for a claim.
func shortOwnerWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := ownerWait
	ownerWait = d
	t.Cleanup(func() { ownerWait = old })
}

// A save that finds the run claimed (a resume holds it for a moment) waits and
// then goes through; a claim held past the wait, or a run that is stopped while
// it waits, fails the save with an error that names the run.
func TestSaveWaitsForAClaim(t *testing.T) {
	shortOwnerWait(t, 40*time.Millisecond)
	tests := []struct {
		name     string
		held     int   // Lock calls that fail
		sleepErr error // what the Sleep hook reports (the run is stopped)
		wantErr  bool
		sleeps   int // 0 = do not check
	}{
		{name: "claim released in time", held: 3, sleeps: 3},
		{name: "claim held past the wait", held: 1 << 30, wantErr: true},
		{name: "run stopped while waiting", held: 1 << 30, sleepErr: context.Canceled, wantErr: true, sleeps: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := &memStore{lockFails: tt.held}
			var slept time.Duration
			sleeps := 0
			e := Engine{Exec: &scriptExec{}, Store: st, Sleep: func(_ context.Context, d time.Duration) error {
				slept += d
				sleeps++
				return tt.sleepErr
			}}
			run, err := e.Run(context.Background(), wf(t, ownerFlow), nil)
			switch {
			case tt.wantErr && (err == nil || !strings.Contains(err.Error(), "save run "+run.ID)):
				t.Fatalf("err = %v, want a save error naming the run", err)
			case !tt.wantErr && (err != nil || run.Status != store.Success):
				t.Fatalf("run = %+v err = %v", run, err)
			}
			if tt.sleeps != 0 && sleeps != tt.sleeps {
				t.Errorf("slept %d times, want %d", sleeps, tt.sleeps)
			}
			if tt.name == "claim held past the wait" && slept < ownerWait {
				t.Errorf("gave up after %v, want to wait %v", slept, ownerWait)
			}
			if tt.wantErr && st.saveCount() != 0 {
				t.Errorf("%d saves, want none: the claim was never taken", st.saveCount())
			}
		})
	}
}

// The wait outlasts a claim that a crashed process left behind: Lock takes it
// over once it is older than store.LockExpiry, so the save must still be waiting
// then.
func TestSaveOutlastsALeftoverClaim(t *testing.T) {
	if ownerWait <= store.LockExpiry {
		t.Fatalf("ownerWait = %v, must outlast store.LockExpiry = %v", ownerWait, store.LockExpiry)
	}
	st := store.Store{Root: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	prev, err := Engine{Exec: stopOn("two", cancel), Store: st}.Run(ctx, wf(t, ownerFlow), nil)
	if !errors.Is(err, context.Canceled) || prev.Status != store.Stopped {
		t.Fatalf("prev = %+v err = %v", prev, err)
	}
	lock := filepath.Join(st.Dir(prev.ID), "lock")
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "two" { // a process dies while it holds the claim
			return "", os.WriteFile(lock, []byte("dead"), 0o644)
		}
		return "", nil
	}}
	sleeps := 0
	e := Engine{Exec: ex, Store: st, Sleep: func(context.Context, time.Duration) error {
		sleeps++
		old := time.Now().Add(-store.LockExpiry - time.Second) // time passes
		return os.Chtimes(lock, old, old)
	}}
	run, err := e.Resume(context.Background(), wf(t, ownerFlow), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v, want the leftover claim taken over", run, err)
	}
	if sleeps == 0 {
		t.Error("the save never met the claim")
	}
	if got, err := st.Get(prev.ID); err != nil || got.Status != store.Success {
		t.Errorf("stored = %+v err = %v", got, err)
	}
}

// racingStore lets another process take the run over between the read and the
// write of a claim.
type racingStore struct{ memStore }

func (s *racingStore) Get(id string) (store.Run, error) {
	run, err := s.memStore.Get(id)
	s.takeOver("other")
	return run, err
}

// The claim saves the run only if its owner is still the one it read: when the
// stored owner changed under the claim, nothing runs and nothing changes.
func TestClaimRefusesAnOwnerThatChanged(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, ownerFlow, "two")
	st := &racingStore{}
	st.saves = []store.Run{prev}
	ex := &scriptExec{}
	run, err := Engine{Exec: ex, Store: st}.Resume(context.Background(), wf(t, ownerFlow), prev)
	if !errors.Is(err, store.ErrTakenOver) || run.ID != "" {
		t.Fatalf("run = %+v err = %v, want store.ErrTakenOver and no run", run, err)
	}
	if got := st.last(); got.Owner != "other" || got.Status != store.Stopped {
		t.Errorf("stored = owner %q status %s, want the other process's run untouched", got.Owner, got.Status)
	}
	if calls := cmds(ex); len(calls) != 0 {
		t.Errorf("calls = %v, want none", calls)
	}
}

// A resumed run is taken over like any other: the owner the claim stored is the
// one its saves expect.
func TestResumedRunCanBeTakenOverAgain(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, ownerDeferFlow, "two")
	st := storeOf(prev)
	var atTakeOver int
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "two" {
			atTakeOver = st.takeOver("third")
		}
		return "", nil
	}}
	_, err := Engine{Exec: ex, Store: st}.Resume(context.Background(), wf(t, ownerDeferFlow), prev)
	if !errors.Is(err, store.ErrTakenOver) {
		t.Fatalf("err = %v, want store.ErrTakenOver", err)
	}
	if got := cmds(ex); slices.Contains(got, "cleanup") {
		t.Errorf("calls = %v, want no defer", got)
	}
	if got := st.last(); got.Owner != "third" || got.Status != store.Running || st.saveCount() != atTakeOver {
		t.Errorf("stored = owner %q status %s after %d saves, want the third process's run untouched", got.Owner, got.Status, st.saveCount())
	}
}

// A takeover found while the defers unwind stops the unwind: the defers that
// have not run stay unrun, and nothing is written over the resumed run.
func TestTakeoverWhileDefersUnwind(t *testing.T) {
	y := `
name: w
steps:
  - {id: d1, defer: {steps: [{id: c1, run: cleanup1}]}}
  - {id: d2, defer: {steps: [{id: c2, run: cleanup2}]}}
  - {id: a, run: work}
`
	st := &memStore{}
	var atTakeOver int
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		switch c.command {
		case "work":
			return "", errors.New("boom")
		case "cleanup2": // the defer that runs first
			atTakeOver = st.takeOver("resumer")
		}
		return "", nil
	}}
	run, err := Engine{Exec: ex, Store: st}.Run(context.Background(), wf(t, y), nil)
	if !errors.Is(err, store.ErrTakenOver) {
		t.Fatalf("err = %v, want store.ErrTakenOver", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup2" {
		t.Errorf("calls = %s, want the second defer to be the last command", got)
	}
	if run.Owner != "resumer" || run.Status != store.Running {
		t.Errorf("returned run = owner %q status %s, want the stored run of the resume", run.Owner, run.Status)
	}
	if got := st.last(); got.Owner != "resumer" || got.Status != store.Running || st.saveCount() != atTakeOver {
		t.Errorf("stored = owner %q status %s after %d saves, want %d", got.Owner, got.Status, st.saveCount(), atTakeOver)
	}
}

// The heartbeat finds the takeover while a step is still running and cancels
// it: the step does not run to its end next to the resumed run.
func TestHeartbeatStopsARunningStepAfterATakeover(t *testing.T) {
	shortBeat(t)
	st := &memStore{}
	var atTakeOver int
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if c.command != "one" {
			return "", nil
		}
		atTakeOver = st.takeOver("resumer")
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
			return "", errors.New("the step was not cancelled")
		}
	}}
	run, err := Engine{Exec: ex, Store: st}.Run(context.Background(), wf(t, ownerDeferFlow), nil)
	if !errors.Is(err, store.ErrTakenOver) {
		t.Fatalf("err = %v, want store.ErrTakenOver", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "one" {
		t.Errorf("calls = %s, want only the cancelled step", got)
	}
	if run.Owner != "resumer" || st.saveCount() != atTakeOver {
		t.Errorf("returned owner %q after %d saves, want the resumer's run and %d saves", run.Owner, st.saveCount(), atTakeOver)
	}
}

// runID reads the id of the run that ex executes commands for.
func runID(t *testing.T, ex *scriptExec) string {
	t.Helper()
	_, envs := ex.snapshot()
	for _, env := range envs {
		for _, kv := range env {
			if id, ok := strings.CutPrefix(kv, "BLUEPRINT_RUN_ID="); ok {
				return id
			}
		}
	}
	t.Fatal("no command ran")
	return ""
}

// A paused engine and a real resume on the real store race: the paused engine
// saves while the resume claims the run. Either the save lands first (the resume
// then finds a live run and is refused) or the claim does (the save is refused),
// and the stored run always belongs to the one that went on. Run with -race.
func TestPausedEngineRacesARealResume(t *testing.T) {
	for i := range 10 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			st := store.Store{Root: t.TempDir()}
			w := wf(t, ownerDeferFlow)
			paused, release := make(chan struct{}), make(chan struct{})
			exA := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
				if c.command == "one" {
					close(paused)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				return "", nil
			}}
			var wg sync.WaitGroup
			var runA, runB store.Run
			var errA, errB error
			wg.Add(1)
			go func() {
				defer wg.Done()
				runA, errA = Engine{Exec: exA, Store: st}.Run(context.Background(), w, nil)
			}()
			<-paused
			id := runID(t, exA)
			// the paused engine looks dead: nothing was written for a long time
			old := time.Now().Add(-time.Hour)
			for _, name := range []string{"run.json", "alive"} {
				if err := os.Chtimes(filepath.Join(st.Dir(id), name), old, old); err != nil {
					t.Fatal(err)
				}
			}
			prev, err := st.Get(id)
			if err != nil || !prev.Stale {
				t.Fatalf("prev = %+v err = %v, want a stale run", prev, err)
			}
			exB := &scriptExec{}
			start := make(chan struct{})
			wg.Add(2)
			go func() { defer wg.Done(); <-start; close(release) }()
			go func() {
				defer wg.Done()
				<-start
				runB, errB = Engine{Exec: exB, Store: st}.Resume(context.Background(), w, prev)
			}()
			close(start)
			wg.Wait()

			stored, err := st.Get(id)
			if err != nil || stored.Status != store.Success {
				t.Fatalf("stored = %+v err = %v, want a finished run", stored, err)
			}
			switch {
			case errA == nil && errB == nil:
				t.Fatal("both engines ran the run to its end")
			case errB == nil: // the resume won: the paused engine was refused
				if !errors.Is(errA, store.ErrTakenOver) || stored.Owner != runB.Owner {
					t.Errorf("errA = %v stored owner %q, resume owner %q: the paused engine overwrote the resume", errA, stored.Owner, runB.Owner)
				}
				if slices.Contains(cmds(exA), "cleanup") {
					t.Error("the paused engine ran a defer")
				}
			default: // the save landed first: the resume was refused
				if errA != nil || stored.Owner != runA.Owner || len(cmds(exB)) != 0 {
					t.Errorf("errA = %v errB = %v stored owner %q, engine owner %q, resume calls %v", errA, errB, stored.Owner, runA.Owner, cmds(exB))
				}
			}
		})
	}
}
