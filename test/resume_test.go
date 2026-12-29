package test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// A run that always fails at step two, after registering a defer.
const resumable = `
name: resumable
steps:
  - id: tidy
    defer:
      steps:
        - {id: undo, run: 'echo undone >> "$BLUEPRINT_RUN_DIR/undo.txt"'}
  - id: one
    run: 'echo first'
  - id: two
    run: 'exit 1'
  - id: three
    run: echo three
`

func lines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	return strings.Fields(string(b))
}

// TestResumeRefusesAFailedRunThatRanItsDefers: the defers undid what the steps made, so the run cannot continue.
func TestResumeRefusesAFailedRunThatRanItsDefers(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"resumable.yaml": resumable})
	code, r := runJSON(t, bin, dir, "resumable")
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("first run: code %d, %+v", code, r)
	}
	// the defer ran when the run failed, so it must be refused: it undid what the steps made
	code, _, errOut := exec1(t, bin, dir, "resume", r.ID)
	if code == 0 {
		t.Fatalf("resume of a failed run that ran its defers succeeded: %s", errOut)
	}
}

// TestResumeAfterStop stops a run with SIGINT and continues it under the same id.
func TestResumeAfterStop(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"stoppable.yaml": `
name: stoppable
steps:
  - id: cleanup
    defer:
      steps:
        - {id: undo, run: 'echo undone >> "$BLUEPRINT_RUN_DIR/undo.txt"'}
  - id: one
    run: 'echo one >> "$BLUEPRINT_RUN_DIR/runs.txt"; echo first'
  - id: slow
    run: 'echo started >> "$BLUEPRINT_RUN_DIR/runs.txt"; if [ -f "$BLUEPRINT_RUN_DIR/go" ]; then echo done; else sleep 60; fi'
  - id: three
    run: 'echo "{{.steps.one.output | trim}} then {{.steps.slow.output | trim}}"'
`})
	bg := startBg(t, bin, dir, "run", "stoppable", "--json")
	var runDir string
	waitFor(t, 20*time.Second, "the slow step to start", func() bool {
		ms, _ := filepath.Glob(filepath.Join(dir, ".blueprint", "runs", "*", "runs.txt"))
		if len(ms) == 1 && len(lines(t, ms[0])) == 2 {
			runDir = filepath.Dir(ms[0])
			return true
		}
		return false
	})
	must(t, bg.cmd.Process.Signal(syscall.SIGINT))
	if code := bg.wait(t, 20*time.Second); code != 1 {
		t.Fatalf("stopped run exit code = %d, want 1\n%s", code, bg.stderr.String())
	}
	id := filepath.Base(runDir)
	stopped := readRun(t, dir, id)
	if stopped.Status != store.Stopped {
		t.Fatalf("status = %s, want stopped", stopped.Status)
	}
	if one, _ := stopped.Step("one"); one.Status != store.Success {
		t.Errorf("one = %+v", one)
	}
	if got := lines(t, filepath.Join(runDir, "undo.txt")); len(got) != 0 {
		t.Errorf("defers ran after ctrl+c: %v", got)
	}

	must(t, os.WriteFile(filepath.Join(runDir, "go"), nil, 0o644))
	code, out, errOut := exec1(t, bin, dir, "resume", id, "--json")
	if code != 0 {
		t.Fatalf("resume: %d\n%s\n%s", code, out, errOut)
	}
	r := readRun(t, dir, id)
	if r.Status != store.Success || r.ID != id {
		t.Fatalf("resumed run = %+v", r)
	}
	three, _ := r.Step("three")
	if strings.TrimSpace(three.Output) != "first then done" {
		t.Errorf("three = %q", three.Output)
	}
	// "one" ran once, "slow" twice (interrupted + again)
	if got := strings.Join(lines(t, filepath.Join(runDir, "runs.txt")), ","); got != "one,started,started" {
		t.Errorf("runs.txt = %s", got)
	}
	// the defer ran when the resumed run ended
	if got := lines(t, filepath.Join(runDir, "undo.txt")); len(got) != 1 {
		t.Errorf("undo.txt = %v", got)
	}
	// a finished run cannot be resumed
	if code, _, _ := exec1(t, bin, dir, "resume", id); code == 0 {
		t.Error("resume of a successful run succeeded")
	}
}

// TestResumeFailedRunWithoutDefers: a failed run without defers continues at the failed step.
func TestResumeFailedRunWithoutDefers(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"plain.yaml": `
name: plain
steps:
  - id: one
    run: 'echo one >> "$BLUEPRINT_RUN_DIR/runs.txt"; echo first'
  - id: two
    run: 'echo two >> "$BLUEPRINT_RUN_DIR/runs.txt"; test -f "$BLUEPRINT_RUN_DIR/fixed" && echo second'
  - id: three
    run: 'echo "{{.steps.one.output | trim}}+{{.steps.two.output | trim}}"'
`})
	code, r := runJSON(t, bin, dir, "plain")
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("first run: code %d, %+v", code, r)
	}
	runDir := filepath.Join(dir, ".blueprint", "runs", r.ID)
	must(t, os.WriteFile(filepath.Join(runDir, "fixed"), nil, 0o644))

	if code, _, errOut := exec1(t, bin, dir, "resume", r.ID, "--quiet"); code != 0 {
		t.Fatalf("resume: %d %s", code, errOut)
	}
	got := readRun(t, dir, r.ID)
	three, _ := got.Step("three")
	if got.Status != store.Success || strings.TrimSpace(three.Output) != "first+second" {
		t.Fatalf("resumed run %s, three = %q", got.Status, three.Output)
	}
	if run := strings.Join(lines(t, filepath.Join(runDir, "runs.txt")), ","); run != "one,two,two" {
		t.Errorf("runs.txt = %s: finished steps must not run again, the failed one must", run)
	}
	if code, _, _ := exec1(t, bin, dir, "resume", "no-such-run"); code == 0 {
		t.Error("resume of an unknown run succeeded")
	}
}
