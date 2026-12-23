package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func project(t *testing.T) App {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".dev-flow", "workflows")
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
	must(t, os.WriteFile(filepath.Join(a.Dir, ".dev-flow", "workflows", "bad.yaml"), []byte("name: x"), 0o644))
	if _, err := a.Workflows(); err == nil {
		t.Error("expected load error")
	}
	if _, err := a.Run(ctx, "demo", nil, nil); err == nil {
		t.Error("Run should surface load error")
	}
}

func TestFailedStepStillReturnsRun(t *testing.T) {
	a := project(t)
	must(t, os.WriteFile(filepath.Join(a.Dir, ".dev-flow", "workflows", "fail.yaml"),
		[]byte("name: fail\nsteps: [{id: x, run: 'exit 4'}]"), 0o644))
	run, err := a.Run(context.Background(), "fail", nil, nil)
	if err == nil || run.Status != "failed" || run.ID == "" {
		t.Errorf("run = %+v err = %v", run, err)
	}
}

func gateProject(t *testing.T) App {
	t.Helper()
	a := App{Dir: t.TempDir(), Poll: time.Millisecond}
	wd := filepath.Join(a.Dir, ".dev-flow", "workflows")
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

// Two gates of one parallel block wait at once; the second one can be answered
// before the first, although Waiting() only reports the first.
func TestAnswerSecondOfTwoWaitingGates(t *testing.T) {
	a := App{Dir: t.TempDir(), Poll: time.Millisecond}
	wd := filepath.Join(a.Dir, ".dev-flow", "workflows")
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
	if r := <-done; r.Status != store.Failed {
		t.Errorf("cancelled run = %+v", r)
	}
	if err := a.Answer(p.RunID, "ask", store.Answer{Approved: true}); err == nil {
		t.Error("a finished run cannot be answered")
	}
	if ps, _ := a.Pending(); len(ps) != 0 {
		t.Errorf("finished run must not be pending: %v", ps)
	}
}
