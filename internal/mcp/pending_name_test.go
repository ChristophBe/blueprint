package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestListPendingCarriesNameOverMCP(t *testing.T) {
	cs := connect(t)
	var run store.Run
	structured(t, call(t, cs, "run_workflow", map[string]any{"workflow": "gate", "name": "my\tgate"}), &run)
	r := call(t, cs, "list_pending", map[string]any{})
	if !strings.Contains(text(r), `"name":"my gate"`) {
		t.Errorf("list_pending: %s", text(r))
	}
	// leave no run behind: answer it and wait until it has finished writing to the temp dir
	if r := call(t, cs, "answer_step", map[string]any{"run_id": run.ID, "step": "ask", "text": "x"}); r.IsError {
		t.Fatalf("answer_step: %s", text(r))
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		structured(t, call(t, cs, "get_run", map[string]any{"run_id": run.ID}), &run)
		if run.Status != store.Running {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish: %+v", run)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
