package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// fakeBackend runs workflows that finish when released (gate) or cancelled.
type fakeBackend struct {
	wfs     []workflow.Workflow
	past    []store.Run
	loadErr error
	runsErr error
	runErr  error              // Run fails before starting (e.g. bad params)
	done    []store.StepResult // steps of a successful run (default: one step)

	answerErr error
	answers   chan answerCall // every answer, for the test to inspect
	deliver   chan answerCall // workflows named "ask*" wait for an answer here

	mu    sync.Mutex
	gates map[string]chan struct{}
	n     int
	ctxs  []context.Context
}

func newBackend(wfs []workflow.Workflow) *fakeBackend {
	b := &fakeBackend{wfs: wfs, gates: map[string]chan struct{}{}, answers: make(chan answerCall, 4), deliver: make(chan answerCall, 4)}
	for _, w := range wfs {
		b.gates[w.Name] = make(chan struct{})
	}
	return b
}

func (b *fakeBackend) Workflows() ([]workflow.Workflow, error) { return b.wfs, b.loadErr }
func (b *fakeBackend) Runs() ([]store.Run, error)              { return b.past, b.runsErr }
func (b *fakeBackend) release(name string)                     { close(b.gates[name]) }

func (b *fakeBackend) Run(ctx context.Context, name string, params map[string]string, on func(store.Run)) (store.Run, error) {
	if b.runErr != nil {
		return store.Run{}, b.runErr
	}
	b.mu.Lock()
	b.n++
	id := fmt.Sprintf("%s-%d", name, b.n)
	b.ctxs = append(b.ctxs, ctx)
	gate := b.gates[name]
	b.mu.Unlock()
	if strings.HasPrefix(name, "ask") {
		return b.askRun(ctx, id, name, on)
	}

	run := store.Run{ID: id, Workflow: name, Params: params, Status: store.Running, Started: time.Now(),
		Steps: []store.StepResult{{ID: "step", Status: store.Running}}}
	on(run)
	select {
	case <-gate:
		run.Status = store.Success
		run.Steps = []store.StepResult{{ID: "step", Status: store.Success, Output: "output of " + id}}
		if b.done != nil {
			run.Steps = b.done
		}
	case <-ctx.Done():
		run.Status, run.Error = store.Failed, "context canceled"
		run.Steps = []store.StepResult{{ID: "step", Status: store.Failed}} // never mutate an emitted slice
	}
	on(run)
	return run, nil
}

type answerCall struct {
	run, step string
	ans       store.Answer
}

func (b *fakeBackend) Answer(runID, stepID string, a store.Answer) error {
	if b.answerErr != nil {
		return b.answerErr
	}
	c := answerCall{runID, stepID, a}
	b.answers <- c
	b.deliver <- c
	return nil
}

// askRun waits at an input or approve step (named by the workflow: ask-input, ask-approve) until answered.
func (b *fakeBackend) askRun(ctx context.Context, id, name string, on func(store.Run)) (store.Run, error) {
	kind := strings.TrimPrefix(name, "ask-")
	run := store.Run{ID: id, Workflow: name, Status: store.Running, Started: time.Now(),
		Steps: []store.StepResult{{ID: "gate", Status: store.Waiting, Kind: kind, Question: "Really " + kind + "?", Default: "dflt"}}}
	on(run)
	select {
	case a := <-b.deliver:
		st := store.Success
		if kind == "approve" && !a.ans.Approved {
			st = store.Failed
		}
		run.Status = st
		run.Steps = []store.StepResult{{ID: "gate", Status: st, Output: "got:" + a.ans.Text}}
	case <-ctx.Done():
		run.Status, run.Error = store.Failed, "context canceled"
		run.Steps = []store.StepResult{{ID: "gate", Status: store.Failed}}
	}
	on(run)
	return run, nil
}

// driver is a tiny Bubble Tea runtime: it runs commands concurrently and feeds their messages back.
type driver struct {
	t    *testing.T
	m    tea.Model
	msgs chan tea.Msg
}

func newDriver(t *testing.T, b Backend) *driver {
	t.Helper()
	m, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	return &driver{t: t, m: m, msgs: make(chan tea.Msg, 100)}
}

func (d *driver) send(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	d.m, cmd = d.m.Update(msg)
	if cmd != nil {
		d.run(cmd)
	}
	return cmd
}

// run executes cmd in the background and queues its message; batches fan out.
func (d *driver) run(cmd tea.Cmd) {
	go func() {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				if c != nil {
					d.run(c)
				}
			}
			return
		}
		d.msgs <- msg
	}()
}

func (d *driver) keys(ks ...tea.KeyMsg) {
	for _, k := range ks {
		d.send(k)
	}
}

func (d *driver) typ(s string) { d.send(runes(s)) }

func (d *driver) model() Model { return d.m.(Model) }

// until processes async messages until cond holds on the view.
func (d *driver) until(cond func(view string) bool) string {
	d.t.Helper()
	deadline := time.After(3 * time.Second)
	for !cond(d.m.View()) {
		select {
		case msg := <-d.msgs:
			d.send(msg)
		case <-deadline:
			d.t.Fatalf("condition not met, view:\n%s", d.m.View())
		}
	}
	return d.m.View()
}

func contains(s string) func(string) bool {
	return func(v string) bool { return strings.Contains(v, s) }
}

func TestNewErrors(t *testing.T) {
	if _, err := New(&fakeBackend{loadErr: errors.New("bad yaml")}); err == nil {
		t.Error("expected workflow load error")
	}
	if _, err := New(&fakeBackend{runsErr: errors.New("corrupt run")}); err == nil {
		t.Error("expected run load error")
	}
}

func TestEmptyStates(t *testing.T) {
	d := newDriver(t, newBackend(nil))
	if v := d.m.View(); !strings.Contains(v, "No workflows found") {
		t.Errorf("view:\n%s", v)
	}
	d = newDriver(t, newBackend(parse(t, wfPlain)))
	if v := d.m.View(); !strings.Contains(v, "No runs yet") || !strings.Contains(v, "type / to start") {
		t.Errorf("view:\n%s", v)
	}
	// keys with nothing selected must not panic
	d.keys(kTab, kUp, kDown, tea.KeyMsg{Type: tea.KeyCtrlX}, tea.KeyMsg{Type: tea.KeyCtrlN}, tea.KeyMsg{Type: tea.KeyCtrlP})
}

func TestStartRunFlow(t *testing.T) {
	b := newBackend(parse(t, wfFlow))
	d := newDriver(t, b)
	d.typ("/")
	if v := d.m.View(); !strings.Contains(v, "/flow") {
		t.Errorf("picker not shown:\n%s", v)
	}
	d.typ("flow")
	d.keys(kEnter)
	if v := d.m.View(); !strings.Contains(v, "issue ▸") || !strings.Contains(v, "1/2") {
		t.Errorf("params prompt missing:\n%s", v)
	}
	d.typ("TestFoo")
	d.keys(kEnter)
	if v := d.m.View(); !strings.Contains(v, "mode ▸") || !strings.Contains(v, "fast") {
		t.Errorf("default placeholder missing:\n%s", v)
	}
	d.keys(kEnter) // use default, starts the run
	d.until(contains("step"))
	b.release("flow")
	v := d.until(contains("output of flow-1"))
	if !strings.Contains(v, "success") {
		t.Errorf("view:\n%s", v)
	}
	if got := d.model().runs[0].run.Params; got["issue"] != "TestFoo" || got["mode"] != "fast" {
		t.Errorf("params = %v", got)
	}
}

func TestDeferBodyRenderedNested(t *testing.T) {
	b := newBackend(parse(t, wfFlow))
	b.done = []store.StepResult{
		{ID: "cleanup", Status: store.Success, Deferred: []store.StepResult{{ID: "inner", Status: store.Success, Output: "x"}}},
		{ID: "never", Status: store.Skipped},
	}
	d := newDriver(t, b)
	d.typ("/flow")
	d.keys(kEnter)
	d.typ("T")
	d.keys(kEnter, kEnter)
	d.until(contains("step"))
	b.release("flow")
	v := d.until(contains("inner"))
	if i, j := strings.Index(v, "cleanup"), strings.Index(v, "inner"); i < 0 || j < i {
		t.Errorf("deferred step not shown after its defer:\n%s", v)
	}
	var cleanupCol, innerCol int
	for _, l := range strings.Split(ansi.Strip(v), "\n") {
		if i := strings.Index(l, "cleanup"); i >= 0 {
			cleanupCol = len([]rune(l[:i]))
		}
		if i := strings.Index(l, "inner"); i >= 0 {
			innerCol = len([]rune(l[:i]))
		}
	}
	if innerCol <= cleanupCol {
		t.Errorf("inner (col %d) not indented under cleanup (col %d):\n%s", innerCol, cleanupCol, v)
	}
}

func TestConcurrentRunsAndSwitching(t *testing.T) {
	b := newBackend(parse(t, wfPlain, wfFlaky))
	d := newDriver(t, b)
	start := func(name string) { d.typ("/" + name); d.keys(kEnter) }

	start("plain")
	d.until(contains("plain-1"))
	start("flaky-flow")
	d.until(contains("flaky-flow-2"))
	if m := d.model(); len(m.runs) != 2 || m.runs[0].run.Workflow != "flaky-flow" || m.sel != 0 {
		t.Fatalf("new run must be first and selected: %+v", m.runs)
	}

	d.keys(kTab) // to the older run
	if d.model().selected().run.Workflow != "plain" {
		t.Fatal("tab must select the older run")
	}
	b.release("plain") // finishes while the other is still running
	v := d.until(contains("output of plain-1"))
	if strings.Contains(v, "output of flaky-flow-2") {
		t.Error("runs must not mix")
	}
	if d.model().runs[0].run.Status != store.Running {
		t.Errorf("other run state = %s", d.model().runs[0].run.Status)
	}
	d.keys(tea.KeyMsg{Type: tea.KeyShiftTab}) // back
	d.until(contains("flaky-flow-2"))
	b.release("flaky-flow")
	d.until(contains("output of flaky-flow-2"))
	d.keys(tea.KeyMsg{Type: tea.KeyCtrlN}, tea.KeyMsg{Type: tea.KeyCtrlP})
	if d.model().sel != 0 {
		t.Errorf("sel = %d", d.model().sel)
	}
}

func TestCancelSelectedRun(t *testing.T) {
	b := newBackend(parse(t, wfPlain))
	d := newDriver(t, b)
	d.typ("/plain")
	d.keys(kEnter)
	d.until(contains("plain-1"))
	d.keys(tea.KeyMsg{Type: tea.KeyCtrlX})
	v := d.until(contains("cancelled"))
	if !d.model().runs[0].cancelled || d.model().runs[0].live {
		t.Errorf("run = %+v", d.model().runs[0])
	}
	if !strings.Contains(v, "failed") {
		t.Errorf("view:\n%s", v)
	}
}

func TestQuitCancelsAllRuns(t *testing.T) {
	b := newBackend(parse(t, wfPlain, wfFlaky))
	d := newDriver(t, b)
	for _, n := range []string{"plain", "flaky-flow"} {
		d.typ("/" + n)
		d.keys(kEnter)
		d.until(contains(n + "-"))
	}
	cmd := d.send(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("expected quit cmd")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.ctxs) != 2 {
		t.Fatalf("started %d runs", len(b.ctxs))
	}
	for i, ctx := range b.ctxs {
		if ctx.Err() == nil {
			t.Errorf("run %d not cancelled", i)
		}
	}
}

func TestStartFailureShownAsFailedRun(t *testing.T) {
	b := newBackend(parse(t, wfPlain))
	b.runErr = errors.New("missing required param")
	d := newDriver(t, b)
	d.typ("/plain")
	d.keys(kEnter)
	d.until(contains("missing required param"))
	if d.model().runs[0].run.Status != store.Failed {
		t.Error("run must be failed")
	}
}

func TestPastRunsAreReadOnly(t *testing.T) {
	loop := store.Run{ID: "old-1", Workflow: "heal", Status: store.Success, Started: time.Now().Add(-time.Hour),
		Steps: []store.StepResult{
			{ID: "retry", Status: store.Success, Max: 3, Iterations: []store.Iteration{
				{Index: 1, Steps: []store.StepResult{{ID: "check", Status: store.Failed, Output: "nope"}}},
				{Index: 2, Steps: []store.StepResult{{ID: "check", Status: store.Success, Output: "all green"}}},
			}},
			{ID: "extra", Status: store.Skipped},
		}}
	b := newBackend(parse(t, wfPlain))
	b.past = []store.Run{loop, {ID: "old-0", Workflow: "flow", Status: store.Failed, Error: "step \"a\" failed: boom"}}
	d := newDriver(t, b)

	v := d.m.View()
	for _, want := range []string{"heal", "flow", "↻ 2/3", "check", "extra", "–"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q:\n%s", want, v)
		}
	}
	d.keys(tea.KeyMsg{Type: tea.KeyCtrlX}) // nothing live: no-op
	d.keys(kDown, kDown, kDown, kDown)     // rows: retry, check, extra -> clamped
	if got := d.model().selected().cursor; got != 2 {
		t.Errorf("cursor = %d, want 2", got)
	}
	d.keys(kUp)
	if v := d.m.View(); !strings.Contains(v, "all green") {
		t.Errorf("inner step output not shown:\n%s", v)
	}
	d.keys(kTab)
	if v := d.m.View(); !strings.Contains(v, "boom") {
		t.Errorf("failed run error not shown:\n%s", v)
	}
	// each run keeps its own step cursor
	d.keys(kTab)
	if got := d.model().selected().cursor; got != 1 {
		t.Errorf("cursor not kept per run: %d", got)
	}
}

func TestLayoutFitsTerminal(t *testing.T) {
	b := newBackend(parse(t, wfPlain, wfFlow, wfFlaky))
	long := strings.Repeat("0123456789", 30) + "\n\x1b[31mred\x1b[0m\ttab\r\n"
	b.past = []store.Run{{ID: "old", Workflow: "plain", Status: store.Success, Started: time.Now(),
		Steps: []store.StepResult{{ID: "a", Status: store.Success, Output: strings.Repeat("line\n", 100) + long}}}}
	d := newDriver(t, b)
	d.typ("/")

	for _, size := range [][2]int{{100, 30}, {60, 20}, {40, 12}, {20, 8}} {
		d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		lines := strings.Split(d.m.View(), "\n")
		if len(lines) != size[1] {
			t.Errorf("%v: %d lines, want %d", size, len(lines), size[1])
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Errorf("%v: line %d is %d cells wide: %q", size, i, w, l)
			}
		}
	}
	if v := d.m.View(); strings.Contains(v, "\x1b[31m") || strings.Contains(v, "\r") || strings.Contains(v, "\t") {
		t.Error("command output must be sanitised")
	}
}

func TestParamsErrorShownInLayout(t *testing.T) {
	d := newDriver(t, newBackend(parse(t, wfFlow)))
	d.typ("/flow")
	d.keys(kEnter, kEnter)
	if v := d.m.View(); !strings.Contains(v, "issue is required") {
		t.Errorf("view:\n%s", v)
	}
	d.keys(kEsc)
	if v := d.m.View(); strings.Contains(v, "required") || !strings.Contains(v, "type / to start") {
		t.Errorf("esc must return to idle:\n%s", v)
	}
}

func TestTail(t *testing.T) {
	if got := tail("a\nb\nc\nd\n", 3); got != "…\nc\nd" {
		t.Errorf("tail = %q", got)
	}
	if got := tail("a\nb", 5); got != "a\nb" {
		t.Errorf("tail = %q", got)
	}
	if got := tail("a\nb", 0); got != "…" {
		t.Errorf("tail = %q", got)
	}
}

const (
	wfAskInput   = "name: ask-input\nsteps: [{id: gate, input: q}]"
	wfAskApprove = "name: ask-approve\nsteps: [{id: gate, approve: q}]"
)

func startAsk(t *testing.T, b *fakeBackend, name string) *driver {
	t.Helper()
	d := newDriver(t, b)
	d.typ("/" + name)
	d.keys(kEnter)
	d.until(contains("? gate (" + strings.TrimPrefix(name, "ask-") + ")"))
	return d
}

func TestInputStepIsAnsweredInTheTUI(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	d := startAsk(t, b, "ask-input")
	v := d.m.View()
	if !strings.Contains(v, "Really input?") || !strings.Contains(v, "input ▸") || !strings.Contains(v, "dflt") || !strings.Contains(v, "?") {
		t.Errorf("question/prompt missing:\n%s", v)
	}
	// "/" is text while a question is open, not the workflow picker
	d.typ("/fix it")
	d.keys(tea.KeyMsg{Type: tea.KeyBackspace})
	if v := d.m.View(); !strings.Contains(v, "input ▸ /fix i█") {
		t.Errorf("typed text missing:\n%s", v)
	}
	d.keys(kEsc)
	d.typ("use x")
	d.keys(tea.KeyMsg{Type: tea.KeySpace})
	d.typ("now")
	d.keys(kEnter)
	got := <-b.answers
	if got.run != "ask-input-1" || got.step != "gate" || got.ans.Text != "use x now" || !got.ans.Approved {
		t.Errorf("answer = %+v", got)
	}
	d.until(contains("got:use x now"))
	if v := d.m.View(); !strings.Contains(v, "type / to start") {
		t.Errorf("finished run must give back the normal prompt:\n%s", v)
	}
}

func TestApproveStepApproveAndReject(t *testing.T) {
	for _, tc := range []struct {
		typed    string
		approved bool
		text     string
	}{{"", true, ""}, {"y", true, ""}, {"Yes", true, ""}, {"needs tests", false, "needs tests"}} {
		b := newBackend(parse(t, wfAskApprove))
		d := startAsk(t, b, "ask-approve")
		if v := d.m.View(); !strings.Contains(v, "enter = approve") {
			t.Errorf("hint missing:\n%s", v)
		}
		d.typ(tc.typed)
		d.keys(kEnter)
		got := <-b.answers
		if got.ans.Approved != tc.approved || got.ans.Text != tc.text {
			t.Errorf("typed %q: answer = %+v", tc.typed, got)
		}
		d.until(contains("got:" + tc.text))
	}
}

func TestAnswerErrorAndDoubleEnter(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	b.answerErr = errors.New("disk full")
	d := startAsk(t, b, "ask-input")
	d.typ("x")
	d.keys(kEnter)
	if v := d.m.View(); !strings.Contains(v, "disk full") || !strings.Contains(v, "input ▸ x") {
		t.Errorf("error must be shown and the text kept:\n%s", v)
	}
	b.answerErr = nil
	d.keys(kEnter)
	d.keys(kEnter) // the engine has not moved on yet: no second answer
	if got := <-b.answers; got.ans.Text != "x" {
		t.Errorf("answer = %+v", got)
	}
	if v := d.m.View(); !strings.Contains(v, "answered") && !strings.Contains(v, "got:x") {
		t.Errorf("view:\n%s", v)
	}
	select {
	case extra := <-b.answers:
		t.Errorf("second answer sent: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWaitingRunKeepsNavigationAndCancel(t *testing.T) {
	b := newBackend(parse(t, wfAskInput, wfPlain))
	d := startAsk(t, b, "ask-input")
	d.typ("/plain")
	d.keys(kEsc)
	// switching runs works while waiting; the other run has the normal prompt
	d.typ("/plain")
	d.keys(tea.KeyMsg{Type: tea.KeyCtrlX}) // cancels the waiting run
	d.until(contains("cancelled"))
	// a past waiting run (other process) is read only: nothing to answer
	b2 := newBackend(nil)
	b2.past = []store.Run{{ID: "old", Workflow: "x", Status: store.Running, Steps: []store.StepResult{{ID: "gate", Status: store.Waiting, Kind: "input", Question: "q"}}}}
	d2 := newDriver(t, b2)
	if v := d2.m.View(); strings.Contains(v, "input ▸") {
		t.Errorf("past run must not offer an answer line:\n%s", v)
	}
}

func TestWaitingLayoutFitsSmallTerminals(t *testing.T) {
	b := newBackend(parse(t, wfAskApprove))
	d := startAsk(t, b, "ask-approve")
	for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 8}, {120, 40}} {
		d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		lines := strings.Split(d.m.View(), "\n")
		if len(lines) != max(size[1], 8) {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for _, l := range lines {
			if ansi.StringWidth(l) > max(size[0], 20) {
				t.Errorf("%v: line too wide (%d): %q", size, ansi.StringWidth(l), l)
			}
		}
	}
}
