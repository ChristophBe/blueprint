package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// set works on input and approve steps: .steps.<id>.output is the answer.
func TestVarsSetOnInputAndApprove(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := gateRun(t, ex, newBox(), `
name: w
vars: {who: "", note: ""}
steps:
  - {id: ask, input: 'name?', set: {who: '{{.steps.ask.output}}'}}
  - {id: gate, approve: 'ok?', set: {note: '{{.steps.gate.output}}/{{.steps.gate.status}}'}}
  - {id: use, run: 'hi {{.vars.who}} {{.vars.note}}'}
`, func(w store.StepResult, b *answerBox) {
		b.put(w.ID, store.Answer{Approved: true, Text: map[string]string{"ask": "Ada", "gate": "lgtm"}[w.ID]})
	})
	if err != nil || run.Vars["who"] != "Ada" || run.Vars["note"] != "lgtm/success" || count(ex.calls, "hi Ada lgtm/success") != 1 {
		t.Fatalf("vars = %+v err = %v calls = %v", run.Vars, err, ex.calls)
	}
}

// Every snapshot saved while a step waits carries the vars, so observers (the UI, run.json readers) see current values while it waits.
func TestVarsPersistedWhileWaiting(t *testing.T) {
	st := &memStore{}
	box := newBox()
	var mu sync.Mutex
	var seen map[string]string
	e := Engine{Exec: &scriptExec{fn: func(call, int) (string, error) { return "v1", nil }}, Store: st, Answers: box, Poll: time.Millisecond}
	e.OnUpdate = func(r store.Run) {
		if w, ok := r.Waiting(); ok {
			mu.Lock()
			seen = r.Vars
			mu.Unlock()
			go box.put(w.ID, store.Answer{Approved: true})
		}
	}
	_, err := e.Run(context.Background(), wf(t, `
name: w
vars: {x: old}
steps:
  - {id: a, run: pick, set: {x: '{{.steps.a.output}}'}}
  - {id: gate, approve: 'ok?'}
`), nil)
	mu.Lock()
	defer mu.Unlock()
	if err != nil || seen["x"] != "v1" {
		t.Fatalf("waiting snapshot vars = %+v err = %v", seen, err)
	}
}
