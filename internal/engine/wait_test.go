package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// sleepLog records the durations of wait steps instead of sleeping.
type sleepLog struct{ ds []time.Duration }

func (s *sleepLog) sleep(_ context.Context, d time.Duration) error {
	s.ds = append(s.ds, d)
	return nil
}

func TestWaitStepSleepsAndRecordsOutput(t *testing.T) {
	sl := &sleepLog{}
	y := "name: w\nparams: {d: {default: 2m}}\nsteps:\n  - {id: p, wait: '{{.params.d}}'}\n  - {id: n, wait: 30s}"
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), map[string]string{"d": "2m"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if len(sl.ds) != 2 || sl.ds[0] != 2*time.Minute || sl.ds[1] != 30*time.Second {
		t.Errorf("sleeps = %v", sl.ds)
	}
	if run.Steps[0].Output != "waited 2m0s" || run.Steps[1].Output != "waited 30s" || run.Steps[0].Status != store.Success {
		t.Errorf("steps = %+v", run.Steps)
	}
}

func TestWaitTemplatedDefaultAndSpaces(t *testing.T) {
	sl := &sleepLog{}
	y := "name: w\nparams: {d: {}}\nsteps:\n  - {id: p, wait: '{{.params.d | default \"45s\"}}'}\n  - {id: q, wait: '  {{.params.d | default \"1m\"}} '}"
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), map[string]string{"d": ""})
	if err != nil || len(sl.ds) != 2 || sl.ds[0] != 45*time.Second || sl.ds[1] != time.Minute {
		t.Fatalf("run = %+v err = %v sleeps = %v", run, err, sl.ds)
	}
}

func TestDefaultSleep(t *testing.T) {
	if err := defaultSleep(context.Background(), 10*time.Millisecond); err != nil {
		t.Errorf("completed sleep: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := defaultSleep(ctx, time.Hour); !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
		t.Errorf("cancelled sleep: %v after %v", err, time.Since(start))
	}
}

func TestWaitRealSleepCompletes(t *testing.T) {
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), wf(t, "name: w\nsteps: [{id: p, wait: 10ms}]"), nil)
	if err != nil || run.Status != store.Success || run.Steps[0].Output != "waited 10ms" {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestWaitCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	eng := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: func(ctx context.Context, _ time.Duration) error {
		cancel() // the user hits ctrl+c while the step sleeps
		return ctx.Err()
	}}
	run, err := eng.Run(ctx, wf(t, "name: w\nsteps: [{id: p, wait: 1h}, {id: n, run: never}]"), nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if st := run.Steps[0]; st.Status != store.Failed || st.Output != "interrupted" || !strings.Contains(st.Error, "context canceled") {
		t.Errorf("wait step = %+v", st)
	}
	if run.Steps[1].Status == store.Success {
		t.Errorf("later step ran: %+v", run.Steps[1])
	}
}

func TestWaitTooLongFails(t *testing.T) {
	sl := &sleepLog{}
	y := "name: w\nparams: {d: {}}\nsteps: [{id: p, wait: '{{.params.d}}'}]"
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), map[string]string{"d": "3000h"})
	if err == nil || !strings.Contains(err.Error(), "invalid wait duration") || run.Status != store.Failed || len(sl.ds) != 0 {
		t.Fatalf("run = %+v err = %v sleeps = %v", run, err, sl.ds)
	}
}

func TestWaitBadDurationWithAllowFailureContinues(t *testing.T) {
	sl := &sleepLog{}
	ex := failing("never")
	y := "name: w\nparams: {d: {}}\nsteps:\n  - {id: p, wait: '{{.params.d}}', allow_failure: true}\n  - {id: n, run: next}"
	run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), map[string]string{"d": "soon"})
	if err != nil || run.Status != store.Success || run.Steps[0].Status != store.Failed || len(sl.ds) != 0 || strings.Join(cmds(ex), ",") != "next" {
		t.Fatalf("run = %+v err = %v sleeps = %v cmds = %v", run, err, sl.ds, cmds(ex))
	}
}

// An unfinished loop that runs out of passes skips the last sleep when the wait
// is guarded with .loop.index and .loop.max.
func TestWaitSkipsFinalSleepWhenMaxRunsOut(t *testing.T) {
	for _, guard := range []struct {
		when   string
		sleeps int
	}{
		{`{{ ne .steps.checks.status "success" }}`, 3},
		{`{{ and (ne .steps.checks.status "success") (lt .loop.index .loop.max) }}`, 2},
	} {
		sl := &sleepLog{}
		ex := failing("check")
		y := `
name: w
steps:
  - id: poll
    loop:
      max: 3
      until: '{{ eq .steps.checks.status "success" }}'
      steps:
        - {id: checks, run: check, allow_failure: true}
        - {id: pause, wait: 30s, when: '` + guard.when + `'}
`
		run, err := Engine{Exec: ex, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
		if err == nil || run.Status != store.Failed || len(sl.ds) != guard.sleeps {
			t.Errorf("when %s: run = %+v err = %v sleeps = %d, want %d", guard.when, run, err, len(sl.ds), guard.sleeps)
		}
	}
}

func TestWaitSkippedWhenLoopUntilTrueInFirstPass(t *testing.T) {
	sl := &sleepLog{}
	y := `
name: w
steps:
  - id: poll
    loop:
      max: 3
      until: '{{ eq .steps.checks.status "success" }}'
      steps:
        - {id: checks, run: check}
        - {id: pause, wait: 30s, when: '{{ ne .steps.checks.status "success" }}'}
`
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Sleep: sl.sleep}.Run(context.Background(), wf(t, y), nil)
	if err != nil || len(run.Steps[0].Iterations) != 1 || len(sl.ds) != 0 {
		t.Fatalf("run = %+v err = %v sleeps = %v", run, err, sl.ds)
	}
}

func TestCancelledWaitInDeferStillRunsEarlierDefers(t *testing.T) {
	ex := failing("never")
	y := `
name: w
steps:
  - {id: d1, defer: {steps: [{id: c, run: cleanup}]}}
  - {id: d2, defer: {steps: [{id: p, wait: 1h}]}}
  - {id: a, run: work}
`
	run, err := Engine{Exec: ex, Store: &memStore{}, DeferTimeout: 20 * time.Millisecond}.Run(context.Background(), wf(t, y), nil)
	if !errors.Is(err, context.DeadlineExceeded) || run.Status != store.Failed || strings.Join(cmds(ex), ",") != "work,cleanup" {
		t.Fatalf("run = %+v err = %v cmds = %v", run, err, cmds(ex))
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
