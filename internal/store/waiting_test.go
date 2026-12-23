package store

import "testing"

func TestWaitingStepsListsEveryGate(t *testing.T) {
	r := Run{ID: "r", Steps: []StepResult{
		{ID: "p", Status: Running, Branches: []StepResult{
			{ID: "a", Status: Waiting, Kind: "input", Question: "qa?"},
			{ID: "b", Status: Success},
			{ID: "c", Status: Waiting, Kind: "approve", Question: "qc?"},
		}},
	}}
	got := r.WaitingSteps()
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "c" {
		t.Errorf("WaitingSteps = %+v", got)
	}
	if len((Run{}).WaitingSteps()) != 0 {
		t.Error("empty run waits")
	}
}
