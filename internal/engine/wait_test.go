package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// sleepLog records the durations of wait steps instead of sleeping.
type sleepLog struct{ ds []time.Duration }

func (s *sleepLog) sleep(_ context.Context, d time.Duration) error {
	s.ds = append(s.ds, d)
	return nil
}

func TestWaitStepSleepsAndHasNoOutput(t *testing.T) {
	sl := &sleepLog{}
	y := "name: w\nparams: {d: {default: 2m}}\nsteps:\n  - {id: p, wait: '{{.params.d}}'}\n  - {id: n, wait: 30s}"
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), map[string]string{"d": "2m"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if len(sl.ds) != 2 || sl.ds[0] != 2*time.Minute || sl.ds[1] != 30*time.Second {
		t.Errorf("sleeps = %v", sl.ds)
	}
	if run.Steps[0].Output != "" || run.Steps[0].Status != store.Success {
		t.Errorf("step = %+v", run.Steps[0])
	}
}

func TestWaitCancelledReturnsPromptly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	start := time.Now()
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(ctx, wf(t, "name: w\nsteps: [{id: p, wait: 1h}]"), nil)
	if err == nil || run.Status != store.Failed || time.Since(start) > 5*time.Second {
		t.Fatalf("run = %+v err = %v after %v", run, err, time.Since(start))
	}
}

func TestWaitBadTemplatedDurationFails(t *testing.T) {
	for _, d := range []string{"abc", "0s", "-5s", ""} {
		y := "name: w\nparams: {d: {}}\nsteps: [{id: p, wait: '{{.params.d}}'}]"
		sl := &sleepLog{}
		run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), map[string]string{"d": d})
		if err == nil || run.Status != store.Failed || len(sl.ds) != 0 {
			t.Errorf("d=%q: run = %+v err = %v sleeps = %v", d, run, err, sl.ds)
		}
	}
}

func TestWaitSkippedWhenFalse(t *testing.T) {
	sl := &sleepLog{}
	y := "name: w\nsteps: [{id: p, wait: 1s, when: 'false'}]"
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
	if err != nil || run.Steps[0].Status != store.Skipped || len(sl.ds) != 0 {
		t.Fatalf("run = %+v err = %v sleeps = %v", run, err, sl.ds)
	}
}

func TestWaitPacesPollingLoop(t *testing.T) {
	sl := &sleepLog{}
	ex := &scriptExec{fn: func(_ call, n int) (string, error) {
		if n < 3 {
			return "pending", errors.New("pending")
		}
		return "success", nil
	}}
	y := `
name: w
steps:
  - id: poll
    loop:
      max: 5
      until: '{{ eq .steps.checks.status "success" }}'
      steps:
        - {id: checks, run: check, allow_failure: true}
        - {id: pause, wait: 30s, when: '{{ ne .steps.checks.status "success" }}'}
`
	run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := len(run.Steps[0].Iterations); got != 3 {
		t.Errorf("iterations = %d", got)
	}
	if len(sl.ds) != 2 {
		t.Errorf("sleeps = %v, want 2", sl.ds)
	}
}

func TestWaitInsideDeferBody(t *testing.T) {
	sl := &sleepLog{}
	y := "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: p, wait: 5s}, {id: c, run: cleanup}]}}\n  - {id: a, run: work}"
	ex := failing("never")
	run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
	if err != nil || run.Status != store.Success || len(sl.ds) != 1 || strings.Join(cmds(ex), ",") != "work,cleanup" {
		t.Fatalf("run = %+v err = %v sleeps = %v cmds = %v", run, err, sl.ds, cmds(ex))
	}
}
