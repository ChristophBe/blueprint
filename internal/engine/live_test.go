package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

func liveRunner(updates *atomic.Int32) (*runner, *store.StepResult) {
	res := &store.StepResult{ID: "a", Status: store.Running}
	r := &runner{Engine: Engine{Exec: streamExec{}, Store: &memStore{}, OnUpdate: func(store.Run) { updates.Add(1) }}}
	r.run = &store.Run{ID: "r", Steps: []store.StepResult{*res}}
	return r, res
}

// flush clears a pending timer, also when it returns early, so that a write
// that races the timer can always schedule the trailing flush.
func TestFlushClearsPendingTimerOnEveryPath(t *testing.T) {
	setInterval(t, time.Hour)
	var n atomic.Int32
	r, res := liveRunner(&n)
	lo := &liveOutput{r: r, res: res}

	// early return: closed
	lo.timer = time.AfterFunc(time.Hour, func() {})
	lo.closed = true
	lo.flush()
	if lo.timer != nil {
		t.Error("timer kept after flush of a closed output")
	}
	lo.closed = false

	// early return: nothing dirty
	lo.timer = time.AfterFunc(time.Hour, func() {})
	lo.flush()
	if lo.timer != nil || n.Load() != 0 {
		t.Errorf("timer = %v, updates = %d", lo.timer, n.Load())
	}
}

func TestWriteRacingAPendingTimerStillGetsItsTrailingFlush(t *testing.T) {
	setInterval(t, 30*time.Millisecond)
	var n atomic.Int32
	r, res := liveRunner(&n)
	lo := &liveOutput{r: r, res: res}

	_, _ = lo.Write([]byte("a")) // published at once
	_, _ = lo.Write([]byte("b")) // inside the interval: schedules the timer
	lo.flush()                   // a flush from elsewhere (e.g. a late write) takes it over
	if lo.timer != nil {
		t.Fatal("timer still set after flush")
	}
	_, _ = lo.Write([]byte("c")) // must schedule a new timer
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		out := res.Output
		r.mu.Unlock()
		if out == "abc" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("output = %q, the trailing write was never published", out)
		}
		time.Sleep(time.Millisecond)
	}
}

// A step result that runs again starts with a clean Ended.
func TestExecuteResetsEndedOfAReusedResult(t *testing.T) {
	var n atomic.Int32
	r, res := liveRunner(&n)
	res.Started, res.Ended = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	if _, err := r.execute(context.Background(), workflow.Workflow{}, workflow.Step{ID: "a", Run: "x"}, res, &scope{}); err != nil {
		t.Fatal(err)
	}
	setResult(res, nil, false)
	if res.Ended.Before(res.Started) || res.Ended.After(time.Now().Add(time.Minute)) {
		t.Errorf("Started = %v, Ended = %v", res.Started, res.Ended)
	}
}
