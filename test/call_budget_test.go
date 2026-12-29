package test

import (
	"testing"

	"github.com/ChristophBe/dev-flow/internal/engine"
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

// The project's own orchestrator must fit the call budget at its worst case, so raising a loop max
// in develop.yaml or the issue limit of develop-issues fails here and not in a long run. When it
// fails: raise engine.MaxCallsPerTree and update the worked example in docs/TEMPLATES.md.
func TestDevelopIssuesFitsTheCallBudget(t *testing.T) {
	all, err := workflow.Load("../.dev-flow/workflows")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]workflow.Workflow{}
	for _, w := range all {
		byName[w.Name] = w
	}
	orchestrator, ok := byName["develop-issues"]
	if !ok {
		t.Fatal("develop-issues is not loaded")
	}
	if got := worstCalls(orchestrator.Steps, byName); got > engine.MaxCallsPerTree {
		t.Errorf("develop-issues needs up to %d calls, the cap engine.MaxCallsPerTree is %d (see docs/TEMPLATES.md)", got, engine.MaxCallsPerTree)
	}
}
