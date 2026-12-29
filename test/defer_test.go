package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const deferred = `
name: deferred
params: {fail: {default: "no"}}
steps:
  - id: cleanup
    defer:
      steps:
        - {id: tidy, run: 'echo "tidy {{.run.status}}" > "$BLUEPRINT_RUN_DIR/tidy.txt"; echo tidy {{.run.status}}'}
  - id: work
    run: test "{{.params.fail}}" = no
  - id: late
    defer:
      steps: [{id: never, run: echo never}]
`

func TestDefer(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"deferred.yaml": deferred})

	t.Run("runs after success", func(t *testing.T) {
		code, r := runJSON(t, bin, dir, "deferred")
		tidy, _ := r.Step("tidy")
		if code != 0 || r.Status != store.Success || strings.TrimSpace(tidy.Output) != "tidy success" {
			t.Fatalf("code %d, run %+v", code, r)
		}
		if late, _ := r.Step("late"); late.Status != store.Success {
			t.Errorf("late = %+v", late)
		}
	})

	t.Run("runs after failure", func(t *testing.T) {
		code, r := runJSON(t, bin, dir, "deferred", "-p", "fail=yes")
		tidy, _ := r.Step("tidy")
		if code != 1 || r.Status != store.Failed || strings.TrimSpace(tidy.Output) != "tidy failed" {
			t.Fatalf("code %d, run %+v", code, r)
		}
		if late, _ := r.Step("late"); late.Status != store.Skipped || len(late.Deferred) != 0 {
			t.Errorf("unregistered defer must be skipped: %+v", late)
		}
		if !strings.Contains(r.Error, `step "work" failed`) {
			t.Errorf("error = %q", r.Error)
		}
		// persisted and readable afterwards
		b, err := os.ReadFile(filepath.Join(dir, ".blueprint", "runs", r.ID, "tidy.txt"))
		if err != nil || strings.TrimSpace(string(b)) != "tidy failed" {
			t.Errorf("tidy.txt = %q, %v", b, err)
		}
		_, out, _ := exec1(t, bin, dir, "result", r.ID, "tidy")
		if strings.TrimSpace(out) != "tidy failed" {
			t.Errorf("result = %q", out)
		}
	})
}
