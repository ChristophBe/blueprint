package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// project creates a temp project with two workflows and makes it the cwd.
func project(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	wd := filepath.Join(dir, ".blueprint", "workflows")
	must(t, os.MkdirAll(wd, 0o755))
	must(t, os.WriteFile(filepath.Join(wd, "ok.yaml"), []byte(`
name: ok
description: works
params: {who: {required: true}}
agent: cat
steps:
  - id: one
    run: echo hi {{.params.who}}
  - id: two
    prompt: "got {{.steps.one.output}}"
`), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "loopy.yaml"), []byte(`
name: loopy
steps:
  - id: l
    loop:
      max: 2
      steps: [{id: tick, run: echo tick}]
  - {id: skipme, when: 'false', run: echo no}
`), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "gate.yaml"), []byte(`
name: gate
steps:
  - {id: ask, input: "Name?"}
  - {id: ok, approve: "Proceed with {{.steps.ask.output}}?", allow_failure: true}
  - {id: done, run: 'echo {{.steps.ask.output}}/{{.steps.ok.status}}/{{.steps.ok.output}}'}
`), 0o644))
	must(t, os.WriteFile(filepath.Join(wd, "bad.yaml"), []byte("name: bad\nsteps: [{id: x, run: 'echo nope; exit 3'}, {id: y, run: echo never}]"), 0o644))
	t.Chdir(dir)
}

func do(args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestHelpAndUnknown(t *testing.T) {
	if code, out, _ := do("-h"); code != 0 || !strings.Contains(out, "usage") {
		t.Errorf("help: %d %q", code, out)
	}
	if code, _, errOut := do("bogus"); code != 2 || !strings.Contains(errOut, "unknown command") {
		t.Errorf("unknown: %d %q", code, errOut)
	}
}

func TestList(t *testing.T) {
	project(t)
	code, out, _ := do("list")
	if code != 0 || !strings.Contains(out, "ok\tworks") {
		t.Errorf("list: %d %q", code, out)
	}
	code, out, _ = do("list", "--json")
	var ws []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &ws) != nil || len(ws) != 4 {
		t.Errorf("list json: %d %q", code, out)
	}
	if code, _, _ := do("list", "-bogus"); code != 2 {
		t.Errorf("bad flag code = %d", code)
	}
	if code, _, _ := do("list", "-h"); code != 0 {
		t.Errorf("-h code = %d", code)
	}
}

func TestListBrokenWorkflow(t *testing.T) {
	project(t)
	must(t, os.WriteFile(filepath.Join(".blueprint", "workflows", "broken.yaml"), []byte("name: x"), 0o644))
	if code, _, errOut := do("list"); code != 1 || !strings.Contains(errOut, "broken.yaml") {
		t.Errorf("broken: %d %q", code, errOut)
	}
}

func TestRunHappyAndResult(t *testing.T) {
	project(t)
	code, out, errOut := do("run", "ok", "-p", "who=Ada")
	if code != 0 || !strings.Contains(out, "success") {
		t.Fatalf("run: %d %q %q", code, out, errOut)
	}
	// flags before the name work too, and --json is parseable
	code, out, _ = do("run", "-p", "who=Bob", "--json", "ok")
	var r store.Run
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Status != store.Success {
		t.Fatalf("run json: %d %q", code, out)
	}
	// name between flags
	if code, out, _ = do("run", "--json", "ok", "-p", "who=Eve"); code != 0 || !strings.Contains(out, `"success"`) {
		t.Errorf("name between flags: %d %q", code, out)
	}
	if code, out, _ := do("result", r.ID, "one"); code != 0 || strings.TrimSpace(out) != "hi Bob" {
		t.Errorf("result step: %d %q", code, out)
	}
	if code, out, _ := do("result", r.ID); code != 0 || !strings.Contains(out, "got hi Bob") {
		t.Errorf("result last: %d %q", code, out)
	}
	if code, out, _ := do("runs"); code != 0 || strings.Count(out, "\n") != 3 { // ok, ok, ok
		t.Errorf("runs: %d %q", code, out)
	}
	if code, out, _ := do("runs", "--json"); code != 0 || !strings.HasPrefix(out, "[") {
		t.Errorf("runs json: %d %q", code, out)
	}
}

func TestRunErrors(t *testing.T) {
	project(t)
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{"no workflow", []string{"run"}, 2, "usage"},
		{"extra arg", []string{"run", "ok", "extra"}, 2, "usage"},
		{"unknown workflow", []string{"run", "nope"}, 2, "unknown workflow"},
		{"missing param", []string{"run", "ok"}, 2, "required"},
		{"unknown param", []string{"run", "ok", "-p", "who=a", "-p", "zz=1"}, 2, "unknown param"},
		{"bad -p", []string{"run", "ok", "-p", "novalue"}, 2, "key=value"},
		{"failing step", []string{"run", "bad"}, 1, `step "x"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, errOut := do(tt.args...)
			if code != tt.wantCode || !strings.Contains(errOut, tt.wantErr) {
				t.Errorf("code = %d stderr = %q", code, errOut)
			}
		})
	}
}

func TestFailedRunIsStoredAndReadable(t *testing.T) {
	project(t)
	code, out, _ := do("run", "bad")
	if code != 1 || !strings.Contains(out, "failed") || !strings.Contains(out, "pending") {
		t.Fatalf("run bad: %d %q", code, out)
	}
	_, runs, _ := do("runs")
	id := strings.Fields(runs)[0]
	if _, out, _ := do("result", id, "x"); !strings.Contains(out, "nope") {
		t.Errorf("failed step output = %q", out)
	}
}

func TestResultErrors(t *testing.T) {
	project(t)
	if code, _, _ := do("result"); code != 2 {
		t.Errorf("no args code = %d", code)
	}
	if code, _, errOut := do("result", "nope"); code != 1 || !strings.Contains(errOut, "not found") {
		t.Errorf("unknown run: %d %q", code, errOut)
	}
	_, out, _ := do("run", "ok", "-p", "who=a", "--json")
	var r store.Run
	must(t, json.Unmarshal([]byte(out), &r))
	if code, _, errOut := do("result", r.ID, "zzz"); code != 1 || !strings.Contains(errOut, "no step") {
		t.Errorf("unknown step: %d %q", code, errOut)
	}
}

func TestRunPrintsLoopAndSkipped(t *testing.T) {
	project(t)
	code, out, errOut := do("run", "loopy")
	if code != 0 {
		t.Fatalf("run: %d %q", code, errOut)
	}
	for _, want := range []string{"l (2/2 iterations)", "    success  tick", "skipped  skipme"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

// syncBuf is a buffer that can be written by a running command and read by the test.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// waitForPending polls `pending --json` until step waits and returns its run id.
func waitForPending(t *testing.T, step string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, out, _ := do("pending", "--json")
		var ps []struct {
			RunID string `json:"run_id"`
			Step  string `json:"step"`
		}
		if err := json.Unmarshal([]byte(out), &ps); err != nil {
			t.Fatalf("pending json: %v %q", err, out)
		}
		for _, p := range ps {
			if p.Step == step {
				return p.RunID
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("step %s never waited", step)
	return ""
}

func TestAnswerWaitingSteps(t *testing.T) {
	project(t)
	var out, errOut syncBuf
	done := make(chan int, 1)
	go func() { done <- run([]string{"run", "gate"}, &out, &errOut) }()

	id := waitForPending(t, "ask")
	if _, text, _ := do("pending"); !strings.Contains(text, id+"\task\tinput\tgate\tName?") {
		t.Errorf("pending text = %q", text)
	}
	if code, msg, e := do("answer", id, "ask", "Ada", "Lovelace"); code != 0 || !strings.Contains(msg, "answered ask") {
		t.Fatalf("answer: %d %q %q", code, msg, e)
	}
	waitForPending(t, "ok")
	// rejecting with a comment (flags may come after the text)
	if code, _, e := do("answer", id, "ok", "too", "risky", "--reject"); code != 0 {
		t.Fatalf("reject: %d %q", code, e)
	}
	if code := <-done; code != 0 {
		t.Fatalf("run exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), `waiting for input in step "ask"`) || !strings.Contains(errOut.String(), "blueprint answer "+id+" ask") {
		t.Errorf("waiting notice missing: %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "--reject") {
		t.Errorf("approve notice must mention --reject: %q", errOut.String())
	}
	if _, got, _ := do("result", id, "done"); strings.TrimSpace(got) != "Ada Lovelace/failed/too risky" {
		t.Errorf("done = %q", got)
	}
	if _, text, _ := do("pending"); text != "" {
		t.Errorf("nothing pending anymore: %q", text)
	}
}

func TestAnswerErrors(t *testing.T) {
	project(t)
	if code, _, e := do("answer"); code != 2 || !strings.Contains(e, "usage") {
		t.Errorf("no args: %d %q", code, e)
	}
	if code, _, _ := do("answer", "only-run"); code != 2 {
		t.Errorf("one arg: %d", code)
	}
	if code, _, _ := do("answer", "-bogus", "a", "b"); code != 2 {
		t.Errorf("bad flag: %d", code)
	}
	if code, _, e := do("answer", "nope", "ask", "x"); code != 1 || !strings.Contains(e, "not found") {
		t.Errorf("unknown run: %d %q", code, e)
	}
	if code, out, _ := do("pending", "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Errorf("empty pending json: %d %q", code, out)
	}
	if code, _, _ := do("pending", "-bogus"); code != 2 {
		t.Errorf("pending bad flag: %d", code)
	}
}
