package engine

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestParallelTimeoutCancelsBranches(t *testing.T) {
	ex := &ctxExec{}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    timeout: 20ms
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
`)
	if err == nil || !strings.Contains(err.Error(), "timeout after 20ms") || run.Steps[0].Status != store.Failed {
		t.Fatalf("err = %v step = %+v", err, run.Steps[0])
	}
	if ex.ended != 2 {
		t.Errorf("%d branches saw their context end, want 2", ex.ended)
	}
}
