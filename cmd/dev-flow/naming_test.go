package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func TestRunNameFlagAndRunsOutput(t *testing.T) {
	project(t)
	wd := filepath.Join(".dev-flow", "workflows")
	named := "name: named\nrun_name: 'for {{.params.who}}'\nparams: {who: {default: x}}\nsteps: [{id: s, description: 'say {{.params.who}}', run: echo hi}]\n"
	if err := os.WriteFile(filepath.Join(wd, "named.yaml"), []byte(named), 0o644); err != nil {
		t.Fatal(err)
	}
	// the workflow names its own runs
	code, out, errOut := do("run", "named", "-p", "who=Ada", "--json")
	var r store.Run
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Name != "for Ada" {
		t.Fatalf("run_name: %d %q %q", code, out, errOut)
	}
	if r.Steps[0].Description != "say Ada" {
		t.Errorf("description = %q", r.Steps[0].Description)
	}
	// --name overrides it
	code, out, _ = do("run", "named", "--name", "mine", "--json")
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Name != "mine" {
		t.Fatalf("--name: %d %q", code, out)
	}
	if _, out, _ = do("runs"); !strings.Contains(out, "\tmine\n") || !strings.Contains(out, "\tfor Ada\n") {
		t.Errorf("runs lacks names: %q", out)
	}
}
