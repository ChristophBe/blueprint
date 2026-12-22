package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveGetList(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	if runs, err := s.List(); err != nil || len(runs) != 0 {
		t.Fatalf("empty list: %v %v", runs, err)
	}
	r1 := Run{ID: "20240101-000000-aa", Workflow: "w", Status: Success,
		Steps: []StepResult{{ID: "a", Status: Success, Output: "hi"}}}
	r2 := Run{ID: "20240102-000000-bb", Workflow: "w", Status: Failed}
	for _, r := range []Run{r1, r2} {
		if err := s.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(r1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := got.Step("a"); !ok || st.Output != "hi" {
		t.Errorf("step a = %+v", st)
	}
	if _, ok := got.Step("zzz"); ok {
		t.Error("unexpected step")
	}
	runs, _ := s.List()
	if len(runs) != 2 || runs[0].ID != r2.ID {
		t.Errorf("want newest first, got %v", runs)
	}
}

func TestGetErrors(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if _, err := s.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	os.MkdirAll(s.Dir("bad"), 0o755)
	os.WriteFile(filepath.Join(s.Dir("bad"), "run.json"), []byte("{"), 0o644)
	if _, err := s.Get("bad"); err == nil {
		t.Error("expected corrupt JSON error")
	}
	if _, err := s.List(); err == nil {
		t.Error("List should surface corrupt run")
	}
}

func TestSaveError(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o644)
	if err := (Store{Root: f}).Save(Run{ID: "x"}); err == nil {
		t.Error("expected error when root is a file")
	}
}

func TestNewIDUnique(t *testing.T) {
	if NewID() == NewID() {
		t.Error("ids must differ")
	}
}
