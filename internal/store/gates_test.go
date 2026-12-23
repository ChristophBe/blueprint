package store

import "testing"

func TestGatesListsEveryWaitingStep(t *testing.T) {
	r := Run{ID: "r", Steps: []StepResult{
		{ID: "p", Status: Running, Branches: []StepResult{
			{ID: "a", Status: Waiting, Kind: "input", Question: "qa?"},
			{ID: "b", Status: Waiting, Kind: "approve", Question: "qb?"},
			{ID: "c", Status: Running, CallGate: &Gate{Run: "child", Step: "x", Question: "qc?"}},
		}},
	}}
	gs := r.Gates()
	if len(gs) != 3 || gs[0].Step != "a" || gs[1].Step != "b" || gs[2].Run != "child" {
		t.Fatalf("Gates = %+v", gs)
	}
	if g, ok := r.Gate(); !ok || g != gs[0] {
		t.Errorf("Gate = %+v %v", g, ok)
	}
	if got := len(r.WaitingSteps()); got != 2 {
		t.Errorf("WaitingSteps = %d", got)
	}
}
