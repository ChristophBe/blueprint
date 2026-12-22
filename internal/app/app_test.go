package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func project(t *testing.T) App {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".dev-flow", "workflows")
	os.MkdirAll(wd, 0o755)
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
	os.WriteFile(filepath.Join(wd, "demo.yaml"), []byte(y), 0o644)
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
	os.WriteFile(filepath.Join(a.Dir, ".dev-flow", "workflows", "bad.yaml"), []byte("name: x"), 0o644)
	if _, err := a.Workflows(); err == nil {
		t.Error("expected load error")
	}
	if _, err := a.Run(ctx, "demo", nil, nil); err == nil {
		t.Error("Run should surface load error")
	}
}

func TestFailedStepStillReturnsRun(t *testing.T) {
	a := project(t)
	os.WriteFile(filepath.Join(a.Dir, ".dev-flow", "workflows", "fail.yaml"),
		[]byte("name: fail\nsteps: [{id: x, run: 'exit 4'}]"), 0o644)
	run, err := a.Run(context.Background(), "fail", nil, nil)
	if err == nil || run.Status != "failed" || run.ID == "" {
		t.Errorf("run = %+v err = %v", run, err)
	}
}
