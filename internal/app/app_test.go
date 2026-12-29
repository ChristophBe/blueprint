package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

func project(t *testing.T) App {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	y := `
name: demo
params: {who: {required: true}}
agent: cat
steps:
  - id: one
    run: echo hello {{.params.who}}
  - id: two
    prompt: "again {{.steps.one.output}}"
`
	must(t, os.WriteFile(filepath.Join(wd, "demo.yaml"), []byte(y), 0o644))
	return App{Dir: dir}
}

func TestRunAndResult(t *testing.T) {
	a := project(t)
	run, err := a.Run(context.Background(), "demo", map[string]string{"who": "Ada"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.Result(run.ID, "one")
	if err != nil || strings.TrimSpace(out) != "hello Ada" {
		t.Errorf("one = %q %v", out, err)
	}
	// last step by default: cat echoes the prompt built from step one's result
	out, _ = a.Result(run.ID, "")
	if !strings.Contains(out, "again hello Ada") {
		t.Errorf("last = %q", out)
	}
	runs, _ := a.Runs()
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Errorf("runs = %v", runs)
	}
}

func TestErrors(t *testing.T) {
	a := project(t)
	ctx := context.Background()
	if _, err := a.Run(ctx, "nope", nil, nil); err == nil || !strings.Contains(err.Error(), "unknown workflow") {
		t.Errorf("unknown: %v", err)
	}
	if _, err := a.Run(ctx, "demo", nil, nil); err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("missing param: %v", err)
	}
	if _, err := a.Result("nope", ""); err == nil {
		t.Error("unknown run should fail")
	}
	run, _ := a.Run(ctx, "demo", map[string]string{"who": "x"}, nil)
	if _, err := a.Result(run.ID, "zzz"); err == nil {
		t.Error("unknown step should fail")
	}
	// broken template in project surfaces from Workflows
	must(t, os.WriteFile(filepath.Join(a.Dir, ".blueprint", "workflows", "bad.yaml"), []byte("name: x"), 0o644))
	if _, err := a.Workflows(); err == nil {
		t.Error("expected load error")
	}
	if _, err := a.Run(ctx, "demo", nil, nil); err == nil {
		t.Error("Run should surface load error")
	}
}

func TestFailedStepStillReturnsRun(t *testing.T) {
	a := project(t)
	must(t, os.WriteFile(filepath.Join(a.Dir, ".blueprint", "workflows", "fail.yaml"),
		[]byte("name: fail\nsteps: [{id: x, run: 'exit 4'}]"), 0o644))
	run, err := a.Run(context.Background(), "fail", nil, nil)
	if err == nil || run.Status != "failed" || run.ID == "" {
		t.Errorf("run = %+v err = %v", run, err)
	}
}

func gateProject(t *testing.T) App {
	t.Helper()
	a := App{Dir: t.TempDir(), Poll: time.Millisecond}
	wd := filepath.Join(a.Dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	must(t, os.WriteFile(filepath.Join(wd, "gated.yaml"), []byte(`
name: gated
steps:
  - id: ask
    input: "Name?"
  - id: ok
    approve: "Go ahead with {{.steps.ask.output}}?"
  - id: done
    run: 'echo {{.steps.ask.output}} {{.steps.ok.output}}'
`), 0o644))
	return a
}

// waitPending waits until step is pending and returns it.
func waitPending(t *testing.T, a App, step string) Pending {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ps, err := a.Pending()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			if p.Step == step {
				return p
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("step %s never waited", step)
	return Pending{}
}

func TestGatesAreAnsweredAcrossProcessBoundary(t *testing.T) {
	a := gateProject(t)
	done := make(chan store.Run, 1)
	go func() { r, _ := a.Run(context.Background(), "gated", nil, nil); done <- r }()

	p := waitPending(t, a, "ask")
	if p.Kind != "input" || p.Question != "Name?" || p.Workflow != "gated" || p.RunID == "" {
		t.Fatalf("pending = %+v", p)
	}
	if err := a.Answer(p.RunID, "ask", store.Answer{Text: "Ada", Approved: true}); err != nil {
		t.Fatal(err)
	}
	p = waitPending(t, a, "ok")
	if p.Kind != "approve" || p.Question != "Go ahead with Ada?" {
		t.Fatalf("pending = %+v", p)
	}
	if err := a.Answer(p.RunID, "ok", store.Answer{Text: "fine", Approved: true}); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.Status != store.Success {
		t.Fatalf("run = %+v", r)
	}
	if out, _ := a.Result(r.ID, "done"); strings.TrimSpace(out) != "Ada fine" {
		t.Errorf("done = %q", out)
	}
	if ps, _ := a.Pending(); len(ps) != 0 {
		t.Errorf("nothing may be pending after the run: %v", ps)
	}
}

func TestResumeAStoppedRunAtItsGate(t *testing.T) {
	a := gateProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan store.Run, 1)
	go func() { r, _ := a.Run(ctx, "gated", nil, nil); done <- r }()
	p := waitPending(t, a, "ask")
	cancel()
	if r := <-done; r.Status != store.Stopped {
		t.Fatalf("stopped run = %+v", r)
	}

	resumed := make(chan store.Run, 1)
	go func() { r, _ := a.Resume(context.Background(), p.RunID, nil); resumed <- r }()
	waitPending(t, a, "ask")
	must(t, a.Answer(p.RunID, "ask", store.Answer{Text: "Ada", Approved: true}))
	waitPending(t, a, "ok")
	must(t, a.Answer(p.RunID, "ok", store.Answer{Text: "fine", Approved: true}))
	r := <-resumed
	if r.ID != p.RunID || r.Status != store.Success {
		t.Fatalf("resumed run = %+v", r)
	}
	if out, _ := a.Result(r.ID, "done"); strings.TrimSpace(out) != "Ada fine" {
		t.Errorf("done = %q", out)
	}
}

func TestResumeAFailedRunKeepsFinishedSteps(t *testing.T) {
	a := project(t)
	must(t, os.WriteFile(filepath.Join(a.Dir, ".blueprint", "workflows", "flaky.yaml"),
		[]byte("name: flaky\nsteps:\n  - {id: first, run: 'echo $$'}\n  - {id: second, run: 'cat ready'}"), 0o644))
	run, err := a.Run(context.Background(), "flaky", nil, nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	must(t, os.WriteFile(filepath.Join(a.Dir, "ready"), []byte("yes"), 0o644))
	got, err := a.Resume(context.Background(), run.ID, nil)
	if err != nil || got.Status != store.Success || got.ID != run.ID {
		t.Fatalf("resumed = %+v err = %v", got, err)
	}
	if first, _ := got.Step("first"); first.Output != run.Steps[0].Output {
		t.Errorf("finished step ran again: %q vs %q", first.Output, run.Steps[0].Output)
	}
	if out, _ := a.Result(run.ID, "second"); strings.TrimSpace(out) != "yes" {
		t.Errorf("second = %q", out)
	}
}

func TestResumeRefusals(t *testing.T) {
	a := project(t)
	st := a.store()
	steps := func(ids ...string) []store.StepResult {
		var out []store.StepResult
		for _, id := range ids {
			out = append(out, store.StepResult{ID: id, Status: store.Pending})
		}
		return out
	}
	runs := []store.Run{
		{ID: "live", Workflow: "demo", Status: store.Running, Steps: steps("one", "two")},
		{ID: "done", Workflow: "demo", Status: store.Success, Steps: steps("one", "two")},
		{ID: "gone", Workflow: "nope", Status: store.Failed, Steps: steps("one", "two")},
		{ID: "more", Workflow: "demo", Status: store.Failed, Steps: steps("one", "two", "three")},
		{ID: "renamed", Workflow: "demo", Status: store.Stopped, Steps: steps("one", "zwei")},
		{ID: "child", Workflow: "demo", Status: store.Stopped, Parent: "mother", Steps: steps("one", "two")},
		// stored by an older version: it has no workflow fingerprint (Def)
		{ID: "legacy", Workflow: "demo", Status: store.Stopped, Steps: steps("one", "two")},
	}
	for _, r := range runs {
		must(t, st.Save(r))
	}
	must(t, st.Touch("live"))
	tests := []struct{ id, want string }{
		{"live", "cannot be resumed"},
		{"done", "cannot be resumed"},
		{"gone", "unknown workflow"},
		{"more", "changed"},
		{"renamed", "changed"},
		{"child", "called by run mother"},
		{"legacy", "start a new run"},
		{"missing", "not found"},
	}
	for _, tt := range tests {
		r, err := a.Resume(context.Background(), tt.id, nil)
		if err == nil || !strings.Contains(err.Error(), tt.want) || r.ID != "" {
			t.Errorf("%s: run = %+v err = %v, want %q", tt.id, r, err, tt.want)
		}
	}
	// a refused resume leaves the stored run as it was
	for _, want := range runs {
		got, err := st.Get(want.ID)
		if err != nil || got.Status != want.Status || got.Owner != "" || got.Error != "" {
			t.Errorf("%s: stored = %+v err = %v, want it unchanged (%s)", want.ID, got, err, want.Status)
		}
	}
	if _, err := os.Stat(st.Dir("missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a resume of an unknown run left a directory behind: %v", err)
	}
}

// A run whose process died (stale) is resumed by exactly one of two concurrent
// resumes; the other one is refused.
func TestConcurrentResumesOfAStaleRun(t *testing.T) {
	a := project(t)
	st := a.store()
	// a real run carries the workflow fingerprint a resume needs; then it "dies"
	dead, err := a.Run(context.Background(), "demo", map[string]string{"who": "Ada"}, nil)
	must(t, err)
	dead.ID, dead.Status = "dead", store.Running
	dead.Steps[1] = store.StepResult{ID: "two", Status: store.Pending}
	must(t, st.Save(dead))
	old := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(filepath.Join(st.Dir("dead"), "run.json"), old, old))
	if got, _ := st.Get("dead"); !got.Stale {
		t.Fatalf("run = %+v, want it stale", got)
	}

	const n = 2
	results := make(chan store.Run, n)
	for range n {
		go func() { r, _ := a.Resume(context.Background(), "dead", nil); results <- r }()
	}
	started := 0
	for range n {
		if r := <-results; r.ID != "" {
			started++
			if r.Owner == "" || r.Owner == dead.Owner {
				t.Errorf("owner = %q (was %q), want a new one", r.Owner, dead.Owner)
			}
			if r.Status != store.Success || r.Stale {
				t.Errorf("resumed = %+v", r)
			}
		}
	}
	if started != 1 {
		t.Errorf("%d resumes started, want 1", started)
	}
}

// Two gates of one parallel block wait at once; the second one can be answered
// before the first, although Waiting() only reports the first.
func TestAnswerSecondOfTwoWaitingGates(t *testing.T) {
	a := App{Dir: t.TempDir(), Poll: time.Millisecond}
	wd := filepath.Join(a.Dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	must(t, os.WriteFile(filepath.Join(wd, "two.yaml"), []byte(`
name: two
steps:
  - id: p
    parallel:
      steps:
        - {id: q1, input: "one?"}
        - {id: q2, input: "two?"}
`), 0o644))
	done := make(chan store.Run, 1)
	go func() { r, _ := a.Run(context.Background(), "two", nil, nil); done <- r }()

	p := waitPending(t, a, "q1")
	deadline := time.Now().Add(3 * time.Second)
	for {
		r, err := a.store().Get(p.RunID)
		must(t, err)
		n := 0
		for _, row := range r.Rows() {
			if row.Step.Status == store.Waiting {
				n++
			}
		}
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("both gates never waited")
		}
		time.Sleep(2 * time.Millisecond)
	}
	must(t, a.Answer(p.RunID, "q2", store.Answer{Text: "b", Approved: true}))
	must(t, a.Answer(p.RunID, "q1", store.Answer{Text: "a", Approved: true}))
	if r := <-done; r.Status != store.Success {
		t.Fatalf("run = %+v", r)
	}
}

func TestAnswerErrors(t *testing.T) {
	a := gateProject(t)
	done := make(chan store.Run, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { r, _ := a.Run(ctx, "gated", nil, nil); done <- r }()
	p := waitPending(t, a, "ask")

	if err := a.Answer("nope", "ask", store.Answer{}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("unknown run: %v", err)
	}
	if err := a.Answer(p.RunID, "ok", store.Answer{Approved: true}); err == nil || !strings.Contains(err.Error(), "not waiting") {
		t.Errorf("step that is not waiting: %v", err)
	}
	if err := a.Answer(p.RunID, "zzz", store.Answer{Approved: true}); err == nil {
		t.Error("unknown step must fail")
	}
	if err := a.Answer(p.RunID, "ask", store.Answer{Text: "x", Approved: false}); err == nil || !strings.Contains(err.Error(), "cannot be rejected") {
		t.Errorf("rejecting an input: %v", err)
	}
	cancel()
	if r := <-done; r.Status != store.Stopped {
		t.Errorf("cancelled run = %+v", r)
	}
	if err := a.Answer(p.RunID, "ask", store.Answer{Approved: true}); err == nil {
		t.Error("a finished run cannot be answered")
	}
	if ps, _ := a.Pending(); len(ps) != 0 {
		t.Errorf("finished run must not be pending: %v", ps)
	}
}
