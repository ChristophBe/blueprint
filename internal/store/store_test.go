package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSaveGetList(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	if runs, err := s.List(); err != nil || len(runs) != 0 {
		t.Fatalf("empty list: %v %v", runs, err)
	}
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	r1 := Run{ID: "20240101-000000-aa", Workflow: "w", Status: Success, Started: t0,
		Steps: []StepResult{{ID: "a", Status: Success, Output: "hi"}}}
	r2 := Run{ID: "20240102-000000-bb", Workflow: "w", Status: Failed, Started: t0.Add(time.Hour)}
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

func loopRun() Run {
	return Run{ID: "r", Steps: []StepResult{
		{ID: "a", Status: Success, Output: "A"},
		{ID: "loop", Status: Running, Max: 3, Iterations: []Iteration{
			{Index: 1, Steps: []StepResult{{ID: "fix", Status: Success, Output: "f1"}, {ID: "verify", Status: Failed, Output: "v1"}}},
			{Index: 2, Steps: []StepResult{{ID: "fix", Status: Success, Output: "f2"}, {ID: "verify", Status: Pending}}},
		}},
	}}
}

func TestLatestKeepsLastExecutedInnerResult(t *testing.T) {
	r := loopRun()
	if s, ok := r.Step("fix"); !ok || s.Output != "f2" {
		t.Errorf("fix = %+v", s)
	}
	// verify is still pending in iteration 2: iteration 1's result stays visible
	if s, _ := r.Step("verify"); s.Output != "v1" || s.Status != Failed {
		t.Errorf("verify = %+v", s)
	}
	if s, ok := r.Step("loop"); !ok || len(s.Iterations) != 2 {
		t.Errorf("loop = %+v", s)
	}
	if _, ok := r.Step("nope"); ok {
		t.Error("unexpected step")
	}
}

func TestRowsShowCurrentIteration(t *testing.T) {
	rows := loopRun().Rows()
	var got []string
	for _, r := range rows {
		got = append(got, r.Step.ID+":"+string(rune('0'+r.Depth)))
	}
	want := "a:0 loop:0 fix:1 verify:1"
	if strings.Join(got, " ") != want {
		t.Errorf("rows = %v, want %s", got, want)
	}
	if rows[3].Step.Status != Pending {
		t.Error("rows must show the current iteration's state")
	}
}

func TestCloneIsDeep(t *testing.T) {
	r := loopRun()
	c := r.Clone()
	c.Steps[1].Iterations[0].Steps[0].Output = "changed"
	c.Steps[0].Output = "changed"
	if r.Steps[1].Iterations[0].Steps[0].Output != "f1" || r.Steps[0].Output != "A" {
		t.Error("clone shares state with the original")
	}
	if (Run{}).Clone().Steps != nil {
		t.Error("nil steps must stay nil")
	}
}

func TestLoopRunRoundTrip(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(loopRun()); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("r")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.Step("verify"); v.Output != "v1" || got.Steps[1].Max != 3 {
		t.Errorf("round trip lost loop data: %+v", got.Steps[1])
	}
}

func TestListOrdersBySubSecondStartTime(t *testing.T) {
	s := Store{Root: t.TempDir()}
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	// same second, "zz" id sorts first by id but started earlier
	s.Save(Run{ID: "20240101-000000-zz", Started: t0})
	s.Save(Run{ID: "20240101-000000-aa", Started: t0.Add(500 * time.Millisecond)})
	runs, _ := s.List()
	if runs[0].ID != "20240101-000000-aa" {
		t.Errorf("order = %s, %s", runs[0].ID, runs[1].ID)
	}
}
