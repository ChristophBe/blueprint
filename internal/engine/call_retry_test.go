package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// childRuns returns the status of every saved run of the given workflow.
func childRuns(m *memStore, name string) map[string]string {
	ids := map[string]string{}
	for _, r := range m.saves {
		if r.Workflow == name {
			ids[r.ID] = r.Status
		}
	}
	return ids
}

func TestCallRetryStartsAFreshChild(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee, retry: {max: 2}}]")
	st := &memStore{}
	run, err := Engine{Exec: &flakyExec{failures: 1}, Store: st, Resolver: resolverOf(callee), Sleep: (&sleepLog{}).sleep}.Run(context.Background(), caller, nil)
	if err != nil || run.Steps[0].Attempt != 2 || run.Steps[0].Output != "ok" {
		t.Fatalf("step = %+v err = %v", run.Steps[0], err)
	}
	kids := childRuns(st, "callee")
	failed, ok := 0, 0
	for _, s := range kids {
		switch s {
		case store.Failed:
			failed++
		case store.Success:
			ok++
		}
	}
	if len(kids) != 2 || failed != 1 || ok != 1 {
		t.Errorf("child runs = %v", kids)
	}
	if kids[run.Steps[0].Call] != store.Success {
		t.Errorf("step points to %q, want the successful child of %v", run.Steps[0].Call, kids)
	}
}

func TestCallTimeoutCancelsTheChild(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: slow, run: sleep}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee, timeout: 20ms}]")
	ex := &ctxExec{}
	st := &memStore{}
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "timeout after 20ms") || run.Steps[0].Status != store.Failed {
		t.Fatalf("err = %v step = %+v", err, run.Steps[0])
	}
	kids := childRuns(st, "callee")
	if len(kids) != 1 {
		t.Fatalf("child runs = %v", kids)
	}
	for id, s := range kids {
		if s == store.Running {
			t.Errorf("child %s is still %v", id, s)
		}
	}
	if ex.ended != 1 {
		t.Errorf("the child's command did not see its context end")
	}
}

func TestCallRetriesCountAgainstTheBudget(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee, retry: {max: 20}}]")
	ex := &flakyExec{failures: 1000}
	e := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee), Sleep: (&sleepLog{}).sleep}
	// the budget is shared by the whole call tree; start with two calls left
	e.budget = &callBudget{n: maxCallsPerTree - 2}
	_, err := e.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "calls in one call tree") || ex.calls != 2 {
		t.Errorf("err = %v child steps = %d", err, ex.calls)
	}
}
