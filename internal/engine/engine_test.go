package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

type call struct{ command, stdin string }

type fakeExec struct {
	calls []call
	fail  map[string]error // command substring -> error
	out   map[string]string
}

func (f *fakeExec) Exec(_ context.Context, command, stdin string, _ []string) (string, error) {
	f.calls = append(f.calls, call{command, stdin})
	for sub, err := range f.fail {
		if strings.Contains(command, sub) {
			return "partial", err
		}
	}
	for sub, o := range f.out {
		if strings.Contains(command, sub) {
			return o, nil
		}
	}
	return "", nil
}

type memStore struct {
	saves  []store.Run
	failOn int // fail the Nth save (1-based), 0 = never
}

func (m *memStore) Save(r store.Run) error {
	m.saves = append(m.saves, r)
	if m.failOn == len(m.saves) {
		return errors.New("disk full")
	}
	return nil
}
func (m *memStore) Dir(id string) string { return "/runs/" + id }

func wf(t *testing.T, y string) workflow.Workflow {
	t.Helper()
	w, err := workflow.Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

const flow = `
name: w
params: {issue: {required: true}}
agent: myagent
steps:
  - id: a
    run: echo {{.params.issue}}
  - id: b
    prompt: "got {{.steps.a.output}}"
  - id: c
    run: finish
`

func TestRunHappy(t *testing.T) {
	ex := &fakeExec{out: map[string]string{"echo": "42"}}
	ms := &memStore{}
	var updates int
	e := Engine{Exec: ex, Store: ms, OnUpdate: func(store.Run) { updates++ }}

	run, err := e.Run(context.Background(), wf(t, flow), map[string]string{"issue": "42"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if ex.calls[0].command != "echo 42" {
		t.Errorf("param not rendered: %+v", ex.calls[0])
	}
	// result of step a flows into the prompt of step b, sent to the agent on stdin
	if ex.calls[1].command != "myagent" || ex.calls[1].stdin != "got 42" {
		t.Errorf("step output not passed on: %+v", ex.calls[1])
	}
	if updates != len(ms.saves) || updates < 7 {
		t.Errorf("updates = %d saves = %d", updates, len(ms.saves))
	}
	if st, _ := run.Step("a"); st.Output != "42" || st.Status != store.Success {
		t.Errorf("step a = %+v", st)
	}
}

func TestRunStepFailureStops(t *testing.T) {
	ex := &fakeExec{fail: map[string]error{"echo": errors.New("exit status 1")}}
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, flow), map[string]string{"issue": "1"})
	if err == nil || run.Status != store.Failed || !strings.Contains(run.Error, `"a"`) {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if len(ex.calls) != 1 {
		t.Errorf("later steps must not run, calls = %v", ex.calls)
	}
	if a, _ := run.Step("a"); a.Status != store.Failed || a.Output != "partial" {
		t.Errorf("step a = %+v", a)
	}
	if b, _ := run.Step("b"); b.Status != store.Pending {
		t.Errorf("step b = %+v", b)
	}
}

func TestRunTemplateError(t *testing.T) {
	w := wf(t, "name: w\nparams: {x: {}}\nsteps: [{id: a, run: 'echo {{required \"x is needed\" .params.x}}'}]")
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, map[string]string{"x": ""})
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "x is needed") {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestRunStoreError(t *testing.T) {
	for _, n := range []int{1, 2, 3} {
		ms := &memStore{failOn: n}
		_, err := Engine{Exec: &fakeExec{}, Store: ms}.Run(context.Background(), wf(t, flow), map[string]string{"issue": "1"})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Errorf("failOn %d: err = %v", n, err)
		}
	}
}

func TestRunStoreErrorOnFailureSave(t *testing.T) {
	// saves: initial, a running, then the failed state (3rd) fails to save
	ex := &fakeExec{fail: map[string]error{"echo": errors.New("boom")}}
	_, err := Engine{Exec: ex, Store: &memStore{failOn: 3}}.Run(context.Background(), wf(t, flow), map[string]string{"issue": "1"})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v", err)
	}
}

func TestRunHelmStyleFunctions(t *testing.T) {
	w := wf(t, `
name: w
params: {name: {default: ada}}
steps:
  - id: a
    run: echo {{ .params.name | upper | quote }}
  - id: b
    run: echo {{ .steps.a.output | trim | default "none" }} {{ .params.name | default "x" }}
`)
	ex := &fakeExec{out: map[string]string{"echo \"ADA\"": "ADA\n"}}
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), w, map[string]string{"name": "ada"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if ex.calls[0].command != `echo "ADA"` || ex.calls[1].command != "echo ADA ada" {
		t.Errorf("calls = %+v", ex.calls)
	}
}
