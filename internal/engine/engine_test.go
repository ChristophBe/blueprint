package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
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

// memStore is a goroutine-safe in-memory Saver. Read saves directly only once
// the run is over; while it runs use last, saveCount and takeOver.
type memStore struct {
	mu     sync.Mutex
	saves  []store.Run
	failOn int // fail the Nth save (1-based), 0 = never
	locked map[string]bool
	// lockFails makes the next Lock calls fail, as if a resume held the claim.
	lockFails int
}

// SaveOwned refuses a run when the latest saved one has another Owner than owner.
func (m *memStore) SaveOwned(r store.Run, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.saves) - 1; i >= 0; i-- {
		if m.saves[i].ID == r.ID {
			if m.saves[i].Owner != owner {
				return fmt.Errorf("run %s: %w", r.ID, store.ErrTakenOver)
			}
			break
		}
	}
	m.saves = append(m.saves, r)
	if m.failOn == len(m.saves) {
		return errors.New("disk full")
	}
	return nil
}

// last returns the latest saved state.
func (m *memStore) last() store.Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saves[len(m.saves)-1].Clone()
}

// saveCount returns how many saves were made.
func (m *memStore) saveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.saves)
}

// takeOver simulates another process resuming the stored run: it saves the
// latest state under a new owner and returns the number of saves then.
func (m *memStore) takeOver(owner string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	taken := m.saves[len(m.saves)-1].Clone()
	taken.Owner = owner
	m.saves = append(m.saves, taken)
	return len(m.saves)
}

func (m *memStore) Dir(id string) string { return "/runs/" + id }

// Beat fails when the latest saved state of the run has another owner.
func (m *memStore) Beat(id, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.saves) - 1; i >= 0; i-- {
		if m.saves[i].ID == id {
			if m.saves[i].Owner != owner {
				return fmt.Errorf("run %s: %w", id, store.ErrTakenOver)
			}
			break
		}
	}
	return nil
}

// Get returns the latest saved snapshot of the run.
func (m *memStore) Get(id string) (store.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.saves) - 1; i >= 0; i-- {
		if m.saves[i].ID == id {
			return m.saves[i].Clone(), nil
		}
	}
	return store.Run{}, store.ErrNotFound
}

// Lock fails while another claim on the run is held.
func (m *memStore) Lock(id string) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lockFails > 0 {
		m.lockFails--
		return nil, errors.New("being resumed")
	}
	if m.locked[id] {
		return nil, errors.New("being resumed")
	}
	if m.locked == nil {
		m.locked = map[string]bool{}
	}
	m.locked[id] = true
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.locked, id)
	}, nil
}

// noResume gives fakes that never resume the Get and Lock a Saver needs.
type noResume struct{}

func (noResume) Get(string) (store.Run, error) { return store.Run{}, store.ErrNotFound }
func (noResume) Lock(string) (func(), error)   { return func() {}, nil }

// storeOf is a memStore that holds prev as its latest saved state, the
// starting point of a Resume.
func storeOf(prev store.Run) *memStore { return &memStore{saves: []store.Run{prev}} }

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

// scriptExec is the recording executor: it keeps every call (and its env in
// envs) and decides the result with fn(call, 1-based call number), or with
// ctxFn when the test needs the context (deadlines, cancellation).
type scriptExec struct {
	mu    sync.Mutex // parallel branches call Exec at the same time
	calls []call
	envs  [][]string
	fn    func(c call, n int) (string, error)
	ctxFn func(ctx context.Context, c call) (string, error)
}

func (s *scriptExec) Exec(ctx context.Context, command, stdin string, env []string) (string, error) {
	c := call{command, stdin}
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.envs = append(s.envs, env)
	n := len(s.calls)
	s.mu.Unlock()
	if s.ctxFn != nil {
		return s.ctxFn(ctx, c)
	}
	if s.fn == nil {
		return "", nil
	}
	return s.fn(c, n)
}

// snapshot returns copies of the calls and envs so far; use it instead of
// reading the fields while parallel branches may still be calling Exec.
func (s *scriptExec) snapshot() ([]call, [][]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	envs := make([][]string, len(s.envs))
	for i, e := range s.envs {
		envs[i] = slices.Clone(e)
	}
	return slices.Clone(s.calls), envs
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
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped || len(ex.calls) != 1 {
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

// answerBox is an Answers backend the test fills while the run waits.
type answerBox struct {
	mu      sync.Mutex
	answers map[string]store.Answer
	cleared []string
	err     error
}

func newBox() *answerBox { return &answerBox{answers: map[string]store.Answer{}} }

func (b *answerBox) put(step string, a store.Answer) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers[step] = a
}

func (b *answerBox) TakeAnswer(_, step string) (store.Answer, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return store.Answer{}, false, b.err
	}
	a, ok := b.answers[step]
	delete(b.answers, step)
	return a, ok, nil
}

func (b *answerBox) ClearAnswer(_, step string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cleared = append(b.cleared, step)
	delete(b.answers, step)
	return nil
}

// gateRun runs yaml in the background; respond is called for every snapshot in which a step waits.
func gateRun(t *testing.T, ex Executor, box *answerBox, yaml string, respond func(waiting store.StepResult, box *answerBox)) (store.Run, error) {
	t.Helper()
	e := Engine{Exec: ex, Store: &memStore{}, Answers: box, Poll: time.Millisecond}
	var mu sync.Mutex
	answered := map[string]bool{}
	e.OnUpdate = func(r store.Run) {
		if w, ok := r.Waiting(); ok {
			mu.Lock()
			key := fmt.Sprintf("%s/%d", w.ID, len(w.Iterations))
			first := !answered[key+w.Question]
			answered[key+w.Question] = true
			mu.Unlock()
			if first {
				go respond(w, box)
			}
		}
	}
	return e.Run(context.Background(), wf(t, yaml), nil)
}

func TestInputStepUsesAnswerAndDefault(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	y := `
name: w
steps:
  - id: ask
    input: "Name for {{ \"it\" | upper | lower }}?"
    default: anon
  - id: use
    run: 'hello {{.steps.ask.output}}'
`
	run, err := gateRun(t, ex, newBox(), y, func(w store.StepResult, b *answerBox) {
		if w.Kind != "input" || w.Default != "anon" {
			t.Errorf("waiting step = %+v", w)
		}
		b.put(w.ID, store.Answer{Text: "Ada"})
	})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if ask, _ := run.Step("ask"); ask.Status != store.Success || ask.Output != "Ada" || ask.Question != "Name for it?" {
		t.Errorf("ask = %+v", ask)
	}
	if ex.calls[0].command != "hello Ada" {
		t.Errorf("answer not used: %+v", ex.calls)
	}

	// an empty answer falls back to the default
	ex2 := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	if _, err := gateRun(t, ex2, newBox(), y, func(w store.StepResult, b *answerBox) { b.put(w.ID, store.Answer{}) }); err != nil {
		t.Fatal(err)
	}
	if ex2.calls[0].command != "hello anon" {
		t.Errorf("default not used: %+v", ex2.calls)
	}
}

func TestApproveStep(t *testing.T) {
	y := "name: w\nsteps:\n  - {id: gate, approve: 'ok?'}\n  - {id: after, run: after}\n"
	// approved: success, comment is the output
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := gateRun(t, ex, newBox(), y, func(w store.StepResult, b *answerBox) {
		b.put(w.ID, store.Answer{Approved: true, Text: "lgtm"})
	})
	if gate, _ := run.Step("gate"); err != nil || gate.Status != store.Success || gate.Output != "lgtm" || count(ex.calls, "after") != 1 {
		t.Fatalf("approved: %+v err %v", gate, err)
	}
	// rejected: the step and the run fail, the comment is the output, later steps do not run
	ex = &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err = gateRun(t, ex, newBox(), y, func(w store.StepResult, b *answerBox) {
		b.put(w.ID, store.Answer{Approved: false, Text: "not good"})
	})
	gate, _ := run.Step("gate")
	if err == nil || run.Status != store.Failed || gate.Status != store.Failed || gate.Output != "not good" || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("rejected: %+v err %v", gate, err)
	}
	if len(ex.calls) != 0 {
		t.Errorf("later steps must not run: %v", ex.calls)
	}
}

func TestRejectWithAllowFailureContinues(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", nil }}
	run, err := gateRun(t, ex, newBox(), `
name: w
steps:
  - {id: gate, approve: 'ok?', allow_failure: true}
  - {id: after, when: '{{ eq .steps.gate.status "failed" }}', run: 'react {{.steps.gate.output}}'}
`, func(w store.StepResult, b *answerBox) { b.put(w.ID, store.Answer{Text: "because"}) })
	if err != nil || run.Status != store.Success || count(ex.calls, "react because") != 1 {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
}

func TestReplanLoopUntilApprovedWithFeedback(t *testing.T) {
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.stdin != "" {
			return "plan:" + c.stdin, nil
		}
		return "", nil
	}}
	n := 0
	run, err := gateRun(t, ex, newBox(), `
name: w
agent: planner
steps:
  - id: planning
    loop:
      max: 3
      until: '{{ eq .steps.gate.status "success" }}'
      steps:
        - id: plan
          prompt: 'draft{{ if .steps.gate.output }} revise: {{ .steps.gate.output }}{{ end }}'
        - id: gate
          allow_failure: true
          approve: 'approve {{ .steps.plan.output }}?'
  - id: build
    run: 'build {{ .steps.plan.output }}'
`, func(w store.StepResult, b *answerBox) {
		n++
		if n == 1 { // first plan is rejected with feedback, the second one approved
			b.put(w.ID, store.Answer{Text: "add tests"})
			return
		}
		b.put(w.ID, store.Answer{Approved: true})
	})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	var prompts []string
	for _, c := range ex.calls {
		prompts = append(prompts, c.stdin)
	}
	if prompts[0] != "draft" || prompts[1] != "draft revise: add tests" {
		t.Errorf("feedback not passed to the next plan: %q", prompts)
	}
	if loop, _ := run.Step("planning"); len(loop.Iterations) != 2 {
		t.Errorf("loop passes = %d", len(loop.Iterations))
	}
	if last := ex.calls[len(ex.calls)-1].command; last != "build plan:draft revise: add tests" {
		t.Errorf("build used %q", last)
	}
}

func TestGateWaitsAndIsVisible(t *testing.T) {
	box := newBox()
	var snaps []store.Run
	var mu sync.Mutex
	e := Engine{Exec: &fakeExec{}, Store: &memStore{}, Answers: box, Poll: time.Millisecond,
		OnUpdate: func(r store.Run) { mu.Lock(); snaps = append(snaps, r); mu.Unlock() }}
	done := make(chan store.Run)
	go func() {
		r, _ := e.Run(context.Background(), wf(t, "name: w\nsteps: [{id: g, input: 'q?'}]"), nil)
		done <- r
	}()

	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		var waiting bool
		for _, s := range snaps {
			if w, ok := s.Waiting(); ok && w.Question == "q?" && w.Kind == "input" {
				waiting = true
			}
		}
		mu.Unlock()
		if waiting {
			break
		}
		select {
		case <-deadline:
			t.Fatal("no waiting snapshot")
		case <-time.After(time.Millisecond):
		}
	}
	box.put("g", store.Answer{Text: "x"})
	if r := <-done; r.Status != store.Success {
		t.Errorf("run = %+v", r)
	}
	if len(box.cleared) != 1 || box.cleared[0] != "g" {
		t.Errorf("stale answers must be cleared when the question is asked: %v", box.cleared)
	}
}

func TestStaleAnswerIsIgnored(t *testing.T) {
	box := newBox()
	box.put("g", store.Answer{Text: "stale"}) // cleared when the step starts waiting
	run, _ := gateRun(t, &fakeExec{}, box, "name: w\nsteps: [{id: g, input: 'q?'}]", func(w store.StepResult, b *answerBox) {
		b.put(w.ID, store.Answer{Text: "fresh"})
	})
	if g, _ := run.Step("g"); g.Output != "fresh" {
		t.Errorf("g = %+v", g)
	}
}

func TestGateCancelWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e := Engine{Exec: &fakeExec{}, Store: &memStore{}, Answers: newBox(), Poll: time.Millisecond,
		OnUpdate: func(r store.Run) {
			if _, ok := r.Waiting(); ok {
				cancel()
			}
		}}
	run, err := e.Run(ctx, wf(t, "name: w\nsteps: [{id: g, approve: 'ok?'}]"), nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if g, _ := run.Step("g"); g.Status != store.Failed {
		t.Errorf("g = %+v", g)
	}
}

func TestGateWithoutAnswersFails(t *testing.T) {
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), wf(t, "name: w\nsteps: [{id: g, input: 'q?'}]"), nil)
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "no way to receive answers") {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestGateAnswerBackendErrorFailsStep(t *testing.T) {
	box := newBox()
	box.err = errors.New("disk gone")
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Answers: box, Poll: time.Millisecond}.
		Run(context.Background(), wf(t, "name: w\nsteps: [{id: g, input: 'q?'}]"), nil)
	if err == nil || !strings.Contains(err.Error(), "disk gone") || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestGateQuestionTemplateError(t *testing.T) {
	w := wf(t, "name: w\nparams: {x: {}}\nsteps: [{id: g, approve: '{{required \"x needed\" .params.x}}'}]")
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Answers: newBox()}.Run(context.Background(), w, map[string]string{"x": ""})
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "x needed") {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}
