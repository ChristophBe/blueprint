// Package test holds end-to-end tests that use the real binary and the real TUI.
package test

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"

	"github.com/ChristophBe/dev-flow/internal/app"
	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/ui"
)

const flow = `
name: flow
description: e2e flow
params: {topic: {required: true}}
agent: cat
steps:
  - id: first
    run: echo about {{.params.topic}}
  - id: second
    prompt: "summary of: {{.steps.first.output}}"
`

const failing = `
name: failing
steps:
  - id: boom
    run: echo bad news; exit 7
  - id: after
    run: echo should-not-run
`

// project writes workflows into a temp project dir and returns it.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".dev-flow", "workflows")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, y := range map[string]string{"flow.yaml": flow, "failing.yaml": failing} {
		if err := os.WriteFile(filepath.Join(wd, name), []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "dev-flow")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/dev-flow").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func exec1(t *testing.T, bin, dir string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return code, o.String(), e.String()
}

// TestCLI covers the built binary: run, stored results feeding later steps, errors.
func TestCLI(t *testing.T) {
	bin, dir := build(t), project(t)

	code, out, errOut := exec1(t, bin, dir, "run", "flow", "-p", "topic=go", "--json")
	if code != 0 {
		t.Fatalf("run: %d %s", code, errOut)
	}
	var r store.Run
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	// result of step "first" was used as input of step "second" (cat echoes the prompt)
	if _, got, _ := exec1(t, bin, dir, "result", r.ID, "second"); !strings.Contains(got, "summary of: about go") {
		t.Errorf("second = %q", got)
	}
	// and it is persisted on disk where AI tools can find it
	if _, err := os.Stat(filepath.Join(dir, ".dev-flow", "runs", r.ID, "run.json")); err != nil {
		t.Error(err)
	}

	// failing step: exit 1, later step never runs, output still readable
	code, out, _ = exec1(t, bin, dir, "run", "failing", "--json")
	var f store.Run
	json.Unmarshal([]byte(out), &f)
	if code != 1 || f.Status != store.Failed {
		t.Fatalf("failing: code %d run %+v", code, f)
	}
	if after, _ := f.Step("after"); after.Status != store.Pending {
		t.Errorf("after = %+v", after)
	}
	if _, got, _ := exec1(t, bin, dir, "result", f.ID, "boom"); !strings.Contains(got, "bad news") {
		t.Errorf("boom = %q", got)
	}

	// usage errors
	if code, _, _ := exec1(t, bin, dir, "run", "nope"); code != 2 {
		t.Errorf("unknown workflow code = %d", code)
	}
	if code, _, _ := exec1(t, bin, dir, "run", "flow"); code != 2 {
		t.Errorf("missing param code = %d", code)
	}
	if code, _, _ := exec1(t, bin, dir, "bogus"); code != 2 {
		t.Errorf("unknown command code = %d", code)
	}
}

// TestMCPStdio performs a real MCP handshake with the binary over stdio.
func TestMCPStdio(t *testing.T) {
	bin, dir := build(t), project(t)
	cmd := exec.Command(bin, "mcp")
	cmd.Dir = dir
	in, _ := cmd.StdinPipe()
	outPipe, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); cmd.Wait() }()

	send := func(s string) { io.WriteString(in, s+"\n") }
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_workflows","arguments":{}}}`)

	dec := json.NewDecoder(outPipe)
	deadline := time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
	defer deadline.Stop()
	for i := 0; i < 2; i++ {
		var resp map[string]any
		if err := dec.Decode(&resp); err != nil {
			t.Fatalf("response %d: %v", i, err)
		}
		if resp["id"].(float64) == 2 {
			b, _ := json.Marshal(resp)
			if !strings.Contains(string(b), "e2e flow") {
				t.Errorf("list_workflows response: %s", b)
			}
			return
		}
	}
	t.Error("no list_workflows response")
}

// TestTUIFlow drives the real TUI against a real project: happy path and errors.
// The workflow list is sorted by name: "failing" (first), "flow" (second).
func TestTUIFlow(t *testing.T) {
	key := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	enter, down := tea.KeyMsg{Type: tea.KeyEnter}, tea.KeyMsg{Type: tea.KeyDown}
	tests := []struct {
		name string
		keys []tea.KeyMsg
		want []string
	}{
		{"happy: params then run", []tea.KeyMsg{down, enter, key("go"), enter},
			[]string{"success", "first", "second"}},
		{"error: required param", []tea.KeyMsg{down, enter, enter},
			[]string{"topic is required"}},
		{"error: failing step", []tea.KeyMsg{enter},
			[]string{"failed", `step "boom" failed`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ui.New(app.App{Dir: project(t)})
			if err != nil {
				t.Fatal(err)
			}
			tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(80, 24))
			for _, k := range tt.keys {
				tm.Send(k)
			}
			var seen strings.Builder // WaitFor consumes the stream, so accumulate
			teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
				seen.Write(b)
				for _, w := range tt.want {
					if !strings.Contains(seen.String(), w) {
						return false
					}
				}
				return true
			}, teatest.WithDuration(5*time.Second))
			tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
			tm.WaitFinished(t, teatest.WithFinalTimeout(3*time.Second))
		})
	}
}
