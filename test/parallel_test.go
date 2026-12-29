package test

import (
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestParallelBlock runs two shell steps that each wait for the other's flag
// file: they only finish if both run at the same time (a sequential run times
// out and fails). run.json holds the branches.
func TestParallelBlock(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"par.yaml": `
name: par
steps:
  - id: both
    parallel:
      steps:
        - {id: a, run: 'touch "{{.run.dir}}/a.flag"; i=0; while [ ! -f "{{.run.dir}}/b.flag" ]; do i=$((i+1)); [ $i -gt 200 ] && exit 1; sleep 0.05; done; echo A'}
        - {id: b, run: 'touch "{{.run.dir}}/b.flag"; i=0; while [ ! -f "{{.run.dir}}/a.flag" ]; do i=$((i+1)); [ $i -gt 200 ] && exit 1; sleep 0.05; done; echo B'}
  - {id: join, run: 'echo "{{.steps.a.output | trim}}" "{{.steps.b.output | trim}}"'}
`})
	code, r := runJSON(t, bin, dir, "par")
	if code != 0 || r.Status != store.Success || len(r.Steps) != 2 {
		t.Fatalf("code %d, run %+v", code, r)
	}
	both := r.Steps[0]
	if both.Status != store.Success || len(both.Branches) != 2 || both.Branches[0].ID != "a" || both.Branches[1].ID != "b" {
		t.Fatalf("parallel step = %+v", both)
	}
	if a, b := both.Branches[0].Output, both.Branches[1].Output; a != "A\n" || b != "B\n" {
		t.Errorf("branch outputs = %q, %q", a, b)
	}
	if r.Steps[1].Status != store.Success {
		t.Errorf("join = %+v", r.Steps[1])
	}
}
