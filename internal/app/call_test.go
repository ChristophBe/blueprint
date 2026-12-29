package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

func callProject(t *testing.T) App {
	t.Helper()
	a := App{Dir: t.TempDir(), Poll: time.Millisecond}
	wd := filepath.Join(a.Dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	must(t, os.WriteFile(filepath.Join(wd, "callee.yaml"), []byte(`
name: callee
params: {tag: {required: true}}
steps:
  - id: ask
    input: "Confirm {{.params.tag}}?"
  - id: out
    run: echo built {{.params.tag}} {{.steps.ask.output}}
`), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "caller.yaml"), []byte(`
name: caller
params: {version: {default: "1.0"}}
steps:
  - id: build
    call: callee
    with: {tag: "{{.params.version}}"}
`), 0o644))
	return a
}

// eventually polls cond until it holds or the timeout passes.
func eventually(timeout time.Duration, cond func() bool) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return false
}

func TestCallEndToEnd(t *testing.T) {
	a := callProject(t)
	type result struct {
		run store.Run
		err error
	}
	done := make(chan result, 1)
	go func() {
		run, err := a.Run(context.Background(), "caller", nil, nil)
		done <- result{run, err}
	}()
	// The gate of the child run is listed and answerable. The engine clears a
	// stale answer before it marks the step waiting, so an answer given once
	// Pending lists the gate is never lost; only the wait for it is polled,
	// with a deadline that tolerates a loaded machine.
	var p Pending
	if !eventually(30*time.Second, func() bool {
		ps, err := a.Pending()
		if err != nil {
			t.Fatal(err)
		}
		if len(ps) == 0 {
			return false
		}
		p = ps[0]
		return true
	}) {
		t.Fatal("no pending gate")
	}
	if p.Workflow != "callee" || p.Step != "ask" || !strings.Contains(p.Question, "1.0") {
		t.Fatalf("pending = %+v", p)
	}
	if err := a.Answer(p.RunID, p.Step, store.Answer{Text: "yes", Approved: true}); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.err != nil || res.run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", res.run, res.err)
	}
	step := res.run.Steps[0]
	if step.Call != p.RunID || step.CallWorkflow != "callee" || strings.TrimSpace(step.Output) != "built 1.0 yes" {
		t.Errorf("step = %+v", step)
	}
	runs, _ := a.Runs()
	if len(runs) != 2 {
		t.Errorf("stored runs = %d, want 2", len(runs))
	}
	out, _ := a.Result(res.run.ID, "")
	if strings.TrimSpace(out) != "built 1.0 yes" {
		t.Errorf("result = %q", out)
	}
}
