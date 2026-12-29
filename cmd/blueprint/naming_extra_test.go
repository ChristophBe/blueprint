package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const namedWorkflow = "name: named\nrun_name: 'for {{.params.who}}'\nparams: {who: {default: x}}\nsteps: [{id: s, description: 'say {{.params.who}}', run: echo hi}]\n"

func writeWorkflow(t *testing.T, name, y string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(".blueprint", "workflows", name+".yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A blank override is ignored with a warning and the run keeps its run_name.
func TestBlankNameFlagWarns(t *testing.T) {
	project(t)
	writeWorkflow(t, "named", namedWorkflow)
	for _, n := range []string{"   ", "\x1b"} {
		code, out, errOut := do("run", "named", "-p", "who=Ada", "--name", n, "--json")
		var r store.Run
		if code != 0 || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("--name %q: code %d out %q stderr %q", n, code, out, errOut)
		}
		if !strings.Contains(errOut, "warning: name override is empty") {
			t.Errorf("--name %q: stderr %q", n, errOut)
		}
		if r.Name != "for Ada" {
			t.Errorf("--name %q: fallback name = %q, want %q", n, r.Name, "for Ada")
		}
	}
}

// --json and --quiet only silence the progress; warnings still go to stderr and
// are part of the JSON run, so a caller can tell that the run is unnamed.
func TestWarningsSurviveJSONAndQuiet(t *testing.T) {
	project(t)
	writeWorkflow(t, "warn", "name: warn\nrun_name: '{{required \"no name\" \"\"}}'\nsteps: [{id: s, run: echo hi}]\n")
	code, out, errOut := do("run", "warn", "--json")
	var r store.Run
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil {
		t.Fatalf("code %d out %q stderr %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "warning: run_name") || len(r.Warnings) != 1 || r.Name != "" {
		t.Errorf("stderr %q, run %+v", errOut, r)
	}
	if strings.Contains(errOut, "▶") {
		t.Errorf("--json must not print progress: %q", errOut)
	}
	if _, _, errOut = do("run", "warn", "-q"); !strings.Contains(errOut, "warning: run_name") {
		t.Errorf("-q stderr %q", errOut)
	}
}

// The progress shows the step description; the text result shows the name.
func TestProgressShowsDescriptionAndNameInText(t *testing.T) {
	project(t)
	writeWorkflow(t, "named", namedWorkflow)
	code, out, errOut := do("run", "named", "-p", "who=Ada")
	if code != 0 || !strings.Contains(errOut, "▶ s — say Ada") || !strings.Contains(out, "name: for Ada") {
		t.Errorf("code %d stdout %q stderr %q", code, out, errOut)
	}
}

// With --names the name is a separate trailing column: the other columns keep
// their position, so a name containing ": " or tabs cannot confuse a parser.
func TestPendingNamesColumnIsTrailing(t *testing.T) {
	project(t)
	var out, errOut syncBuf
	done := make(chan int, 1)
	go func() { done <- run([]string{"run", "gate", "--name", "a: b: c\td"}, &out, &errOut) }()
	id := waitForPending(t, "ask")
	_, text, _ := do("pending")
	if want := id + "\task\tinput\tgate\tName?\n"; text != want {
		t.Errorf("pending = %q, want %q", text, want)
	}
	_, text, _ = do("pending", "--names")
	cols := strings.Split(strings.TrimSuffix(text, "\n"), "\t")
	if len(cols) != 6 || cols[3] != "gate" || cols[4] != "Name?" || cols[5] != "a: b: c d" {
		t.Errorf("pending --names = %q", cols)
	}
	do("answer", id, "ask", "x")
	waitForPending(t, "ok")
	do("answer", id, "ok", "yes")
	<-done
}
