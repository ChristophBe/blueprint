package store

import (
	"path/filepath"
	"testing"
)

func TestCallFieldsSurviveSaveAndGet(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	r := Run{ID: "20240101-000000-cc", Workflow: "w", Status: Running,
		Steps: []StepResult{{ID: "c", Status: Running, Call: "child-id", CallWorkflow: "callee", CallWaiting: "ask: Name?"}}}
	if err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st := got.Steps[0]; st.Call != "child-id" || st.CallWorkflow != "callee" || st.CallWaiting != "ask: Name?" {
		t.Errorf("step = %+v", st)
	}
}
