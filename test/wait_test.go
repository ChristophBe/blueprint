package test

import (
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestWaitPollingLoop runs a loop that polls a counter file, paced by a wait step.
func TestWaitPollingLoop(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"poll.yaml": `
name: poll
steps:
  - id: poll
    loop:
      max: 5
      until: '{{ eq .steps.check.status "success" }}'
      steps:
        - id: check
          run: 'echo x >> "$BLUEPRINT_RUN_DIR/count"; test "$(wc -l < "$BLUEPRINT_RUN_DIR/count")" -ge 3'
          allow_failure: true
        - id: pause
          wait: 10ms
          when: '{{ ne .steps.check.status "success" }}'
`})
	code, r := runJSON(t, bin, dir, "poll")
	poll, _ := r.Step("poll")
	if code != 0 || r.Status != store.Success || len(poll.Iterations) != 3 {
		t.Fatalf("code %d, run %+v", code, r)
	}
}
