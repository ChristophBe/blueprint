package ui_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/store"
)

// A run started like the TUI does (app.Run, no name override) whose run_name
// cannot be rendered still succeeds and carries the warning the TUI shows
// under the run's header.
func TestAppRunCarriesRunNameWarningForTUI(t *testing.T) {
	a := app.App{Dir: t.TempDir()}
	wd := filepath.Join(a.Dir, ".blueprint", "workflows")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	y := "name: w\nrun_name: '{{required \"no name\" \"\"}}'\nsteps: [{id: s, run: echo hi}]\n"
	if err := os.WriteFile(filepath.Join(wd, "w.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	var last store.Run
	r, err := a.Run(context.Background(), "w", nil, func(r store.Run) { last = r })
	if err != nil || r.Status != store.Success || r.Name != "" {
		t.Fatalf("run = %+v err = %v", r, err)
	}
	if len(last.Warnings) != 1 || !strings.Contains(last.Warnings[0], "run_name") {
		t.Errorf("warnings = %q", last.Warnings)
	}
}
