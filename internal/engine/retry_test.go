package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// flakyExec fails its first `failures` calls and then succeeds with "ok".
type flakyExec struct {
	mu       sync.Mutex
	failures int
	calls    int
}

func (f *flakyExec) Exec(context.Context, string, string, []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.failures {
		return "", errors.New("boom " + string(rune('0'+f.calls)))
	}
	return "ok", nil
}

func TestRetry(t *testing.T) {
	tests := []struct {
		name         string
		yaml         string
		failures     int
		wantOK       bool
		wantCalls    int
		wantAttempt  int
		wantDelays   []time.Duration
		wantErrParts string
	}{
		{"succeeds on the third attempt", "name: w\nsteps: [{id: a, run: x, retry: {max: 3, delay: 1s}}]", 2, true, 3, 3,
			[]time.Duration{time.Second, time.Second}, ""},
		{"first attempt succeeds", "name: w\nsteps: [{id: a, run: x, retry: {max: 3}}]", 0, true, 1, 1, nil, ""},
		{"exhausted keeps the last error", "name: w\nsteps: [{id: a, run: x, retry: {max: 2, delay: 1s, backoff: linear}}]", 5, false, 3, 3,
			[]time.Duration{time.Second, 2 * time.Second}, "boom 3"},
		{"exponential with cap", "name: w\nsteps: [{id: a, run: x, retry: {max: 3, delay: 1s, backoff: exponential, max_delay: 3s}}]", 9, false, 4, 4,
			[]time.Duration{time.Second, 2 * time.Second, 3 * time.Second}, "boom 4"},
		{"allow_failure after exhausted retries", "name: w\nsteps: [{id: a, run: x, allow_failure: true, retry: {max: 1}}]", 9, true, 2, 2,
			[]time.Duration{time.Second}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &flakyExec{failures: tt.failures}
			sl := &sleepLog{}
			run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, tt.yaml), nil)
			if (err == nil) != tt.wantOK {
				t.Fatalf("err = %v, want ok = %v", err, tt.wantOK)
			}
			if tt.wantErrParts != "" && !strings.Contains(err.Error(), tt.wantErrParts) {
				t.Errorf("err = %v, want %q", err, tt.wantErrParts)
			}
			if ex.calls != tt.wantCalls || run.Steps[0].Attempt != tt.wantAttempt {
				t.Errorf("calls = %d attempt = %d, want %d and %d", ex.calls, run.Steps[0].Attempt, tt.wantCalls, tt.wantAttempt)
			}
			if len(sl.ds) != len(tt.wantDelays) {
				t.Fatalf("delays = %v, want %v", sl.ds, tt.wantDelays)
			}
			for i, d := range tt.wantDelays {
				if sl.ds[i] != d {
					t.Errorf("delays = %v, want %v", sl.ds, tt.wantDelays)
				}
			}
		})
	}
}

func TestRetryOutputIsOfTheLastAttempt(t *testing.T) {
	y := "name: w\nsteps: [{id: a, run: x, retry: {max: 1}}]"
	run, err := Engine{Exec: &flakyExec{failures: 1}, Store: &memStore{}, Sleep: (&sleepLog{}).sleep}.Run(context.Background(), wf(t, y), nil)
	if err != nil || run.Steps[0].Output != "ok" || run.Steps[0].Status != store.Success {
		t.Errorf("run = %+v err = %v", run.Steps[0], err)
	}
}

func TestRetryRunsSetOnce(t *testing.T) {
	y := "name: w\nvars: {n: ''}\nsteps:\n  - {id: a, run: x, retry: {max: 2}, set: {n: '{{.steps.a.output}}'}}\n  - {id: b, run: 'echo {{.vars.n}}'}"
	ex := &flakyExec{failures: 2}
	run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: (&sleepLog{}).sleep}.Run(context.Background(), wf(t, y), nil)
	if err != nil || run.Vars["n"] != "ok" {
		t.Fatalf("vars = %v err = %v", run.Vars, err)
	}
}

func TestRetryNotRetriedAfterParseError(t *testing.T) {
	y := "name: w\nsteps: [{id: a, run: x, output_format: json, retry: {max: 3}}]"
	ex := &flakyExec{} // succeeds with "ok", which is not JSON
	sl := &sleepLog{}
	_, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
	if err == nil || ex.calls != 1 || len(sl.ds) != 0 {
		t.Errorf("err = %v calls = %d sleeps = %v", err, ex.calls, sl.ds)
	}
}

func TestRetryCancelDuringDelayStops(t *testing.T) {
	y := "name: w\nsteps: [{id: a, run: x, retry: {max: 3}}]"
	ctx, cancel := context.WithCancel(context.Background())
	ex := &flakyExec{failures: 9}
	sleep := func(context.Context, time.Duration) error { cancel(); return ctx.Err() }
	_, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sleep}.Run(ctx, wf(t, y), nil)
	if !errors.Is(err, context.Canceled) || ex.calls != 1 {
		t.Errorf("err = %v calls = %d", err, ex.calls)
	}
}

// ctxExec blocks until its context ends, and records that it saw it end.
type ctxExec struct {
	mu    sync.Mutex
	calls int
	ended int
}

func (c *ctxExec) Exec(ctx context.Context, _, _ string, _ []string) (string, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	<-ctx.Done()
	c.mu.Lock()
	c.ended++
	c.mu.Unlock()
	return "", ctx.Err()
}

func TestTimeoutCancelsTheAttempt(t *testing.T) {
	ex := &ctxExec{}
	y := "name: w\nsteps: [{id: a, run: x, timeout: 20ms}]"
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, y), nil)
	if err == nil || !strings.Contains(err.Error(), "timeout after 20ms") || ex.ended != 1 {
		t.Fatalf("err = %v ended = %d", err, ex.ended)
	}
	if run.Steps[0].Status != store.Failed {
		t.Errorf("status = %v", run.Steps[0].Status)
	}
}

func TestTimeoutIsRetried(t *testing.T) {
	ex := &ctxExec{}
	sl := &sleepLog{}
	y := "name: w\nsteps: [{id: a, run: x, timeout: 10ms, retry: {max: 2, delay: 5s}}]"
	run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
	if err == nil || !strings.Contains(err.Error(), "timeout after 10ms") || ex.calls != 3 || run.Steps[0].Attempt != 3 {
		t.Errorf("err = %v calls = %d attempt = %d", err, ex.calls, run.Steps[0].Attempt)
	}
	if len(sl.ds) != 2 {
		t.Errorf("delays = %v", sl.ds)
	}
}

func TestOuterCancelIsNotATimeoutOrRetried(t *testing.T) {
	ex := &ctxExec{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	y := "name: w\nsteps: [{id: a, run: x, timeout: 1h, retry: {max: 2}}]"
	_, err := Engine{Exec: ex, Store: &memStore{}, Sleep: (&sleepLog{}).sleep}.Run(ctx, wf(t, y), nil)
	if err == nil || strings.Contains(err.Error(), "timeout after") || ex.calls != 1 {
		t.Errorf("err = %v calls = %d", err, ex.calls)
	}
}
