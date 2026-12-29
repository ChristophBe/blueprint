package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func namedProject(t *testing.T, runName string) App {
	t.Helper()
	a := App{Dir: t.TempDir()}
	wd := filepath.Join(a.Dir, ".blueprint", "workflows")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	y := "name: named\nrun_name: '" + runName + "'\nsteps: [{id: s, description: 'run {{.run.id}}', run: echo hi}]\n"
	if err := os.WriteFile(filepath.Join(wd, "named.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	return a
}

// `.run.id` in run_name and descriptions works through the real store, and the
// stored run carries the name from the first save on.
func TestRunNameWithRunIDThroughRealStore(t *testing.T) {
	a := namedProject(t, "job {{.run.id}}")
	var first store.Run
	r, err := a.Run(context.Background(), "named", nil, func(r store.Run) {
		if first.ID == "" {
			first = r
		}
	})
	if err != nil || r.Name != "job "+r.ID {
		t.Fatalf("run = %+v err = %v", r, err)
	}
	if first.Name != r.Name {
		t.Errorf("first update has name %q, want %q", first.Name, r.Name)
	}
	got, err := a.Get(r.ID)
	if err != nil || got.Name != r.Name || got.Steps[0].Description != "run "+r.ID {
		t.Errorf("stored run = %+v err = %v", got, err)
	}
}

// What the TUI sees from App.Run: a run_name that fails to render does not fail
// the run, is left empty and is reported in the run's warnings, also once stored.
func TestRunNameRenderFailureViaAppRun(t *testing.T) {
	a := namedProject(t, `{{required "no name" ""}}`)
	var seen store.Run
	r, err := a.Run(context.Background(), "named", nil, func(r store.Run) { seen = r })
	if err != nil || r.Status != store.Success || r.Name != "" {
		t.Fatalf("run = %+v err = %v", r, err)
	}
	if len(seen.Warnings) != 1 || !strings.Contains(seen.Warnings[0], "run_name") {
		t.Errorf("update warnings = %q", seen.Warnings)
	}
	if got, _ := a.Get(r.ID); len(got.Warnings) != 1 {
		t.Errorf("stored warnings = %q", got.Warnings)
	}
}

// Runs written by older versions or by hand are sanitized when loaded.
func TestGetSanitizesStoredTexts(t *testing.T) {
	a := namedProject(t, "x")
	r, _ := a.Run(context.Background(), "named", nil, nil)
	r.Name = "a\x1b[31m\nb"
	r.Steps[0].Description = "d\tt"
	r.Warnings = []string{"w\x07"}
	if err := a.store().Save(r); err != nil {
		t.Fatal(err)
	}
	got, err := a.Get(r.ID)
	if err != nil || got.Name != "a b" || got.Steps[0].Description != "d t" || got.Warnings[0] != "w" {
		t.Errorf("got %+v err %v", got, err)
	}
}
