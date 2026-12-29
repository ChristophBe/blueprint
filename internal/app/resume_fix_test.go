package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestResumeFixPassesTheFlag(t *testing.T) {
	a := project(t)
	path := filepath.Join(a.Dir, ".blueprint", "workflows", "flaky.yaml")
	must(t, os.WriteFile(path, []byte("name: flaky\nsteps:\n  - {id: first, run: 'echo $$'}\n  - {id: second, run: 'exit 1'}"), 0o644))
	run, err := a.Run(context.Background(), "flaky", nil, nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	must(t, os.WriteFile(path, []byte("name: flaky\nsteps:\n  - {id: first, run: 'echo $$'}\n  - {id: second, run: 'echo fixed'}"), 0o644))
	if r, err := a.Resume(context.Background(), run.ID, false, nil); err == nil || r.ID != "" {
		t.Fatalf("without fix: run = %+v err = %v, want a refusal", r, err)
	}
	got, err := a.Resume(context.Background(), run.ID, true, nil)
	if err != nil || got.Status != store.Success || got.ID != run.ID {
		t.Fatalf("with fix: run = %+v err = %v", got, err)
	}
	if first, _ := got.Step("first"); first.Output != run.Steps[0].Output {
		t.Errorf("finished step ran again: %q vs %q", first.Output, run.Steps[0].Output)
	}
	if out, _ := a.Result(run.ID, "second"); strings.TrimSpace(out) != "fixed" {
		t.Errorf("second = %q", out)
	}
}
