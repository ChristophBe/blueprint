package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristophBe/dev-flow/internal/app"
)

func connect(t *testing.T) *sdk.ClientSession {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".dev-flow", "workflows")
	os.MkdirAll(wd, 0o755)
	os.WriteFile(filepath.Join(wd, "ok.yaml"), []byte("name: ok\nparams: {x: {required: true}}\nsteps: [{id: s, run: 'echo {{.params.x}}'}]"), 0o644)
	os.WriteFile(filepath.Join(wd, "loop.yaml"), []byte("name: loop\nsteps: [{id: l, loop: {max: 2, steps: [{id: s, run: 'echo in-loop'}]}}]"), 0o644)
	os.WriteFile(filepath.Join(wd, "bad.yaml"), []byte("name: bad\nsteps: [{id: s, run: 'exit 1'}]"), 0o644)

	ctx := context.Background()
	ct, st := sdk.NewInMemoryTransports()
	if _, err := NewServer(app.App{Dir: dir}).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *sdk.ClientSession, tool string, args any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res
}

func text(r *sdk.CallToolResult) string {
	b, _ := json.Marshal(r.StructuredContent)
	return string(b) + " " + func() string {
		var s string
		for _, c := range r.Content {
			if tc, ok := c.(*sdk.TextContent); ok {
				s += tc.Text
			}
		}
		return s
	}()
}

func TestTools(t *testing.T) {
	cs := connect(t)

	if r := call(t, cs, "list_workflows", map[string]any{}); r.IsError || !strings.Contains(text(r), `"ok"`) {
		t.Errorf("list_workflows: %s", text(r))
	}

	r := call(t, cs, "run_workflow", map[string]any{"workflow": "ok", "params": map[string]string{"x": "hi"}})
	if r.IsError || !strings.Contains(text(r), `"status":"success"`) {
		t.Fatalf("run_workflow: %s", text(r))
	}
	var run struct{ ID string }
	b, _ := json.Marshal(r.StructuredContent)
	json.Unmarshal(b, &run)

	if r := call(t, cs, "get_result", map[string]any{"run_id": run.ID, "step": "s"}); r.IsError || !strings.Contains(text(r), "hi") {
		t.Errorf("get_result: %s", text(r))
	}
	if r := call(t, cs, "list_runs", map[string]any{}); r.IsError || !strings.Contains(text(r), run.ID) {
		t.Errorf("list_runs: %s", text(r))
	}
}

func TestToolErrors(t *testing.T) {
	cs := connect(t)

	// a failing workflow is data, not a protocol error
	if r := call(t, cs, "run_workflow", map[string]any{"workflow": "bad"}); r.IsError || !strings.Contains(text(r), `"status":"failed"`) {
		t.Errorf("failed run: %s", text(r))
	}
	for name, args := range map[string]map[string]any{
		"unknown workflow": {"workflow": "nope"},
		"missing param":    {"workflow": "ok"},
	} {
		if r := call(t, cs, "run_workflow", args); !r.IsError {
			t.Errorf("%s: expected tool error, got %s", name, text(r))
		}
	}
	if r := call(t, cs, "get_result", map[string]any{"run_id": "nope"}); !r.IsError {
		t.Errorf("unknown run: expected tool error, got %s", text(r))
	}
}

func TestLoopWorkflowOverMCP(t *testing.T) {
	cs := connect(t)
	r := call(t, cs, "run_workflow", map[string]any{"workflow": "loop"})
	if r.IsError || !strings.Contains(text(r), `"iterations"`) || !strings.Contains(text(r), "in-loop") {
		t.Fatalf("run_workflow: %s", text(r))
	}
	if r := call(t, cs, "list_workflows", map[string]any{}); !strings.Contains(text(r), `"loop"`) {
		t.Errorf("list_workflows: %s", text(r))
	}
	if r := call(t, cs, "list_runs", map[string]any{}); r.IsError || !strings.Contains(text(r), "iterations") {
		t.Errorf("list_runs: %s", text(r))
	}
}
