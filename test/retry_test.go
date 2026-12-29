package test

import (
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestRetryFlakyCommand retries a command that fails twice before it succeeds.
func TestRetryFlakyCommand(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"flaky.yaml": `
name: flaky
steps:
  - id: flaky
    run: 'echo x >> "$BLUEPRINT_RUN_DIR/count"; test "$(wc -l < "$BLUEPRINT_RUN_DIR/count")" -ge 3'
    timeout: 30s
    retry: {max: 2, delay: 10ms}
`})
	code, r := runJSON(t, bin, dir, "flaky")
	step, _ := r.Step("flaky")
	if code != 0 || r.Status != store.Success || step.Attempt != 3 {
		t.Fatalf("code %d, attempt %d, run %+v", code, step.Attempt, r)
	}
}
