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

func callProject(t *testing.T) App {
	t.Helper()
	a := App{Dir: t.TempDir(), Poll: time.Millisecond}
	wd := filepath.Join(a.Dir, ".dev-flow", "workflows")
	os.MkdirAll(wd, 0o755)
	os.WriteFile(filepath.Join(wd, "callee.yaml"), []byte(`
name: callee
params: {tag: {required: true}}
steps:
  - id: ask
    input: "Confirm {{.params.tag}}?"
  - id: out
    run: echo built {{.params.tag}} {{.steps.ask.output}}
`), 0o644)
	os.WriteFile(filepath.Join(wd, "caller.yaml"), []byte(`
name: caller
params: {version: {default: "1.0"}}
steps:
  - id: build
    call: callee
    with: {tag: "{{.params.version}}"}
`), 0o644)
	return a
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
	// the gate of the child run is listed and answerable
	var p Pending
	deadline := time.Now().Add(10 * time.Second)
	for {
		ps, err := a.Pending()
		if err != nil {
			t.Fatal(err)
		}
		if len(ps) > 0 {
			p = ps[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no pending gate")
		}
		time.Sleep(5 * time.Millisecond)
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
