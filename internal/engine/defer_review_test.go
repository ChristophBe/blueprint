package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// envExec records the environment of every call.
type envExec struct {
	calls []call
	envs  [][]string
	fn    func(ctx context.Context, c call) (string, error)
}

func (e *envExec) Exec(ctx context.Context, command, stdin string, env []string) (string, error) {
	c := call{command, stdin}
	e.calls = append(e.calls, c)
	e.envs = append(e.envs, env)
	if e.fn == nil {
		return "", nil
	}
	return e.fn(ctx, c)
}

func hasEnv(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

func TestStoreErrorWhileDeferBodyRunsMarksDefer(t *testing.T) {
	// fail the save made while the body step of d2 is running
	ps := &predStore{fail: func(r store.Run) bool {
		return len(r.Steps[1].Deferred) > 0 && r.Steps[1].Deferred[0].Status == store.Running
	}}
	ex := failing("never")
	run, err := Engine{Exec: ex, Store: ps}.Run(context.Background(), wf(t, deferFlow), nil)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3" {
		t.Errorf("cmds = %s", got)
	}
	if run.Steps[1].Status != store.Failed || run.Steps[1].Error == "" {
		t.Errorf("d2 must not stay running: %+v", run.Steps[1])
	}
	if run.Steps[0].Status != store.Skipped || run.Steps[2].Status != store.Success || run.Steps[3].Status != store.Success {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

func TestSecondInterruptAbortsHungDefer(t *testing.T) {
	abort, abortNow := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancel(WithAbort(context.Background(), abort))
	ex := &execFunc{fn: func(ctx context.Context, c string) (string, error) {
		if c == "work" {
			cancel() // first ctrl+c
			return "", nil
		}
		go func() { time.Sleep(20 * time.Millisecond); abortNow() }() // second ctrl+c
		<-ctx.Done()
		return "", ctx.Err()
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: hang}]}}\n  - {id: a, run: work}")
	done := make(chan error, 1)
	go func() { _, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), `step "d" failed`) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hung defer was not aborted")
	}
}

func TestDeferTimeoutField(t *testing.T) {
	ex := &execFunc{fn: func(ctx context.Context, c string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {timeout: 20ms, steps: [{id: c, run: hang}]}}")
	// the engine default would be an hour; the field wins
	run, err := Engine{Exec: ex, Store: &memStore{}, DeferTimeout: time.Hour}.Run(context.Background(), w, nil)
	if !errors.Is(err, context.DeadlineExceeded) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestDefaultDeferTimeout(t *testing.T) {
	var left time.Duration
	ex := &execFunc{fn: func(ctx context.Context, c string) (string, error) {
		dl, ok := ctx.Deadline()
		if !ok {
			return "", errors.New("no deadline")
		}
		left = time.Until(dl)
		return "", nil
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: x}]}}")
	if _, err := (Engine{Exec: ex, Store: &memStore{}}).Run(context.Background(), w, nil); err != nil {
		t.Fatal(err)
	}
	if left <= 9*time.Minute || left > defaultDeferTimeout {
		t.Errorf("deadline in %v, want about %v", left, defaultDeferTimeout)
	}
}

func TestFailedDeferStepSkipsRestOfItsBody(t *testing.T) {
	ex := failing("first")
	y := "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c1, run: first}, {id: c2, run: second}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,first" {
		t.Errorf("cmds = %s", got)
	}
	body := run.Steps[0].Deferred
	if body[0].Status != store.Failed || body[1].Status != store.Skipped {
		t.Errorf("body = %+v", body)
	}
}

func TestCancelledLoopIterationStillUnwindsAndErrorIsFlat(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ex := &execFunc{fn: func(_ context.Context, c string) (string, error) {
		switch c {
		case "work 1":
			cancel()
		case "cleanup 1":
			return "", errors.New("boom")
		}
		return "", nil
	}}
	y := `
name: w
steps:
  - id: l
    loop:
      max: 3
      steps:
        - {id: d, defer: {steps: [{id: c, run: "cleanup {{.loop.index}}"}]}}
        - {id: a, run: "work {{.loop.index}}"}
        - {id: b, run: "more {{.loop.index}}"}
`
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, wf(t, y), nil)
	if got := strings.Join(ex.cmds, ","); got != "work 1,cleanup 1" {
		t.Errorf("cmds = %s", got)
	}
	want := "step \"l\" failed: context canceled\nstep \"d\" failed: step \"c\" failed: boom"
	if err == nil || err.Error() != want || run.Error != want || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want %q", err, want)
	}
	if run.Steps[0].Iterations[0].Steps[0].Status != store.Failed {
		t.Errorf("iteration defer = %+v", run.Steps[0].Iterations[0].Steps[0])
	}
}

func TestPromptInDeferGetsRunEnv(t *testing.T) {
	ex := &envExec{fn: func(_ context.Context, c call) (string, error) {
		if c.command == "work" {
			return "", errors.New("boom")
		}
		return "", nil
	}}
	y := "name: w\nagent: myagent\nsteps:\n  - {id: d, defer: {steps: [{id: p, prompt: 'report {{.run.status}}'}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || len(ex.calls) != 2 {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
	if ex.calls[1].command != "myagent" || ex.calls[1].stdin != "report failed" {
		t.Errorf("call = %+v", ex.calls[1])
	}
	env := ex.envs[1]
	if !hasEnv(env, "DEV_FLOW_RUN_STATUS=failed") || !hasEnv(env, "DEV_FLOW_RUN_ERROR="+run.Error) || !hasEnv(env, "DEV_FLOW_RUN_ID="+run.ID) {
		t.Errorf("env = %v", env)
	}
	if hasEnv(ex.envs[0], "DEV_FLOW_RUN_STATUS=failed") || len(ex.envs[0]) != 2 {
		t.Errorf("outside a defer the outcome must not be set: %v", ex.envs[0])
	}
}

func TestDirOnInnerDeferStep(t *testing.T) {
	ex := failing("never")
	y := "name: w\nparams: {d: {default: /tmp/x y}}\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup, dir: '{{.params.d}}'}]}}\n  - {id: a, run: work}"
	if _, err := runWith(t, ex, y, map[string]string{"d": "/tmp/x y"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cd '/tmp/x y' && cleanup" {
		t.Errorf("cmds = %s", got)
	}
}

func TestLoopIterationDeferSeesOnlyIterationOutcome(t *testing.T) {
	ex := &execFunc{fn: func(_ context.Context, c string) (string, error) {
		if c == "later" {
			return "", errors.New("boom")
		}
		return "", nil
	}}
	y := `
name: w
steps:
  - id: l
    loop:
      max: 1
      steps:
        - {id: d, defer: {steps: [{id: n, run: "notify {{.run.status}}"}]}}
        - {id: a, run: work}
  - {id: b, run: later}
`
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, y), nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	// the iteration succeeded, so its defer sees success although the run fails afterwards
	if got := strings.Join(ex.cmds, ","); got != "work,notify success,later" {
		t.Errorf("cmds = %s", got)
	}
}
