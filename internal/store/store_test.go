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
	must(t, os.MkdirAll(s.Dir("bad"), 0o755))
	must(t, os.WriteFile(filepath.Join(s.Dir("bad"), "run.json"), []byte("{"), 0o644))
	if _, err := s.Get("bad"); err == nil {
		t.Error("expected corrupt JSON error")
	}
	if _, err := s.List(); err == nil {
		t.Error("List should surface corrupt run")
	}
}

func TestSaveError(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(f, nil, 0o644))
	if err := (Store{Root: f}).Save(Run{ID: "x"}); err == nil {
		t.Error("expected error when root is a file")
	}
}

func TestNewIDUnique(t *testing.T) {
	first, second := NewID(), NewID()
	if first == second {
		t.Errorf("ids must differ, both are %q", first)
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
	r.Warnings = make([]string, 1, 4) // spare capacity: an append on the clone must not leak
	r.Warnings[0] = "w"
	c := r.Clone()
	c.Warnings[0] = "changed"
	c.Warnings = append(c.Warnings, "more")
	if r.Warnings[0] != "w" || len(r.Warnings) != 1 || r.Warnings[:2][1] != "" {
		t.Error("clone shares warnings with the original")
	}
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
	must(t, s.Save(Run{ID: "20240101-000000-zz", Started: t0}))
	must(t, s.Save(Run{ID: "20240101-000000-aa", Started: t0.Add(500 * time.Millisecond)}))
	runs, _ := s.List()
	if runs[0].ID != "20240101-000000-aa" {
		t.Errorf("order = %s, %s", runs[0].ID, runs[1].ID)
	}
}

func TestAnswers(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if _, ok, err := s.TakeAnswer("r1", "gate"); ok || err != nil {
		t.Fatalf("no answer yet: %v %v", ok, err)
	}
	if err := s.PutAnswer("r1", "gate", Answer{Text: "go on", Approved: true}); err != nil {
		t.Fatal(err)
	}
	a, ok, err := s.TakeAnswer("r1", "gate")
	if err != nil || !ok || a.Text != "go on" || !a.Approved {
		t.Fatalf("answer = %+v %v %v", a, ok, err)
	}
	if _, ok, _ := s.TakeAnswer("r1", "gate"); ok {
		t.Error("an answer may be taken only once")
	}
	if entries, _ := os.ReadDir(filepath.Join(s.Dir("r1"), "answers")); len(entries) != 0 {
		t.Errorf("leftover files: %v", entries)
	}
}

func TestAnswerClearAndOverwrite(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.ClearAnswer("r1", "gate"); err != nil {
		t.Errorf("clearing nothing must be fine: %v", err)
	}
	must(t, s.PutAnswer("r1", "gate", Answer{Text: "old"}))
	must(t, s.PutAnswer("r1", "gate", Answer{Text: "new"}))
	if a, _, _ := s.TakeAnswer("r1", "gate"); a.Text != "new" {
		t.Errorf("answer = %+v", a)
	}
	must(t, s.PutAnswer("r1", "gate", Answer{Text: "stale"}))
	if err := s.ClearAnswer("r1", "gate"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.TakeAnswer("r1", "gate"); ok {
		t.Error("cleared answer must be gone")
	}
}

func TestAnswerErrors(t *testing.T) {
	s := Store{Root: t.TempDir()}
	for _, ids := range [][2]string{{"", "g"}, {"r", ""}, {"../x", "g"}, {"r", "a/b"}, {"r", ".."}, {`r\x`, "g"}} {
		if err := s.PutAnswer(ids[0], ids[1], Answer{}); err == nil {
			t.Errorf("PutAnswer(%q,%q) must fail", ids[0], ids[1])
		}
		if _, _, err := s.TakeAnswer(ids[0], ids[1]); err == nil {
			t.Errorf("TakeAnswer(%q,%q) must fail", ids[0], ids[1])
		}
		if err := s.ClearAnswer(ids[0], ids[1]); err == nil {
			t.Errorf("ClearAnswer(%q,%q) must fail", ids[0], ids[1])
		}
	}
	// corrupt answers are reported once and then removed
	must(t, os.MkdirAll(filepath.Join(s.Dir("r"), "answers"), 0o755))
	must(t, os.WriteFile(filepath.Join(s.Dir("r"), "answers", "g.json"), []byte("{"), 0o644))
	if _, _, err := s.TakeAnswer("r", "g"); err == nil {
		t.Error("corrupt answer must be an error")
	}
	if _, ok, err := s.TakeAnswer("r", "g"); ok || err != nil {
		t.Errorf("corrupt answer must be dropped: %v %v", ok, err)
	}
	// run dir is a file: cannot create answers dir
	f := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(f, nil, 0o644))
	if err := (Store{Root: f}).PutAnswer("r", "g", Answer{}); err == nil {
		t.Error("expected error when root is a file")
	}
}

func TestRunWaiting(t *testing.T) {
	r := loopRun()
	if _, ok := r.Waiting(); ok {
		t.Error("nothing waits")
	}
	r.Steps[1].Iterations[1].Steps[1] = StepResult{ID: "verify", Status: Waiting, Kind: "approve", Question: "ok?"}
	w, ok := r.Waiting()
	if !ok || w.ID != "verify" || w.Question != "ok?" {
		t.Errorf("waiting = %+v %v", w, ok)
	}
}

// Readers must never see a partially written run.json while it is saved over and over.
func TestSaveIsAtomicForConcurrentReaders(t *testing.T) {
	s := Store{Root: t.TempDir()}
	big := Run{ID: "r", Status: Running}
	for i := 0; i < 200; i++ {
		big.Steps = append(big.Steps, StepResult{ID: "s", Output: strings.Repeat("x", 500)})
	}
	must(t, s.Save(big))
	done := make(chan struct{})
	errs := make(chan error, 1)
	go func() {
		defer close(done)
		for i := 0; i < 300; i++ {
			if err := s.Save(big); err != nil {
				errs <- err
				return
			}
		}
	}()
	for reading := true; reading; {
		select {
		case <-done:
			reading = false
		default:
		}
		if _, err := s.Get("r"); err != nil {
			t.Fatalf("reader saw a broken run: %v", err)
		}
	}
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}
	if entries, _ := os.ReadDir(s.Dir("r")); len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
}

func TestListSkipsRunsWithoutRunJSON(t *testing.T) {
	s := Store{Root: t.TempDir()}
	must(t, os.MkdirAll(s.Dir("20260101-000000-aaaaaa"), 0o755)) // created, first Save pending
	must(t, s.Save(Run{ID: "20260101-000000-bbbbbb", Workflow: "w", Status: Running}))
	runs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != "20260101-000000-bbbbbb" {
		t.Fatalf("runs = %+v", runs)
	}
}
