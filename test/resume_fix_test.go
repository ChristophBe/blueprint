package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestResumeFixAfterEditingTheWorkflow: a failed run continues with the edited workflow and keeps the earlier outputs.
func TestResumeFixAfterEditingTheWorkflow(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"fixme.yaml": `
name: fixme
steps:
  - {id: one, run: 'echo $$'}
  - {id: two, run: 'exit 1'}
  - {id: three, run: 'echo "{{.steps.one.output | trim}} {{.steps.two.output | trim}}"'}
`})
	code, r := runJSON(t, bin, dir, "fixme")
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("first run: code %d, %+v", code, r)
	}
	one, _ := r.Step("one")
	edited := "name: fixme\nsteps:\n  - {id: one, run: 'echo $$'}\n  - {id: two, run: 'echo repaired'}\n  - {id: three, run: 'echo \"{{.steps.one.output | trim}} {{.steps.two.output | trim}}\"'}\n"
	must(t, os.WriteFile(filepath.Join(dir, ".blueprint", "workflows", "fixme.yaml"), []byte(edited), 0o644))

	if code, _, _ := exec1(t, bin, dir, "resume", r.ID, "--quiet"); code == 0 {
		t.Fatal("resume of an edited workflow without --fix succeeded")
	}
	if code, _, errOut := exec1(t, bin, dir, "resume", r.ID, "--fix", "--quiet"); code != 0 {
		t.Fatalf("resume --fix: %d %s", code, errOut)
	}
	got := readRun(t, dir, r.ID)
	three, _ := got.Step("three")
	if want := strings.TrimSpace(one.Output) + " repaired"; got.Status != store.Success || strings.TrimSpace(three.Output) != want {
		t.Fatalf("resumed run %s, three = %q, want %q", got.Status, three.Output, want)
	}
}
