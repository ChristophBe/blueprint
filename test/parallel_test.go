package test

import (
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// TestParallelBlock runs two sleeping shell steps in a parallel block: the wall
// time is about the longer one, not the sum, and run.json holds the branches.
func TestParallelBlock(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"par.yaml": `
name: par
steps:
  - id: both
    parallel:
      steps:
        - {id: a, run: 'sleep 1; echo A'}
        - {id: b, run: 'sleep 1; echo B'}
  - {id: join, run: 'echo "{{.steps.a.output | trim}}" "{{.steps.b.output | trim}}"'}
`})
	start := time.Now()
	code, r := runJSON(t, bin, dir, "par")
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Errorf("took %s, branches did not run in parallel", elapsed)
	}
	if code != 0 || r.Status != store.Success || len(r.Steps) != 2 {
		t.Fatalf("code %d, run %+v", code, r)
	}
	both := r.Steps[0]
	if both.Status != store.Success || len(both.Branches) != 2 || both.Branches[0].ID != "a" || both.Branches[1].ID != "b" {
		t.Fatalf("parallel step = %+v", both)
	}
	if got := both.Branches[0].Output + both.Branches[1].Output; got != "A\nB\n" && got != "AB" {
		t.Errorf("branch outputs = %q", got)
	}
	if r.Steps[1].Status != store.Success {
		t.Errorf("join = %+v", r.Steps[1])
	}
}
