package mcp

import (
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func TestListPendingCarriesNameOverMCP(t *testing.T) {
	cs := connect(t)
	var run store.Run
	structured(t, call(t, cs, "run_workflow", map[string]any{"workflow": "gate", "name": "my\tgate"}), &run)
	r := call(t, cs, "list_pending", map[string]any{})
	if !strings.Contains(text(r), `"name":"my gate"`) {
		t.Errorf("list_pending: %s", text(r))
	}
	// leave no waiting run behind
	call(t, cs, "answer_step", map[string]any{"run_id": run.ID, "step": "ask", "text": "x"})
}
