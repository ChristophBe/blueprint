package engine

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// A lasting Touch failure is reported once, not on every beat.
func TestHeartbeatReportsAFailureStreakOnce(t *testing.T) {
	shortBeat(t)
	f := &toucherFake{err: errors.New("read-only disk")}
	var reported atomic.Int64
	stop := heartbeat(f.beat, func(error) { reported.Add(1) }, func() {})
	for f.n.Load() < 5 {
		time.Sleep(time.Millisecond)
	}
	stop()
	if got := reported.Load(); got != 1 {
		t.Errorf("reported %d times, want once", got)
	}
}

// warn from the heartbeat goroutine and mutations of the runner must not race
// (run with -race).
func TestHeartbeatWarningsDoNotRace(t *testing.T) {
	shortBeat(t)
	f := &toucherFake{err: errors.New("boom")}
	r := &runner{run: &store.Run{}}
	stop := heartbeat(f.beat, func(err error) { r.warn(err.Error()) }, func() {})
	for i := 0; i < 200; i++ {
		r.mutate(func() { r.run.Status = store.Running })
		time.Sleep(10 * time.Microsecond)
	}
	stop()
	r.mutate(func() {
		if len(r.run.Warnings) != 1 {
			t.Errorf("warnings = %v", r.run.Warnings)
		}
	})
}
