package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// cmds lists the executed commands in order.
func cmds(ex *scriptExec) []string {
	var out []string
	for _, c := range ex.calls {
		out = append(out, c.command)
	}
	return out
}

// failing returns an executor that fails every command containing substr.
func failing(substr string) *scriptExec {
	return &scriptExec{fn: func(c call, _ int) (string, error) {
		if strings.Contains(c.command, substr) {
			return "", errors.New("boom")
		}
		return "", nil
	}}
}

const deferFlow = `
name: w
steps:
  - id: d1
    defer: {steps: [{id: c1, run: cleanup1}]}
  - id: d2
    defer: {steps: [{id: c2, run: cleanup2}]}
  - id: a
    run: work
  - id: d3
    defer: {steps: [{id: c3, run: cleanup3}]}
`

func TestDeferRunsLIFOOnSuccess(t *testing.T) {
	ex := failing("never")
	run, err := runWith(t, ex, deferFlow, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3,cleanup2,cleanup1" {
		t.Errorf("order = %s", got)
	}
}

func TestDeferRunsAfterFailureAndSkipsUnreached(t *testing.T) {
	ex := failing("work")
	run, err := runWith(t, ex, deferFlow, nil)
	if err == nil || !strings.Contains(err.Error(), `step "a" failed`) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup2,cleanup1" {
		t.Errorf("order = %s", got)
	}
	if run.Steps[0].Status != store.Success || run.Steps[3].Status != store.Skipped {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

type execFunc struct {
	cmds []string
	fn   func(ctx context.Context, c string) (string, error)
}

func (e *execFunc) Exec(ctx context.Context, c, _ string, _ []string) (string, error) {
	e.cmds = append(e.cmds, c)
	return e.fn(ctx, c)
}

func TestDeferRunsAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var deferCtxErr error
	ex := &execFunc{fn: func(ctx context.Context, c string) (string, error) {
		if c == "work" {
			cancel()
		} else { // the deferred "cleanup": it must not see the cancellation
			deferCtxErr = ctx.Err()
		}
		return "", nil
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}\n  - {id: b, run: more}")
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(ex.cmds, ","); got != "work,cleanup" || deferCtxErr != nil {
		t.Errorf("cmds = %s ctxErr = %v", got, deferCtxErr)
	}
}

func TestFailingDeferFailsRunButOthersContinue(t *testing.T) {
	ex := failing("cleanup2")
	run, err := runWith(t, ex, deferFlow, nil)
	if err == nil || !strings.Contains(err.Error(), `step "d2" failed`) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3,cleanup2,cleanup1" {
		t.Errorf("order = %s", got)
	}
	if run.Steps[1].Status != store.Failed || run.Steps[0].Status != store.Success {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

func TestFailingDeferKeepsOriginalError(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", errors.New("boom") }}
	run, err := runWith(t, ex, deferFlow, nil)
	if err == nil || !strings.HasPrefix(run.Error, `step "a" failed: boom`+"\n") || !strings.Contains(run.Error, `step "d1" failed`) || err.Error() != run.Error {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestDeferAllowFailure(t *testing.T) {
	ex := failing("cleanup")
	y := "name: w\nsteps:\n  - {id: d, allow_failure: true, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err != nil || run.Status != store.Success || run.Steps[0].Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestDeferSeesRunStatusAndError(t *testing.T) {
	y := `
name: w
steps:
  - id: d
    defer:
      steps:
        - {id: ok, run: "ok {{.run.status}}", when: '{{eq .run.status "success"}}'}
        - {id: bad, prompt: "bad {{.run.status}} {{.run.error}}", when: '{{eq .run.status "failed"}}'}
  - {id: a, run: work}
`
	ex := failing("never")
	if _, err := runWith(t, ex, y, nil); err != nil || strings.Join(cmds(ex), ",") != "work,ok success" {
		t.Fatalf("success: err = %v cmds = %v", err, cmds(ex))
	}
	ex = failing("work")
	_, err := runWith(t, ex, y, nil)
	got := ex.calls
	if err == nil || len(got) != 2 || !strings.HasPrefix(got[1].stdin, "bad failed step") || !strings.Contains(got[1].stdin, "boom") {
		t.Fatalf("failure: err = %v calls = %v", err, got)
	}
}

func TestDeferInLoopRunsEachIteration(t *testing.T) {
	y := `
name: w
steps:
  - id: l
    loop:
      max: 3
      steps:
        - {id: d, defer: {steps: [{id: c, run: "cleanup {{.loop.index}}"}]}}
        - {id: a, run: "work {{.loop.index}}"}
`
	ex := failing("never")
	run, err := runWith(t, ex, y, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work 1,cleanup 1,work 2,cleanup 2,work 3,cleanup 3" {
		t.Errorf("order = %s", got)
	}
	ex = failing("work 2")
	run, err = runWith(t, ex, y, nil)
	if err == nil || strings.Join(cmds(ex), ",") != "work 1,cleanup 1,work 2,cleanup 2" {
		t.Fatalf("failure: err = %v cmds = %v", err, cmds(ex))
	}
	if run.Steps[0].Iterations[1].Steps[0].Deferred[0].Status != store.Success {
		t.Errorf("deferred result = %+v", run.Steps[0].Iterations[1].Steps[0])
	}
}

func TestDeferResultsPersistedAndNotified(t *testing.T) {
	ms := &memStore{}
	var updates []store.Run
	e := Engine{Exec: failing("never"), Store: ms, OnUpdate: func(r store.Run) { updates = append(updates, r) }}
	if _, err := e.Run(context.Background(), wf(t, deferFlow), nil); err != nil {
		t.Fatal(err)
	}
	last := ms.saves[len(ms.saves)-1]
	if last.Steps[0].Deferred[0].Status != store.Success || last.Steps[0].Status != store.Success || len(updates) != len(ms.saves) {
		t.Errorf("last = %+v updates = %d saves = %d", last.Steps, len(updates), len(ms.saves))
	}
	sawPending := false
	for _, u := range ms.saves {
		if u.Steps[0].Status == store.Pending && len(u.Steps[0].Deferred) == 1 {
			sawPending = true
		}
	}
	if !sawPending {
		t.Errorf("registered defer never observed as pending")
	}
}
