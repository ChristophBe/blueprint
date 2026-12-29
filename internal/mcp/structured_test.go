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
)

func TestGetResultData(t *testing.T) {
	dir := t.TempDir()
	wd := filepath.Join(dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	y := "name: data\nsteps:\n  - id: j\n    run: |\n      echo '{\"n\": 12345678901234567890}'\n    output_format: json\n  - {id: plain, run: echo hi}\n"
	must(t, os.WriteFile(filepath.Join(wd, "data.yaml"), []byte(y), 0o644))

	ctx := context.Background()
	ct, st := sdk.NewInMemoryTransports()
	if _, err := NewServer(ctx, app.App{Dir: dir, Poll: time.Millisecond}).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	must(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	r := call(t, cs, "run_workflow", map[string]any{"workflow": "data"})
	var run struct{ ID string }
	b, _ := json.Marshal(r.StructuredContent)
	must(t, json.Unmarshal(b, &run))

	r = call(t, cs, "get_result", map[string]any{"run_id": run.ID, "step": "j"})
	if r.IsError || !strings.Contains(text(r), `"data":{"n":12345678901234567890}`) {
		t.Errorf("get_result with data: %s", text(r))
	}
	r = call(t, cs, "get_result", map[string]any{"run_id": run.ID, "step": "plain"})
	if r.IsError || strings.Contains(text(r), `"data"`) {
		t.Errorf("get_result without data: %s", text(r))
	}
}
