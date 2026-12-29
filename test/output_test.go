package test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const outputFlows = `
name: noisy
description: prints a lot
steps:
  - id: one
    run: 'echo first; printf "evil\033[31mred\033[0m\rcr\n"; echo second'
  - id: two
    run: echo last-line
`

// TestListAndRunsOutput checks the machine readable and the plain listings.
func TestListAndRunsOutput(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"noisy.yaml": outputFlows, "failing.yaml": failing})

	_, out, _ := exec1(t, bin, dir, "list")
	if !strings.Contains(out, "noisy\tprints a lot\n") || !strings.Contains(out, "failing\t") {
		t.Errorf("list = %q", out)
	}
	_, out, _ = exec1(t, bin, dir, "list", "--json")
	var ws []struct{ Name, Description string }
	must(t, json.Unmarshal([]byte(out), &ws))
	if len(ws) != 2 {
		t.Errorf("list --json = %s", out)
	}

	_, ok := runJSON(t, bin, dir, "noisy")
	_, bad := runJSON(t, bin, dir, "failing")
	_, out, _ = exec1(t, bin, dir, "runs")
	for _, want := range []string{ok.ID + "\tnoisy\tsuccess", bad.ID + "\tfailing\tfailed"} {
		if !strings.Contains(out, want) {
			t.Errorf("runs lacks %q:\n%s", want, out)
		}
	}
	_, out, _ = exec1(t, bin, dir, "runs", "--json")
	var runs []store.Run
	must(t, json.Unmarshal([]byte(out), &runs))
	if len(runs) != 2 {
		t.Fatalf("runs --json = %s", out)
	}
}

// TestResultOfRunAndStep: the last step by default, or the named one, raw as stored.
func TestResultOfRunAndStep(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"noisy.yaml": outputFlows})
	_, r := runJSON(t, bin, dir, "noisy")
	if _, out, _ := exec1(t, bin, dir, "result", r.ID); out != "last-line\n" {
		t.Errorf("result = %q", out)
	}
	_, out, _ := exec1(t, bin, dir, "result", r.ID, "one")
	// the stored output is unchanged: control characters are only removed when it is shown
	if !strings.Contains(out, "\x1b[31mred") || !strings.Contains(out, "\r") {
		t.Errorf("stored output was changed: %q", out)
	}
	for _, args := range [][]string{{"result", "no-such-run"}, {"result", r.ID, "nope"}} {
		if code, _, _ := exec1(t, bin, dir, args...); code != 1 {
			t.Errorf("%v: code %d, want 1", args, code)
		}
	}
	if code, _, _ := exec1(t, bin, dir, "result"); code != 2 {
		t.Errorf("result without a run id: code %d, want 2", code)
	}
}

// TestProgressGoesToStderrOnly covers --quiet, --json and the stripping of control characters.
func TestProgressGoesToStderrOnly(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"noisy.yaml": outputFlows})

	code, out, errOut := exec1(t, bin, dir, "run", "noisy")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	for _, want := range []string{"▶ one", "one │ first", "one │ second", "✓ one", "▶ two", "✓ two"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.ContainsAny(errOut, "\x1b\r") {
		t.Errorf("control characters reached the terminal: %q", errOut)
	}
	if !strings.Contains(errOut, "evil[31mred[0mcr") {
		t.Errorf("only the control characters go, the text around them stays: %q", errOut)
	}
	if strings.Contains(out, "▶") || strings.Contains(out, "│") || !strings.Contains(out, "success  one") {
		t.Errorf("stdout must hold the summary only:\n%s", out)
	}

	for _, flag := range []string{"--quiet", "-q", "--json"} {
		code, out, errOut := exec1(t, bin, dir, "run", "noisy", flag)
		if code != 0 || strings.Contains(errOut, "▶") || strings.Contains(errOut, "│") {
			t.Errorf("%s: code %d, stderr %q", flag, code, errOut)
		}
		if flag == "--json" && !json.Valid([]byte(out)) {
			t.Errorf("--json stdout is not JSON: %q", out)
		}
	}
}

// TestExitCodes: 0 success, 1 failed run, 2 usage errors, and the same for resume of a run that cannot continue.
func TestExitCodes(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"noisy.yaml": outputFlows, "failing.yaml": failing})
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"run", "noisy", "-q"}, 0},
		{[]string{"run", "failing", "-q"}, 1},
		{[]string{"run", "missing"}, 2},
		{[]string{"run"}, 2},
		{[]string{"list", "--bogus"}, 2},
		{[]string{"help"}, 0},
	} {
		if code, _, _ := exec1(t, bin, dir, tc.args...); code != tc.want {
			t.Errorf("%v: code %d, want %d", tc.args, code, tc.want)
		}
	}
}
