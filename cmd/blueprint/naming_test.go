package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestPendingAndRunsPrintSanitizedName(t *testing.T) {
	project(t)
	var out, errOut syncBuf
	done := make(chan int, 1)
	go func() {
		done <- run([]string{"run", "gate", "--name", "  evil\tname\n\x1b[31mred  "}, &out, &errOut)
	}()
	id := waitForPending(t, "ask")
	_, text, _ := do("pending", "--names")
	if want := id + "\task\tinput\tgate\tName?\tevil name red\n"; !strings.Contains(text, want) {
		t.Errorf("pending = %q, want %q", text, want)
	}
	_, text, _ = do("runs", "--names")
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if n := strings.Count(l, "\t"); n != 3 {
			t.Errorf("runs row %q has %d tabs, want 3", l, n)
		}
		if strings.Contains(l, "\x1b") {
			t.Errorf("runs row has an escape: %q", l)
		}
	}
	do("answer", id, "ask", "x")
	waitForPending(t, "ok")
	do("answer", id, "ok", "yes")
	<-done
}

// `runs` keeps its three columns; --names adds a fourth, even for unnamed runs.
func TestRunsNameColumnOnlyWithFlag(t *testing.T) {
	project(t)
	do("run", "ok", "-p", "who=a")
	_, out, _ := do("runs")
	if strings.Count(strings.TrimSuffix(out, "\n"), "\t") != 2 {
		t.Errorf("runs row = %q, want 3 columns", out)
	}
	_, out, _ = do("runs", "--names")
	if strings.Count(strings.TrimSuffix(out, "\n"), "\t") != 3 {
		t.Errorf("unnamed run row = %q, want 4 columns", out)
	}
}

func TestRunNameRenderFailureWarns(t *testing.T) {
	project(t)
	y := "name: warn\nrun_name: '{{required \"no name\" \"\"}}'\nsteps: [{id: s, run: echo hi}]\n"
	if err := os.WriteFile(filepath.Join(".blueprint", "workflows", "warn.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := do("run", "warn", "-q")
	if code != 0 || !strings.Contains(errOut, "warning: run_name") {
		t.Errorf("code %d stderr %q", code, errOut)
	}
}

func TestRunNameFlagAndRunsOutput(t *testing.T) {
	project(t)
	wd := filepath.Join(".blueprint", "workflows")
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
	if _, out, _ = do("runs", "--names"); !strings.Contains(out, "\tmine\n") || !strings.Contains(out, "\tfor Ada\n") {
		t.Errorf("runs lacks names: %q", out)
	}
}
