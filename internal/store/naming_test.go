package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNameAndDescriptionRoundTripAndOldRuns(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	r := Run{ID: "20240101-000000-aa", Workflow: "w", Name: "nm", Status: Success,
		Steps: []StepResult{{ID: "a", Description: "desc", Status: Success}}}
	if err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(r.ID)
	if err != nil || got.Name != "nm" || got.Steps[0].Description != "desc" {
		t.Fatalf("got %+v %v", got, err)
	}
	if c := got.Clone(); c.Name != "nm" || c.Steps[0].Description != "desc" {
		t.Errorf("clone lost fields: %+v", c)
	}
	dir := filepath.Join(s.Root, "20240102-000000-bb")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"id":"20240102-000000-bb","workflow":"w","status":"success","steps":[{"id":"a","status":"success","output":""}]}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if o, err := s.Get("20240102-000000-bb"); err != nil || o.Name != "" || o.Steps[0].Description != "" {
		t.Errorf("old run: %+v %v", o, err)
	}
}
