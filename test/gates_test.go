package test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

const gatedFlow = `
name: gated
steps:
  - id: ask
    input: "Which name?"
    default: nobody
  - id: ok
    approve: "Ship {{ .steps.ask.output | trim }}?"
    allow_failure: true
  - id: after
    run: echo "name={{ .steps.ask.output | trim }} ok={{ .steps.ok.status }} note={{ .steps.ok.output | trim }}"
`

// startGated starts the gated workflow and waits until it asks its first question.
func startGated(t *testing.T) (bin, dir string, run *bgRun, runID string) {
	t.Helper()
	bin = build(t)
	dir = projectWith(t, map[string]string{"gated.yaml": gatedFlow})
	run = startBg(t, bin, dir, "run", "gated", "--json")
	g := waitForGate(t, bin, dir, "ask")
	return bin, dir, run, g.RunID
}

func finish(t *testing.T, run *bgRun, bin, dir string) store.Run {
	t.Helper()
	if code := run.wait(t, 20*time.Second); code != 0 {
		t.Fatalf("run ended with %d\nstderr: %s", code, run.stderr.String())
	}
	var r store.Run
	must(t, json.Unmarshal([]byte(run.stdout.String()), &r))
	return r
}

// TestGatesListAnswerAndContinue answers an input and an approve step from outside the run.
func TestGatesListAnswerAndContinue(t *testing.T) {
	bin, dir, run, id := startGated(t)

	ps := pendingGates(t, bin, dir)
	if len(ps) != 1 || ps[0].Kind != "input" || ps[0].Question != "Which name?" || ps[0].Default != "nobody" || ps[0].Workflow != "gated" {
		t.Fatalf("pending = %+v", ps)
	}
	if _, out, _ := exec1(t, bin, dir, "pending"); !strings.Contains(out, id+"\task\tinput\tgated\tWhich name?") {
		t.Errorf("pending text = %q", out)
	}

	if code, _, errOut := exec1(t, bin, dir, "answer", id, "ask", "Ada", "Lovelace"); code != 0 {
		t.Fatalf("answer: %d %s", code, errOut)
	}
	g := waitForGate(t, bin, dir, "ok")
	if g.Kind != "approve" || g.Question != "Ship Ada Lovelace?" {
		t.Fatalf("approve gate = %+v", g)
	}
	if code, _, errOut := exec1(t, bin, dir, "answer", id, "ok", "looks good"); code != 0 {
		t.Fatalf("approve: %d %s", code, errOut)
	}

	r := finish(t, run, bin, dir)
	after, _ := r.Step("after")
	if r.Status != store.Success || strings.TrimSpace(after.Output) != "name=Ada Lovelace ok=success note=looks good" {
		t.Fatalf("run %s, after = %q", r.Status, after.Output)
	}
	if left := pendingGates(t, bin, dir); len(left) != 0 {
		t.Errorf("gates left: %+v", left)
	}
}

// TestGatesEmptyAnswerTakesDefaultAndRejectCarriesFeedback checks the default and --reject.
func TestGatesEmptyAnswerTakesDefaultAndRejectCarriesFeedback(t *testing.T) {
	bin, dir, run, id := startGated(t)
	if code, _, errOut := exec1(t, bin, dir, "answer", id, "ask"); code != 0 {
		t.Fatalf("answer: %d %s", code, errOut)
	}
	waitForGate(t, bin, dir, "ok")
	if code, _, errOut := exec1(t, bin, dir, "answer", id, "ok", "too", "risky", "--reject"); code != 0 {
		t.Fatalf("reject: %d %s", code, errOut)
	}
	r := finish(t, run, bin, dir)
	ok, _ := r.Step("ok")
	after, _ := r.Step("after")
	// a rejection fails the approve step; allow_failure lets the run go on and the feedback is its output
	if ok.Status != store.Failed || r.Status != store.Success {
		t.Fatalf("ok = %+v, run %s", ok, r.Status)
	}
	if strings.TrimSpace(after.Output) != "name=nobody ok=failed note=too risky" {
		t.Errorf("after = %q", after.Output)
	}
}

// TestGatesAnswerErrors answers nothing that exists.
func TestGatesAnswerErrors(t *testing.T) {
	bin, dir, run, id := startGated(t)
	if code, _, _ := exec1(t, bin, dir, "answer", "no-such-run", "ask", "x"); code == 0 {
		t.Error("answering an unknown run succeeded")
	}
	if code, _, _ := exec1(t, bin, dir, "answer", id, "nope", "x"); code == 0 {
		t.Error("answering an unknown step succeeded")
	}
	if code, _, _ := exec1(t, bin, dir, "answer", id); code != 2 {
		t.Errorf("answer without a step = %d, want usage error 2", code)
	}
	// the run is still waiting and can be answered properly afterwards
	if code, _, _ := exec1(t, bin, dir, "answer", id, "ask", "x"); code != 0 {
		t.Fatal("the gate was lost")
	}
	waitForGate(t, bin, dir, "ok")
	exec1(t, bin, dir, "answer", id, "ok", "fine")
	finish(t, run, bin, dir)
}
