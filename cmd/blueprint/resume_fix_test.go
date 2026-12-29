package main

import (
	"strings"
	"testing"
)

func TestResumeFix(t *testing.T) {
	project(t)
	addWorkflow(t, "flaky", "name: flaky\nsteps:\n  - {id: first, run: 'echo $$'}\n  - {id: second, run: 'exit 1'}")
	if code, _, _ := do("run", "flaky"); code != 1 {
		t.Fatalf("run flaky: %d", code)
	}
	_, runs, _ := do("runs")
	id := strings.Fields(runs)[0]
	_, first, _ := do("result", id, "first")
	addWorkflow(t, "flaky", "name: flaky\nsteps:\n  - {id: first, run: 'echo $$'}\n  - {id: second, run: 'echo fixed'}")

	if code, _, errOut := do("resume", id, "-q"); code != 2 || !strings.Contains(errOut, "changed since") {
		t.Errorf("resume without --fix: %d %q", code, errOut)
	}
	if code, _, errOut := do("resume", "--fix"); code != 2 || !strings.Contains(errOut, "usage: blueprint resume") {
		t.Errorf("--fix without a run id: %d %q", code, errOut)
	}
	if code, out, errOut := do("resume", id, "--fix", "--json"); code != 0 || !strings.Contains(out, `"success"`) {
		t.Fatalf("resume --fix: %d %q %q", code, out, errOut)
	}
	if _, got, _ := do("result", id, "first"); got != first {
		t.Errorf("first = %q, want the kept %q", got, first)
	}
	if _, got, _ := do("result", id, "second"); strings.TrimSpace(got) != "fixed" {
		t.Errorf("second = %q", got)
	}
}
