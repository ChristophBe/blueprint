package engine

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// A failing set inside a loop body is fatal even with allow_failure: the loop
// stops after the first pass and both errors are reported.
func TestVarsSetFailureInLoopIsFatal(t *testing.T) {
	ex := failing("tick")
	run, err := runWith(t, ex, `
name: w
vars: {x: old}
steps:
  - id: l
    loop:
      max: 3
      steps:
        - id: t
          run: tick
          allow_failure: true
          set: {x: '{{ required "nope" "" }}'}
  - id: after
    run: after
`, nil)
	if err == nil || !strings.Contains(err.Error(), "nope") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "tick" {
		t.Errorf("cmds = %s", got)
	}
	if run.Status != store.Failed || run.Vars["x"] != "old" {
		t.Errorf("run = %+v", run)
	}
}

// A failing set in a defer body fails that body, but the other registered
// defers still run, and the step's own error is reported along with the set error.
func TestVarsSetFailureInDeferDoesNotSkipOtherDefers(t *testing.T) {
	ex := failing("c2")
	run, err := runWith(t, ex, `
name: w
vars: {x: old}
steps:
  - {id: d1, defer: {steps: [{id: c1, run: c1}]}}
  - id: d2
    defer:
      steps:
        - {id: c2, run: c2, allow_failure: true, set: {x: '{{ required "nope" "" }}'}}
        - {id: c3, run: c3}
  - {id: a, run: work}
`, nil)
	if err == nil || !strings.Contains(err.Error(), "nope") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,c2,c1" {
		t.Errorf("cmds = %s", got)
	}
	if run.Status != store.Failed || run.Vars["x"] != "old" {
		t.Errorf("run = %+v", run)
	}
}

func TestVarsInDirAndPrompt(t *testing.T) {
	ex := outByCmd(nil)
	_, err := runWith(t, ex, `
name: w
vars: {d: /tmp/work, who: Ada}
steps:
  - {id: a, run: go, dir: '{{.vars.d}}'}
  - {id: b, prompt: 'hello {{.vars.who}}'}
`, nil)
	if err != nil || len(ex.calls) != 2 {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	if !strings.Contains(ex.calls[0].command, "/tmp/work") || ex.calls[1].stdin != "hello Ada" {
		t.Errorf("calls = %+v", ex.calls)
	}
}

func TestVarsInApproveAndInputText(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	var questions []string
	_, err := gateRun(t, ex, newBox(), `
name: w
vars: {who: Ada}
steps:
  - {id: ask, input: 'name for {{.vars.who}}?'}
  - {id: gate, approve: 'ok {{.vars.who}}?'}
`, func(w store.StepResult, b *answerBox) {
		questions = append(questions, w.Question)
		b.put(w.ID, store.Answer{Approved: true, Text: "x"})
	})
	if err != nil || strings.Join(questions, "|") != "name for Ada?|ok Ada?" {
		t.Fatalf("questions = %v err = %v", questions, err)
	}
}

// On a prompt step the output is the agent's reply.
func TestVarsSetOnPromptStep(t *testing.T) {
	ex := outByCmd(map[string]string{"claude -p": "the reply"})
	run, err := runWith(t, ex, `
name: w
vars: {answer: ""}
steps:
  - {id: p, prompt: 'q', set: {answer: '{{.steps.p.output}}'}}
`, nil)
	if err != nil || run.Vars["answer"] != "the reply" {
		t.Fatalf("vars = %+v err = %v", run.Vars, err)
	}
}

func TestVarsSetEmptyValue(t *testing.T) {
	run, err := runWith(t, outByCmd(nil), `
name: w
vars: {x: old}
steps:
  - {id: a, run: a, set: {x: ""}}
`, nil)
	if v, ok := run.Vars["x"]; err != nil || !ok || v != "" {
		t.Fatalf("vars = %+v err = %v", run.Vars, err)
	}
}
