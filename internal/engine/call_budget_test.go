package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// worstCalls is the most call steps one run of the steps can execute, with every loop at its max and
// every called workflow counted too (each call step itself included).
func worstCalls(steps []workflow.Step, byName map[string]workflow.Workflow) int {
	n := 0
	for _, s := range steps {
		if s.Call != "" {
			n += 1 + worstCalls(byName[s.Call].Steps, byName)
		}
		if s.Loop != nil {
			n += s.Loop.Max * worstCalls(s.Loop.Steps, byName)
		}
		if s.Defer != nil {
			n += worstCalls(s.Defer.Steps, byName)
		}
		if s.Parallel != nil {
			n += worstCalls(s.Parallel.Steps, byName)
		}
	}
	return n
}

// The budget is derived from the real workflows: all 50 issues of develop-issues, each at its worst
// case, must fit. Raising a loop max in develop.yaml or the issue limit fails here, not in a long run.
func TestCallBudgetFitsDevelopIssues(t *testing.T) {
	all, err := workflow.Load("../../.dev-flow/workflows")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]workflow.Workflow{}
	for _, w := range all {
		byName[w.Name] = w
	}
	if got := 1 + worstCalls(byName["develop"].Steps, byName); got != 14 {
		t.Errorf("worst case of one develop run = %d calls, the comment at maxCallsPerTree says 14", got)
	}
	if got := worstCalls(byName["develop-issues"].Steps, byName); got > maxCallsPerTree {
		t.Errorf("develop-issues needs up to %d calls, the cap is %d", got, maxCallsPerTree)
	}
}

// ctxExec records whether the context of each command had a deadline.
type ctxExec struct{ deadlines []bool }

func (c *ctxExec) Exec(ctx context.Context, _, _ string, _ []string) (string, error) {
	_, has := ctx.Deadline()
	c.deadlines = append(c.deadlines, has)
	return "", nil
}

// Neither a step nor a run has a timeout (docs/TEMPLATES.md): the commands of a run and of a called
// run get a context without a deadline. Only defer blocks are bounded.
func TestStepsAndCalledRunsHaveNoTimeout(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: s, run: echo y}, {id: c, call: callee}]")
	ex := &ctxExec{}
	if _, err := (Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}).Run(context.Background(), caller, nil); err != nil {
		t.Fatal(err)
	}
	if len(ex.deadlines) != 2 {
		t.Fatalf("commands run = %d, want 2", len(ex.deadlines))
	}
	for i, has := range ex.deadlines {
		if has {
			t.Errorf("command %d ran with a deadline", i)
		}
	}
}

// An allow_failure call in a loop reports its own outcome in every iteration: a failed, a skipped
// and a successful call must not leak their status into the next iteration (develop-issues' record
// step reads it to tell an issue that got a PR from one that did not).
func TestLoopCallStatusIsPerIteration(t *testing.T) {
	callee := wf(t, "name: callee\nparams: {n: {required: true}}\nsteps: [{id: a, run: 'echo run-{{.params.n}}'}]")
	caller := wf(t, `
name: caller
steps:
  - id: l
    loop:
      max: 4
      steps:
        - id: c
          when: '{{ ne .loop.index 3 }}'
          allow_failure: true
          call: callee
          with: {n: '{{ .loop.index }}'}
        - id: r
          run: echo it{{ .loop.index }}-{{ .steps.c.status }}
`)
	ex := &fakeExec{fail: map[string]error{"echo run-2": errors.New("boom")}}
	if _, err := (Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}).Run(context.Background(), caller, nil); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range ex.calls {
		if strings.HasPrefix(c.command, "echo it") {
			got = append(got, c.command)
		}
	}
	want := []string{"echo it1-success", "echo it2-failed", "echo it3-skipped", "echo it4-success"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("statuses = %q, want %q", got, want)
	}
}

// A call that hits the call budget fails its step like any other error, so an allow_failure call
// reports "failed" and the loop goes on.
func TestCallBudgetFailureIsAFailedStatus(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, fmt.Sprintf(`
name: caller
steps:
  - id: l
    loop:
      max: %d
      steps:
        - id: c
          allow_failure: true
          call: callee
        - id: r
          run: echo st-{{ .steps.c.status }}
`, maxCallsPerTree+1))
	ex := &fakeExec{}
	if _, err := (Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}).Run(context.Background(), caller, nil); err != nil {
		t.Fatal(err)
	}
	var failed, ok int
	for _, c := range ex.calls {
		switch c.command {
		case "echo st-failed":
			failed++
		case "echo st-success":
			ok++
		}
	}
	if ok != maxCallsPerTree || failed != 1 {
		t.Errorf("success %d failed %d, want %d and 1", ok, failed, maxCallsPerTree)
	}
}
