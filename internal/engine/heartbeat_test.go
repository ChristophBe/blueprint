package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// toucherFake counts the heartbeats of a run and can fail them.
type toucherFake struct {
	n   atomic.Int64
	err error
}

func (f *toucherFake) Touch(string) error { f.n.Add(1); return f.err }

func shortBeat(t *testing.T) {
	t.Helper()
	old := HeartbeatEvery
	HeartbeatEvery = time.Millisecond
	t.Cleanup(func() { HeartbeatEvery = old })
}

func TestHeartbeatBeatsUntilStopped(t *testing.T) {
	shortBeat(t)
	f := &toucherFake{}
	stop := heartbeat(f, "r", func(error) { t.Error("unexpected error") })
	if f.n.Load() < 1 {
		t.Fatal("no beat when the run starts")
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.n.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.n.Load() < 3 {
		t.Fatalf("beats = %d, want periodic beats", f.n.Load())
	}
	stop()
	n := f.n.Load()
	time.Sleep(20 * time.Millisecond)
	if f.n.Load() != n {
		t.Error("heartbeat goes on after stop")
	}
}

func TestHeartbeatReportsErrors(t *testing.T) {
	shortBeat(t)
	f := &toucherFake{err: errors.New("disk full")}
	var reported atomic.Int64
	stop := heartbeat(f, "r", func(err error) {
		if err == f.err {
			reported.Add(1)
		}
	})
	stop()
	if reported.Load() == 0 {
		t.Error("failing heartbeat is swallowed")
	}
}

type countingStore struct {
	memStore
	toucherFake
}

func (c *countingStore) Touch(id string) error { return c.toucherFake.Touch(id) }

func TestRunHeartbeatsAndWarnsWhenItFails(t *testing.T) {
	shortBeat(t)
	cs := &countingStore{}
	e := Engine{Exec: &fakeExec{out: map[string]string{"echo": "42"}}, Store: cs}
	run, err := e.Run(context.Background(), wf(t, flow), map[string]string{"issue": "42"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	n := cs.n.Load()
	if n < 1 {
		t.Fatal("Run did not start a heartbeat")
	}
	time.Sleep(20 * time.Millisecond)
	if cs.n.Load() != n {
		t.Error("heartbeat outlives the run")
	}

	cs = &countingStore{toucherFake: toucherFake{err: errors.New("read-only")}}
	e.Store = cs
	run, err = e.Run(context.Background(), wf(t, flow), map[string]string{"issue": "42"})
	if err != nil {
		t.Fatalf("a failing heartbeat must not fail the run: %v", err)
	}
	found := false
	for _, w := range run.Warnings {
		if len(w) >= 9 && w[:9] == "heartbeat" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want a heartbeat warning", run.Warnings)
	}
}
