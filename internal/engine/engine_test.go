package engine

import (
	"context"
	"errors"
	"fmt"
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

// scriptExec decides every result with fn(call, 1-based call number).
type scriptExec struct {
	calls []call
	fn    func(c call, n int) (string, error)
}

func (s *scriptExec) Exec(_ context.Context, command, stdin string, _ []string) (string, error) {
	c := call{command, stdin}
	s.calls = append(s.calls, c)
	return s.fn(c, len(s.calls))
}

func runWith(t *testing.T, ex Executor, yaml string, params map[string]string) (store.Run, error) {
	t.Helper()
	return Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, yaml), params)
}

func count(cmds []call, command string) int {
	n := 0
	for _, c := range cmds {
		if c.command == command {
			n++
		}
	}
	return n
}

func TestWhenSkipsStep(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := runWith(t, ex, `
name: w
steps:
  - id: a
    run: ra
  - id: b
    when: '{{ eq .steps.a.status "failed" }}'
    run: rb
  - id: c
    when: '{{ eq .steps.a.status "success" }}'
    run: rc
`, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if b, _ := run.Step("b"); b.Status != store.Skipped {
		t.Errorf("b = %+v", b)
	}
	if count(ex.calls, "rb") != 0 || count(ex.calls, "rc") != 1 {
		t.Errorf("calls = %v", ex.calls)
	}
}

func TestWhenMustBeBool(t *testing.T) {
	run, err := runWith(t, &fakeExec{}, "name: w\nsteps: [{id: a, run: x, when: 'maybe'}]", nil)
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), `got "maybe"`) {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestAllowFailureContinues(t *testing.T) {
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "bad" {
			return "oops", errors.New("exit status 1")
		}
		return "", nil
	}}
	run, err := runWith(t, ex, `
name: w
steps:
  - {id: a, run: bad, allow_failure: true}
  - {id: b, when: '{{ eq .steps.a.status "failed" }}', run: after}
`, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if a, _ := run.Step("a"); a.Status != store.Failed || a.Output != "oops" || a.Error == "" {
		t.Errorf("a = %+v", a)
	}
	if count(ex.calls, "after") != 1 {
		t.Errorf("calls = %v", ex.calls)
	}
}

const healLoop = `
name: w
steps:
  - id: heal
    loop:
      max: 4
      until: '{{ eq .steps.verify.status "success" }}'
      steps:
        - id: fix
          prompt: 'n={{.loop.index}}/{{.loop.max}} last={{ .steps.verify.output | default "none" }}'
        - id: verify
          run: verify
          allow_failure: true
  - id: report
    run: 'done {{.steps.heal.iterations}} {{.steps.verify.output}}'
`

func verifyFailsTimes(failures int) *scriptExec {
	n := 0
	return &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command != "verify" {
			return "", nil
		}
		n++
		if n <= failures {
			return fmt.Sprintf("fail%d", n), errors.New("exit status 1")
		}
		return "pass", nil
	}}
}

func TestLoopStopsOnResult(t *testing.T) {
	ex := verifyFailsTimes(1)
	run, err := runWith(t, ex, healLoop, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	heal, _ := run.Step("heal")
	if heal.Status != store.Success || len(heal.Iterations) != 2 {
		t.Fatalf("heal = %+v", heal)
	}
	// iteration 1 sees no previous result, iteration 2 sees verify's output of iteration 1
	prompts := []string{}
	for _, c := range ex.calls {
		if c.stdin != "" {
			prompts = append(prompts, c.stdin)
		}
	}
	if len(prompts) != 2 || prompts[0] != "n=1/4 last=none" || prompts[1] != "n=2/4 last=fail1" {
		t.Errorf("prompts = %q", prompts)
	}
	// inner results and the iteration count stay readable after the loop
	if last := ex.calls[len(ex.calls)-1]; last.command != "done 2 pass" {
		t.Errorf("report command = %q", last.command)
	}
}

func TestLoopCounterStop(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := runWith(t, ex, `
name: w
steps:
  - id: l
    loop:
      max: 5
      until: '{{ ge .loop.index 3 }}'
      steps: [{id: a, run: tick}]
`, nil)
	if err != nil || run.Status != store.Success || count(ex.calls, "tick") != 3 {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
}

func TestLoopWithoutUntilRunsMax(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := runWith(t, ex, "name: w\nsteps: [{id: l, loop: {max: 3, steps: [{id: a, run: tick}]}}]", nil)
	if err != nil || run.Status != store.Success || count(ex.calls, "tick") != 3 {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestLoopMaxReached(t *testing.T) {
	run, err := runWith(t, verifyFailsTimes(99), healLoop, nil)
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "max iterations") {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	heal, _ := run.Step("heal")
	if heal.Status != store.Failed || len(heal.Iterations) != 4 {
		t.Errorf("heal = %+v", heal)
	}
	if report, _ := run.Step("report"); report.Status != store.Pending {
		t.Errorf("report must not run: %+v", report)
	}
}

func TestLoopMaxReachedAllowFailure(t *testing.T) {
	y := strings.Replace(healLoop, "  - id: heal\n", "  - id: heal\n    allow_failure: true\n", 1)
	run, err := runWith(t, verifyFailsTimes(99), y, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if heal, _ := run.Step("heal"); heal.Status != store.Failed {
		t.Errorf("heal = %+v", heal)
	}
	if report, _ := run.Step("report"); report.Status != store.Success {
		t.Errorf("report = %+v", report)
	}
}

func TestLoopInnerFailureStops(t *testing.T) {
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "boom" {
			return "", errors.New("exit status 2")
		}
		return "", nil
	}}
	run, err := runWith(t, ex, "name: w\nsteps: [{id: l, loop: {max: 3, steps: [{id: a, run: boom}, {id: b, run: never}]}}]", nil)
	var se *stepError
	if !errors.As(err, &se) || se.ID != "a" || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if count(ex.calls, "never") != 0 || count(ex.calls, "boom") != 1 {
		t.Errorf("calls = %v", ex.calls)
	}
	if l, _ := run.Step("l"); l.Status != store.Failed || len(l.Iterations) != 1 {
		t.Errorf("l = %+v", l)
	}
}

func TestLoopUntilMustBeBool(t *testing.T) {
	run, err := runWith(t, &fakeExec{}, "name: w\nsteps: [{id: l, loop: {max: 2, until: 'x', steps: [{id: a, run: r}]}}]", nil)
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "until") {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestLoopSkippedByWhen(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := runWith(t, ex, "name: w\nsteps: [{id: l, when: 'false', loop: {max: 2, steps: [{id: a, run: r}]}}]", nil)
	if err != nil || len(ex.calls) != 0 {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	if l, _ := run.Step("l"); l.Status != store.Skipped {
		t.Errorf("l = %+v", l)
	}
}

func TestLoopStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ex := &scriptExec{fn: func(call, int) (string, error) { cancel(); return "", nil }}
	w := wf(t, "name: w\nsteps: [{id: l, loop: {max: 5, steps: [{id: a, run: r}]}}]")
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Failed || len(ex.calls) != 1 {
		t.Fatalf("run = %+v err = %v calls = %d", run, err, len(ex.calls))
	}
}

func TestSnapshotsAreIndependent(t *testing.T) {
	var snaps []store.Run
	e := Engine{Exec: verifyFailsTimes(1), Store: &memStore{}, OnUpdate: func(r store.Run) { snaps = append(snaps, r) }}
	if _, err := e.Run(context.Background(), wf(t, healLoop), nil); err != nil {
		t.Fatal(err)
	}
	first, last := 0, snaps[len(snaps)-1]
	for i, s := range snaps {
		if len(s.Steps[0].Iterations) == 1 {
			first = i
			break
		}
	}
	if n := len(snaps[first].Steps[0].Iterations); n != 1 {
		t.Errorf("early snapshot was mutated: %d iterations", n)
	}
	if n := len(last.Steps[0].Iterations); n != 2 {
		t.Errorf("final snapshot has %d iterations", n)
	}
}

func TestDirAgentAndRunVariables(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := runWith(t, ex, `
name: w
params: {who: {default: "it's me"}}
agent: default-agent
steps:
  - id: a
    dir: '{{.run.dir}}/wt dir'
    run: 'echo {{.run.id}}'
  - id: b
    dir: "/tmp/{{.params.who}}"
    prompt: 'hi'
  - id: c
    agent: other-agent
    prompt: 'hi'
  - id: d
    prompt: 'hi'
`, map[string]string{"who": "it's me"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	want := []call{
		{"cd '/runs/" + run.ID + "/wt dir' && echo " + run.ID, ""},
		{`cd '/tmp/it'\''s me' && default-agent`, "hi"}, // quote in dir is escaped, agent gets the prompt on stdin
		{"other-agent", "hi"},
		{"default-agent", "hi"},
	}
	for i, w := range want {
		if ex.calls[i] != w {
			t.Errorf("call %d = %+v, want %+v", i, ex.calls[i], w)
		}
	}
}

func TestDirTemplateError(t *testing.T) {
	w := wf(t, "name: w\nparams: {x: {}}\nsteps: [{id: a, run: x, dir: '{{required \"dir needed\" .params.x}}'}]")
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, map[string]string{"x": ""})
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "dir needed") {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}
