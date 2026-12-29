// Package test holds end-to-end tests that use the real binary and the real TUI.
package test

import (
	"context"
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

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/ui"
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

const loops = `
name: loops
params: {passes_at: {default: "2"}, max: {default: "4"}}
steps:
  - id: retry
    loop:
      max: 4
      until: '{{ eq .steps.check.status "success" }}'
      steps:
        - id: attempt
          run: echo "attempt {{.loop.index}}" >> "$BLUEPRINT_RUN_DIR/log.txt"
        - id: check
          run: test "$(wc -l < "$BLUEPRINT_RUN_DIR/log.txt")" -ge {{.params.passes_at}}
          allow_failure: true
  - id: skipped_when_ok
    when: '{{ ne .steps.check.status "success" }}'
    run: echo unreachable
  - id: report
    run: cat "$BLUEPRINT_RUN_DIR/log.txt"
`

const neverPasses = `
name: never
steps:
  - id: retry
    allow_failure: {{ALLOW}}
    loop:
      max: 2
      until: '{{ eq .steps.check.status "success" }}'
      steps:
        - id: check
          run: echo nope; exit 1
          allow_failure: true
  - id: after
    run: echo after
`

const counted = `
name: counted
steps:
  - id: retry
    loop:
      max: 9
      until: '{{ ge .loop.index 3 }}'
      steps:
        - id: tick
          run: echo tick
`

var badLoops = map[string]string{
	"nested.yaml":  "name: nested\nsteps:\n  - id: a\n    loop:\n      max: 1\n      steps:\n        - id: b\n          loop: {max: 1, steps: [{id: c, run: x}]}\n",
	"outside.yaml": "name: outside\nsteps: [{id: a, run: 'echo {{.loop.index}}'}]\n",
}

// project writes the given workflows (file name -> YAML) into a temp project dir.
func projectWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".blueprint", "workflows")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, y := range files {
		if err := os.WriteFile(filepath.Join(wd, name), []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func project(t *testing.T) string {
	return projectWith(t, map[string]string{"flow.yaml": flow, "failing.yaml": failing})
}

func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "blueprint")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/blueprint").CombinedOutput(); err != nil {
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
	if _, err := os.Stat(filepath.Join(dir, ".blueprint", "runs", r.ID, "run.json")); err != nil {
		t.Error(err)
	}

	// failing step: exit 1, later step never runs, output still readable
	code, out, _ = exec1(t, bin, dir, "run", "failing", "--json")
	var f store.Run
	must(t, json.Unmarshal([]byte(out), &f))
	if code != 1 || f.Status != store.Failed {
		t.Fatalf("failing: code %d run %+v", code, f)
	}
	if after, _ := f.Step("after"); after.Status != store.Pending {
		t.Errorf("after = %+v", after)
	}
	if _, got, _ := exec1(t, bin, dir, "result", f.ID, "boom"); !strings.Contains(got, "bad news") {
		t.Errorf("boom = %q", got)
	}

	// without --json progress goes to stderr; stdout stays the summary
	_, out, errOut = exec1(t, bin, dir, "run", "failing")
	for _, want := range []string{"▶ boom", "boom │ ", "bad news", "✗ boom"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(out, "▶") {
		t.Errorf("progress leaked to stdout:\n%s", out)
	}
	if _, _, jsonErr := exec1(t, bin, dir, "run", "failing", "--json"); strings.Contains(jsonErr, "▶") {
		t.Errorf("--json streamed progress:\n%s", jsonErr)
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

func runJSON(t *testing.T, bin, dir string, args ...string) (int, store.Run) {
	t.Helper()
	code, out, errOut := exec1(t, bin, dir, append([]string{"run", "--json"}, args...)...)
	var r store.Run
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("no run JSON (code %d): %v\nstdout: %s\nstderr: %s", code, err, out, errOut)
	}
	return code, r
}

// TestLoopsAndConditions covers loops, stop conditions, allow_failure and when with the real binary.
func TestLoopsAndConditions(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{
		"loops.yaml":    loops,
		"never.yaml":    strings.Replace(neverPasses, "{{ALLOW}}", "false", 1),
		"tolerant.yaml": strings.Replace(strings.Replace(neverPasses, "{{ALLOW}}", "true", 1), "name: never", "name: tolerant", 1),
		"counted.yaml":  counted,
	})

	t.Run("stops when the check passes", func(t *testing.T) {
		code, r := runJSON(t, bin, dir, "loops", "-p", "passes_at=2")
		retry, _ := r.Step("retry")
		if code != 0 || r.Status != store.Success || len(retry.Iterations) != 2 {
			t.Fatalf("code %d, run %+v", code, r)
		}
		if skip, _ := r.Step("skipped_when_ok"); skip.Status != store.Skipped {
			t.Errorf("when=false step: %+v", skip)
		}
		// results of inner steps are stored and readable after the loop
		if _, got, _ := exec1(t, bin, dir, "result", r.ID, "report"); strings.Count(got, "attempt") != 2 {
			t.Errorf("report = %q", got)
		}
		if check, _ := r.Step("check"); check.Status != store.Success {
			t.Errorf("check = %+v", check)
		}
	})

	t.Run("max reached fails the run", func(t *testing.T) {
		code, r := runJSON(t, bin, dir, "never")
		retry, _ := r.Step("retry")
		if code != 1 || r.Status != store.Failed || len(retry.Iterations) != 2 || !strings.Contains(r.Error, "max iterations") {
			t.Fatalf("code %d, run %+v", code, r)
		}
		if after, _ := r.Step("after"); after.Status != store.Pending {
			t.Errorf("after must not run: %+v", after)
		}
	})

	t.Run("allow_failure on the loop continues", func(t *testing.T) {
		code, r := runJSON(t, bin, dir, "tolerant")
		after, _ := r.Step("after")
		if code != 0 || r.Status != store.Success || after.Status != store.Success {
			t.Fatalf("code %d, run %+v", code, r)
		}
		if retry, _ := r.Step("retry"); retry.Status != store.Failed {
			t.Errorf("retry = %+v", retry)
		}
	})

	t.Run("counter stop condition", func(t *testing.T) {
		code, r := runJSON(t, bin, dir, "counted")
		if retry, _ := r.Step("retry"); code != 0 || len(retry.Iterations) != 3 {
			t.Fatalf("code %d, retry %+v", code, retry)
		}
	})

	t.Run("text output shows the loop", func(t *testing.T) {
		_, out, _ := exec1(t, bin, dir, "run", "counted")
		if !strings.Contains(out, "retry (3/9 iterations)") || !strings.Contains(out, "    success  tick") {
			t.Errorf("output:\n%s", out)
		}
	})
}

// TestWorkflowVars sets a variable in one step and reads it in the next, with a real shell.
func TestWorkflowVars(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"vars.yaml": `
name: vars
vars: {greeting: none}
steps:
  - id: pick
    run: printf hello
    set: {greeting: "{{.steps.pick.output}}"}
  - id: use
    run: echo "got {{.vars.greeting}}"
`})
	code, r := runJSON(t, bin, dir, "vars")
	use, _ := r.Step("use")
	if code != 0 || r.Vars["greeting"] != "hello" || strings.TrimSpace(use.Output) != "got hello" {
		t.Fatalf("code %d, run %+v", code, r)
	}
}

// TestInvalidLoopTemplates: errors are found when the workflows load, naming the file.
func TestInvalidLoopTemplates(t *testing.T) {
	bin := build(t)
	for file, y := range badLoops {
		dir := projectWith(t, map[string]string{file: y})
		code, _, errOut := exec1(t, bin, dir, "list")
		if code != 1 || !strings.Contains(errOut, file) {
			t.Errorf("%s: code %d stderr %q", file, code, errOut)
		}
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
	defer func() {
		if err := in.Close(); err != nil {
			t.Logf("close stdin: %v", err)
		}
		_ = cmd.Wait() // the server is killed or exits on EOF; its exit status is not under test
	}()

	send := func(s string) {
		if _, err := io.WriteString(in, s+"\n"); err != nil {
			t.Errorf("send to server: %v", err)
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_workflows","arguments":{}}}`)

	dec := json.NewDecoder(outPipe)
	deadline := time.AfterFunc(10*time.Second, func() {
		if err := cmd.Process.Kill(); err != nil {
			t.Logf("kill server: %v", err)
		}
	})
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

const tuiSize = 100

// session is a teatest model plus everything printed so far (WaitFor consumes the stream).
type session struct {
	t    *testing.T
	dir  string
	tm   *teatest.TestModel
	seen strings.Builder
}

func newSession(t *testing.T, dir string) *session {
	t.Helper()
	m, err := ui.New(app.App{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return &session{t: t, dir: dir, tm: teatest.NewTestModel(t, m, teatest.WithInitialTermSize(tuiSize, 30))}
}

func (s *session) keys(ks ...tea.KeyMsg) {
	for _, k := range ks {
		s.tm.Send(k)
	}
}

func (s *session) typ(text string) {
	s.tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

// start opens the palette with "n", picks the workflow and, if it has inputs,
// fills the form (one value per field, empty = default) and runs it with ctrl+s.
func (s *session) start(name string, inputs ...string) {
	s.typ("n")
	s.typ(name)
	s.keys(enterKey)
	for i, in := range inputs {
		if in != "" {
			s.typ(in)
		}
		if i < len(inputs)-1 {
			s.keys(tabKey)
		}
	}
	if len(inputs) > 0 {
		s.keys(tea.KeyMsg{Type: tea.KeyCtrlS})
	}
}

func (s *session) waitFor(want ...string) {
	s.t.Helper()
	teatest.WaitFor(s.t, s.tm.Output(), func(b []byte) bool {
		s.seen.Write(b)
		for _, w := range want {
			if !strings.Contains(s.seen.String(), w) {
				return false
			}
		}
		return true
	}, teatest.WithDuration(5*time.Second))
}

// quit leaves with ctrl+c and returns the final screen.
func (s *session) quit() string {
	s.t.Helper()
	s.keys(tea.KeyMsg{Type: tea.KeyCtrlC})
	s.tm.WaitFinished(s.t, teatest.WithFinalTimeout(3*time.Second))
	s.settle()
	return s.tm.FinalModel(s.t).View()
}

// settle waits until no stored run is pending, running or waiting. Quitting
// cancels the live runs and exits without waiting for the engine to store the
// cancelled state, which would otherwise race with the removal of the temp dir.
func (s *session) settle() {
	s.t.Helper()
	st := store.Store{Root: filepath.Join(s.dir, ".blueprint", "runs")}
	deadline := time.Now().Add(5 * time.Second)
	for {
		runs, err := st.List()
		busy := err != nil
		for _, r := range runs {
			busy = busy || r.Status == store.Pending || r.Status == store.Running || r.Status == store.Waiting
		}
		if !busy || time.Now().After(deadline) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

var (
	tabKey      = tea.KeyMsg{Type: tea.KeyTab}
	shiftTabKey = tea.KeyMsg{Type: tea.KeyShiftTab}
	downKey     = tea.KeyMsg{Type: tea.KeyDown}
	enterKey    = tea.KeyMsg{Type: tea.KeyEnter}
)

// TestTUISession: start several workflows in one session and switch between the runs.
func TestTUISession(t *testing.T) {
	s := newSession(t, project(t))

	s.start("flow", "go") // input "topic"
	s.waitFor("success", "about go")
	s.start("failing") // second run, started while the first one is still shown
	s.waitFor("failed", `step "boom" failed`, "bad news")

	s.keys(shiftTabKey) // focus the runs pane (starting a run focuses its steps)
	s.keys(downKey)     // to the first run
	s.keys(downKey)     // and around again
	final := s.quit()
	// two runs in the sidebar; after two moves on two runs "failing" is selected again
	for _, want := range []string{"flow", "failing", "bad news"} {
		if !strings.Contains(final, want) {
			t.Errorf("final screen missing %q:\n%s", want, final)
		}
	}
	if strings.Contains(final, "about go") {
		t.Errorf("selected run must be 'failing', screen:\n%s", final)
	}
}

// TestTUISwitchShowsEachRun: selecting the other run shows its own steps and output.
func TestTUISwitchShowsEachRun(t *testing.T) {
	s := newSession(t, project(t))
	s.start("flow", "go")
	s.waitFor("success")
	s.start("failing")
	s.waitFor("failed")
	s.keys(shiftTabKey, downKey)
	final := s.quit()
	if !strings.Contains(final, "about go") || strings.Contains(final, "bad news") {
		t.Errorf("down in the runs pane must show the flow run:\n%s", final)
	}
}

// TestTUIInputErrors: required inputs are enforced and esc goes back.
func TestTUIInputErrors(t *testing.T) {
	s := newSession(t, project(t))
	s.typ("n")
	s.typ("flow")
	s.keys(enterKey, tea.KeyMsg{Type: tea.KeyCtrlS}) // required "topic" left empty
	s.waitFor(`missing required param "topic"`)
	s.keys(tea.KeyMsg{Type: tea.KeyEsc}, tea.KeyMsg{Type: tea.KeyEsc}) // palette, then closed
	s.typ("n")
	s.typ("nope")
	s.keys(enterKey)
	s.waitFor("no workflow matches")
	final := s.quit()
	if strings.Contains(final, "success") {
		t.Errorf("nothing should have run:\n%s", final)
	}
}

// TestTUIHistory: runs of earlier sessions show up in the sidebar and can be inspected.
func TestTUIHistory(t *testing.T) {
	dir := project(t)
	a := app.App{Dir: dir}
	if _, err := a.Run(context.Background(), "flow", map[string]string{"topic": "history"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), "failing", nil, nil); err == nil {
		t.Fatal("failing workflow should fail")
	}
	s := newSession(t, dir)
	s.waitFor("runs", "flow", "failing", "bad news")
	s.keys(downKey)
	final := s.quit()
	if !strings.Contains(final, "about history") {
		t.Errorf("past run output not shown:\n%s", final)
	}
}

const gated = `
name: gated
steps:
  - id: who
    input: "Who are you?"
    default: nobody
  - id: ok
    approve: "Let {{.steps.who.output}} in?"
  - id: done
    run: echo welcome {{.steps.who.output}}
`

// TestTUIGates: the dock opens for a question; input takes multi-line text,
// approve needs a decision (reject asks for feedback).
func TestTUIGates(t *testing.T) {
	s := newSession(t, projectWith(t, map[string]string{"gated.yaml": gated}))
	s.start("gated")
	s.waitFor("Who are you?", "answer:")
	s.typ("Ada")
	s.keys(tea.KeyMsg{Type: tea.KeyEnter})
	s.waitFor("Let Ada in?", "[a]pprove")
	s.typ("a")
	s.waitFor("welcome Ada", "success")
	s.quit()

	s = newSession(t, projectWith(t, map[string]string{"gated.yaml": gated}))
	s.start("gated")
	s.waitFor("Who are you?")
	s.keys(tea.KeyMsg{Type: tea.KeyCtrlS}) // empty answer = the default
	s.waitFor("Let nobody in?")
	s.typ("r")
	s.waitFor("feedback")
	s.typ("not today")
	s.keys(tea.KeyMsg{Type: tea.KeyEnter})
	s.waitFor("failed")
	s.quit()
}

// TestTUIGateDismissAndReopen: esc leaves the run waiting, a opens the dock again.
func TestTUIGateDismissAndReopen(t *testing.T) {
	s := newSession(t, projectWith(t, map[string]string{"gated.yaml": gated}))
	s.start("gated")
	s.waitFor("Who are you?")
	s.keys(tea.KeyMsg{Type: tea.KeyEsc})
	s.waitFor("press a", "1 run needs answer")
	s.typ("a")
	s.waitFor("answer:")
	s.keys(tea.KeyMsg{Type: tea.KeyCtrlC}) // asks to quit: the run is live
	s.waitFor("Quit blueprint?")
	s.quit() // confirms the quit and waits for the cancelled run to be stored
}

// TestTUILoop: loop iterations and skipped steps are visible in the TUI.
func TestTUILoop(t *testing.T) {
	s := newSession(t, projectWith(t, map[string]string{"loops.yaml": loops}))
	s.start("loops", "", "") // both inputs use their defaults
	s.waitFor("↻ 2/4", "skipped_when_ok", "success")
	s.quit()
}
