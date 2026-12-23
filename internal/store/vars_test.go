package store

import (
	"path/filepath"
	"testing"
)

func TestVarsRoundTripAndClone(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	r := Run{ID: "20240101-000000-aa", Workflow: "w", Vars: map[string]string{"x": "1"}}
	if err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(r.ID)
	if err != nil || got.Vars["x"] != "1" {
		t.Fatalf("got = %+v err = %v", got, err)
	}
	c := r.Clone()
	c.Vars["x"] = "2"
	if r.Vars["x"] != "1" {
		t.Error("Clone shares Vars")
	}
	if (Run{}).Clone().Vars != nil {
		t.Error("nil Vars must stay nil")
	}
}
