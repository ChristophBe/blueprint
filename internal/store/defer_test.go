package store

import "testing"

func TestDeferredRowsAndClone(t *testing.T) {
	r := Run{Steps: []StepResult{
		{ID: "d", Status: Success, Deferred: []StepResult{{ID: "c", Status: Success, Output: "x"}}},
	}}
	rows := r.Rows()
	if len(rows) != 2 || rows[1].Step.ID != "c" || rows[1].Depth != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if s, ok := r.Step("c"); !ok || s.Output != "x" {
		t.Errorf("Step(c) = %+v %v", s, ok)
	}
	c := r.Clone()
	c.Steps[0].Deferred[0].Output = "changed"
	if r.Steps[0].Deferred[0].Output != "x" {
		t.Error("clone shares deferred state")
	}
}
