package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResumeRunFixOverMCP(t *testing.T) {
	cs, wd := connectIn(t)
	r := call(t, cs, "run_workflow", map[string]any{"workflow": "bad"})
	var run struct{ ID string }
	b, _ := json.Marshal(r.StructuredContent)
	must(t, json.Unmarshal(b, &run))
	must(t, os.WriteFile(filepath.Join(wd, "bad.yaml"), []byte("name: bad\nsteps: [{id: s, run: 'echo fixed'}]"), 0o644))

	if r := call(t, cs, "resume_run", map[string]any{"run_id": run.ID}); !r.IsError {
		t.Errorf("resume without fix of a changed workflow: %s", text(r))
	}
	if r := call(t, cs, "resume_run", map[string]any{"run_id": run.ID, "fix": true}); r.IsError || !strings.Contains(text(r), `"status":"success"`) {
		t.Errorf("resume with fix: %s", text(r))
	}
}
