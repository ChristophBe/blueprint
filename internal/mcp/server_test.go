package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/store"
)

func connect(t *testing.T) *sdk.ClientSession {
	t.Helper()
	cs, _ := connectIn(t)
	return cs
}

// connectIn also returns the directory that holds the project's workflow files.
func connectIn(t *testing.T) (*sdk.ClientSession, string) {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	must(t, os.WriteFile(filepath.Join(wd, "ok.yaml"), []byte("name: ok\nparams: {x: {required: true}}\nsteps: [{id: s, run: 'echo {{.params.x}}'}]"), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "loop.yaml"), []byte("name: loop\nsteps: [{id: l, loop: {max: 2, steps: [{id: s, run: 'echo in-loop'}]}}]"), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "gate.yaml"), []byte("name: gate\nsteps:\n  - {id: ask, input: 'Name?'}\n  - {id: hi, run: 'echo hi {{.steps.ask.output}}'}"), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "deferred.yaml"), []byte("name: deferred\nsteps: [{id: d, defer: {steps: [{id: c, run: 'echo cleanup-ran'}]}}, {id: s, run: 'echo work'}]"), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "bad.yaml"), []byte("name: bad\nsteps: [{id: s, run: 'exit 1'}]"), 0o644))

	ctx := context.Background()
	ct, st := sdk.NewInMemoryTransports()
	if _, err := NewServer(ctx, app.App{Dir: dir, Poll: time.Millisecond}).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cs.Close(); err != nil {
			t.Logf("close session: %v", err)
		}
	})
	return cs, wd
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
	must(t, json.Unmarshal(b, &run))

	if r := call(t, cs, "get_result", map[string]any{"run_id": run.ID, "step": "s"}); r.IsError || !strings.Contains(text(r), "hi") {
		t.Errorf("get_result: %s", text(r))
	}
	if r := call(t, cs, "list_runs", map[string]any{}); r.IsError || !strings.Contains(text(r), run.ID) {
		t.Errorf("list_runs: %s", text(r))
	}
}

func TestRunWorkflowNameOverMCP(t *testing.T) {
	cs := connect(t)
	r := call(t, cs, "run_workflow", map[string]any{"workflow": "ok", "name": "my\tname", "params": map[string]string{"x": "hi"}})
	if r.IsError || !strings.Contains(text(r), `"name":"my name"`) {
		t.Fatalf("run_workflow name: %s", text(r))
	}
	if r := call(t, cs, "list_runs", map[string]any{}); !strings.Contains(text(r), `"name":"my name"`) {
		t.Errorf("list_runs: %s", text(r))
	}
}

func TestDeferWorkflowOverMCP(t *testing.T) {
	cs := connect(t)
	r := call(t, cs, "run_workflow", map[string]any{"workflow": "deferred"})
	if r.IsError || !strings.Contains(text(r), `"deferred"`) || !strings.Contains(text(r), "cleanup-ran") {
		t.Fatalf("run_workflow: %s", text(r))
	}
	var run struct{ ID string }
	b, _ := json.Marshal(r.StructuredContent)
	must(t, json.Unmarshal(b, &run))
	if r := call(t, cs, "get_result", map[string]any{"run_id": run.ID, "step": "c"}); r.IsError || !strings.Contains(text(r), "cleanup-ran") {
		t.Errorf("get_result of a defer body step: %s", text(r))
	}
	if r := call(t, cs, "list_runs", map[string]any{}); r.IsError || !strings.Contains(text(r), `"deferred"`) {
		t.Errorf("list_runs: %s", text(r))
	}
}

func TestResumeRunOverMCP(t *testing.T) {
	cs := connect(t)
	ids := map[string]string{}
	for wf, params := range map[string]map[string]string{"bad": {}, "ok": {"x": "hi"}} {
		r := call(t, cs, "run_workflow", map[string]any{"workflow": wf, "params": params})
		var run struct{ ID string }
		b, _ := json.Marshal(r.StructuredContent)
		must(t, json.Unmarshal(b, &run))
		ids[wf] = run.ID
	}
	// a failed run is continued under its id; failing again is data, not a protocol error
	r := call(t, cs, "resume_run", map[string]any{"run_id": ids["bad"]})
	if r.IsError || !strings.Contains(text(r), `"status":"failed"`) || !strings.Contains(text(r), ids["bad"]) {
		t.Errorf("resume failed run: %s", text(r))
	}
	for name, id := range map[string]string{"finished run": ids["ok"], "unknown run": "nope"} {
		if r := call(t, cs, "resume_run", map[string]any{"run_id": id}); !r.IsError {
			t.Errorf("%s: expected tool error, got %s", name, text(r))
		}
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

func structured(t *testing.T, r *sdk.CallToolResult, v any) {
	t.Helper()
	b, _ := json.Marshal(r.StructuredContent)
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("structured content %s: %v", b, err)
	}
}

func TestRunWaitsForAnswerOverMCP(t *testing.T) {
	cs := connect(t)
	r := call(t, cs, "run_workflow", map[string]any{"workflow": "gate"})
	var run store.Run
	structured(t, r, &run)
	// the call returns while the run waits (status running, step waiting), the run goes on in the background
	if w, ok := run.Waiting(); r.IsError || run.Status != store.Running || !ok || w.ID != "ask" || w.Question != "Name?" {
		t.Fatalf("run_workflow: %s", text(r))
	}

	var pending struct {
		Pending []struct {
			RunID    string `json:"run_id"`
			Step     string `json:"step"`
			Kind     string `json:"kind"`
			Question string `json:"question"`
		} `json:"pending"`
	}
	structured(t, call(t, cs, "list_pending", map[string]any{}), &pending)
	if len(pending.Pending) != 1 || pending.Pending[0].RunID != run.ID || pending.Pending[0].Kind != "input" {
		t.Fatalf("pending = %+v", pending)
	}

	if r := call(t, cs, "answer_step", map[string]any{"run_id": run.ID, "step": "ask", "text": "Ada"}); r.IsError {
		t.Fatalf("answer_step: %s", text(r))
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		structured(t, call(t, cs, "get_run", map[string]any{"run_id": run.ID}), &run)
		if run.Status != store.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish: %+v", run)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if run.Status != store.Success {
		t.Fatalf("run = %+v", run)
	}
	if r := call(t, cs, "get_result", map[string]any{"run_id": run.ID, "step": "hi"}); !strings.Contains(text(r), "hi Ada") {
		t.Errorf("get_result: %s", text(r))
	}
	structured(t, call(t, cs, "list_pending", map[string]any{}), &pending)
	if len(pending.Pending) != 0 {
		t.Errorf("nothing may be pending: %+v", pending)
	}
}

func TestAnswerAndGetRunErrors(t *testing.T) {
	cs := connect(t)
	if r := call(t, cs, "answer_step", map[string]any{"run_id": "nope", "step": "ask"}); !r.IsError {
		t.Errorf("unknown run: %s", text(r))
	}
	if r := call(t, cs, "get_run", map[string]any{"run_id": "nope"}); !r.IsError {
		t.Errorf("get_run unknown: %s", text(r))
	}
	var run store.Run
	structured(t, call(t, cs, "run_workflow", map[string]any{"workflow": "gate"}), &run)
	if r := call(t, cs, "answer_step", map[string]any{"run_id": run.ID, "step": "hi", "text": "x"}); !r.IsError {
		t.Errorf("step that is not waiting: %s", text(r))
	}
	if r := call(t, cs, "answer_step", map[string]any{"run_id": run.ID, "step": "ask", "reject": true}); !r.IsError {
		t.Errorf("rejecting an input step: %s", text(r))
	}
	if r := call(t, cs, "run_workflow", map[string]any{"workflow": "nope"}); !r.IsError {
		t.Errorf("unknown workflow: %s", text(r))
	}
}
