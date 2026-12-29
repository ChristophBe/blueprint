package test

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestDeferInsideALoopRunsEveryIteration: an iteration's defers run LIFO when that iteration ends,
// also after a tolerated failure, and the run-level defer runs once at the very end.
func TestDeferInsideALoopRunsEveryIteration(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"loopdefer.yaml": `
name: loopdefer
steps:
  - id: outer
    defer:
      steps:
        - {id: bye, run: 'echo "bye" >> "$BLUEPRINT_RUN_DIR/order.txt"'}
  - id: each
    loop:
      max: 3
      steps:
        - id: tidy
          defer:
            steps:
              - {id: first_registered, run: 'echo "i{{.loop.index}}-registered-first" >> "$BLUEPRINT_RUN_DIR/order.txt"'}
        - id: tidy2
          defer:
            steps:
              - {id: second_registered, run: 'echo "i{{.loop.index}}-registered-second" >> "$BLUEPRINT_RUN_DIR/order.txt"'}
        - id: work
          run: 'echo "i{{.loop.index}}-work" >> "$BLUEPRINT_RUN_DIR/order.txt"; test {{.loop.index}} -ne 2'
          allow_failure: true
`})
	code, r := runJSON(t, bin, dir, "loopdefer")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d, run %s, %s", code, r.Status, r.Error)
	}
	_, out, _ := exec1(t, bin, dir, "runs")
	got := strings.Join(lines(t, runFile(dir, r.ID, "order.txt")), ",")
	want := strings.Join([]string{
		"i1-work", "i1-registered-second", "i1-registered-first",
		"i2-work", "i2-registered-second", "i2-registered-first",
		"i3-work", "i3-registered-second", "i3-registered-first",
		"bye",
	}, ",")
	if got != want {
		t.Errorf("order:\n got %s\nwant %s\n(runs: %s)", got, want, out)
	}
}

// TestDeferRunsWhenALoopStepFails: a failing step in an iteration still runs that iteration's defers.
func TestDeferRunsWhenALoopStepFails(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"loopfail.yaml": `
name: loopfail
steps:
  - id: each
    loop:
      max: 3
      steps:
        - id: tidy
          defer:
            steps: [{id: undo, run: 'echo "undo{{.loop.index}}" >> "$BLUEPRINT_RUN_DIR/order.txt"'}]
        - {id: boom, run: exit 1}
`})
	code, r := runJSON(t, bin, dir, "loopfail")
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("code %d, run %s", code, r.Status)
	}
	if got := strings.Join(lines(t, runFile(dir, r.ID, "order.txt")), ","); got != "undo1" {
		t.Errorf("order = %s, want only the first iteration's defer", got)
	}
}
