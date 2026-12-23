package store

import "testing"

func TestBranchesInLatestRowsAndWaiting(t *testing.T) {
	r := Run{ID: "r", Steps: []StepResult{
		{ID: "p", Status: Running, Branches: []StepResult{
			{ID: "a", Status: Success, Output: "A"},
			{ID: "b", Status: Waiting, Kind: "input", Question: "q?"},
		}},
	}}
	if s, ok := r.Step("a"); !ok || s.Output != "A" {
		t.Errorf("Step(a) = %+v %v", s, ok)
	}
	rows := r.Rows()
	if len(rows) != 3 || rows[1].Depth != 1 || rows[1].Path != "p/parallel/a" || rows[2].Path != "p/parallel/b" {
		t.Errorf("rows = %+v", rows)
	}
	if w, ok := r.Waiting(); !ok || w.ID != "b" {
		t.Errorf("Waiting = %+v %v", w, ok)
	}
	if g, ok := r.Gate(); !ok || g.Step != "b" || g.Run != "r" {
		t.Errorf("Gate = %+v %v", g, ok)
	}
	c := r.Clone()
	c.Steps[0].Branches[0].Output = "changed"
	if r.Steps[0].Branches[0].Output != "A" {
		t.Error("Clone shares branch state")
	}
}
