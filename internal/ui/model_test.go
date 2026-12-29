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

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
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

	resumed []string // ids passed to Resume
	refuse  string   // when set, Resume is refused with this error
	fixed   []bool   // the fix flag of each Resume

	// cancelEnds, when set, is the status a cancelled Run ends with: the final
	// snapshot is not sent (the UI drops it) but the returned run has it, like
	// a run whose defers ran after the cancellation.
	cancelEnds string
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
		run.Status, run.Error = store.Stopped, "context canceled"
		run.Steps = []store.StepResult{{ID: "step", Status: store.Failed}} // never mutate an emitted slice
		if b.cancelEnds != "" {
			run.Status = b.cancelEnds
			return run, nil
		}
	}
	on(run)
	return run, nil
}

// Resume continues a past run of the fake: it runs until the workflow's gate is released.
func (b *fakeBackend) Resume(ctx context.Context, runID string, fix bool, on func(store.Run)) (store.Run, error) {
	b.mu.Lock()
	b.resumed = append(b.resumed, runID)
	b.fixed = append(b.fixed, fix)
	b.mu.Unlock()
	if b.refuse != "" {
		return store.Run{}, errors.New(b.refuse)
	}
	for _, r := range b.past {
		if r.ID != runID {
			continue
		}
		r.Status, r.Error = store.Running, ""
		on(r)
		select {
		case <-b.gates[r.Workflow]:
			r.Status = store.Success
		case <-ctx.Done():
			r.Status, r.Error = store.Stopped, "context canceled"
		}
		on(r)
		return r, nil
	}
	return store.Run{}, fmt.Errorf("run %s not found", runID)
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
		run.Status, run.Error = store.Stopped, "context canceled"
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
	d.typ("n") // nothing to start
	if v := d.m.View(); len(d.model().overlays) != 0 || !strings.Contains(v, "no workflows found") {
		t.Errorf("view:\n%s", v)
	}
	d = newDriver(t, newBackend(parse(t, wfPlain)))
	if v := d.m.View(); !strings.Contains(v, "No runs yet") || !strings.Contains(v, "Press n to start") || !strings.Contains(v, "plain") {
		t.Errorf("view:\n%s", v)
	}
	// keys with nothing selected must not panic, in every pane
	for i := 0; i < 3; i++ {
		d.keys(kUp, kDown, kCtrlX, kEnter, kPgUp, kPgDown, runes("x"), runes("r"), runes("f"), runes(" "), runes("g"), runes("G"), runes("]"), runes("["), runes("a"), runes("s"))
		d.keys(kEsc, kTab)
	}
}

func TestStartRunFlow(t *testing.T) {
	b := newBackend(parse(t, wfFlow))
	d := newDriver(t, b)
	d.typ("n")
	if v := d.m.View(); !strings.Contains(v, "Start a workflow") || !strings.Contains(v, "flow") {
		t.Errorf("palette not shown:\n%s", v)
	}
	d.typ("flow")
	d.keys(kEnter)
	if v := d.m.View(); !strings.Contains(v, "issue *") || !strings.Contains(v, "mode") || !strings.Contains(v, "default: fast") {
		t.Errorf("form missing:\n%s", v)
	}
	d.typ("TestFoo")
	d.keys(kCtrlS) // mode keeps its default
	d.until(contains("step"))
	b.release("flow")
	v := d.until(contains("output of flow-1"))
	if !strings.Contains(v, "success") {
		t.Errorf("view:\n%s", v)
	}
	if got := d.model().runs[0].run.Params; got["issue"] != "TestFoo" || got["mode"] != "fast" {
		t.Errorf("params = %v", got)
	}
	if len(d.model().overlays) != 0 {
		t.Error("overlays must be closed after the start")
	}
}

func TestDeferBodyRenderedNested(t *testing.T) {
	b := newBackend(parse(t, wfFlow))
	b.done = []store.StepResult{
		{ID: "cleanup", Status: store.Success, Deferred: []store.StepResult{{ID: "inner", Status: store.Success, Output: "x"}}},
		{ID: "never", Status: store.Skipped},
	}
	d := newDriver(t, b)
	d.start("flow", "T")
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

	d.start("plain")
	d.untilRun("plain-1")
	d.start("flaky-flow")
	d.untilRun("flaky-flow-2")
	if m := d.model(); len(m.runs) != 2 || m.runs[0].run.Workflow != "flaky-flow" || m.sel != 0 {
		t.Fatalf("new run must be first and selected: %+v", m.runs)
	}

	d.keys(kShiftTab) // steps -> runs (the focus ring is runs, steps, output)
	if d.model().focus != focusRuns {
		t.Fatalf("focus = %v", d.model().focus)
	}
	d.keys(kDown) // to the older run
	if d.model().selected().run.Workflow != "plain" {
		t.Fatal("down in the runs pane must select the older run")
	}
	b.release("plain") // finishes while the other is still running
	v := d.until(contains("output of plain-1"))
	if strings.Contains(v, "output of flaky-flow-2") {
		t.Error("runs must not mix")
	}
	if d.model().runs[0].run.Status != store.Running {
		t.Errorf("other run state = %s", d.model().runs[0].run.Status)
	}
	d.keys(kUp) // back
	b.release("flaky-flow")
	d.until(contains("output of flaky-flow-2"))
	if d.model().sel != 0 {
		t.Errorf("sel = %d", d.model().sel)
	}
}

func TestCancelSelectedRunAsksFirst(t *testing.T) {
	b := newBackend(parse(t, wfPlain))
	d := newDriver(t, b)
	d.start("plain")
	d.untilRun("plain-1")
	d.typ("x")
	if v := d.m.View(); !strings.Contains(v, "Cancel run?") || d.model().runs[0].cancelled {
		t.Fatalf("no confirmation:\n%s", v)
	}
	d.typ("n") // no
	if d.model().runs[0].cancelled || len(d.model().overlays) != 0 {
		t.Fatal("n must keep the run")
	}
	d.keys(kCtrlX)
	d.typ("y")
	v := d.until(func(v string) bool { return contains("stopped")(v) && !d.model().runs[0].live })
	if !d.model().runs[0].cancelled || d.model().runs[0].live {
		t.Errorf("run = %+v", d.model().runs[0])
	}
	if !strings.Contains(v, "stopped") {
		t.Errorf("view:\n%s", v)
	}
}

func TestQuitCancelsAllRunsAfterConfirmation(t *testing.T) {
	b := newBackend(parse(t, wfPlain, wfFlaky))
	d := newDriver(t, b)
	for _, n := range []string{"plain", "flaky-flow"} {
		d.start(n)
		d.untilRun(n + "-" + fmt.Sprint(len(d.model().runs)))
	}
	if cmd := d.send(kCtrlC); cmd != nil {
		t.Fatal("quit with live runs must ask first")
	}
	if v := d.m.View(); !strings.Contains(v, "Quit blueprint?") || !strings.Contains(v, "2 runs") {
		t.Errorf("view:\n%s", v)
	}
	cmd := d.send(kCtrlC) // ctrl+c again confirms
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

func TestQuitWithoutLiveRunsIsImmediate(t *testing.T) {
	d := newDriver(t, newBackend(parse(t, wfPlain)))
	if cmd := d.send(kCtrlC); cmd == nil {
		t.Error("expected quit cmd")
	}
	d = newDriver(t, newBackend(parse(t, wfPlain)))
	d.typ("n")
	if cmd := d.send(kCtrlC); cmd == nil { // also out of an overlay
		t.Error("expected quit cmd")
	}
	// "n" declines the confirmation and keeps everything
	b := newBackend(parse(t, wfPlain))
	d = newDriver(t, b)
	d.start("plain")
	d.untilRun("plain-1")
	d.typ("q")
	d.typ("n")
	if len(d.model().overlays) != 0 || !d.model().runs[0].live {
		t.Error("declined quit must change nothing")
	}
}

func TestStartFailureShownAsFailedRun(t *testing.T) {
	b := newBackend(parse(t, wfPlain))
	b.runErr = errors.New("missing required param")
	d := newDriver(t, b)
	d.start("plain")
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
	d.keys(kCtrlX) // nothing live: no confirmation
	if len(d.model().overlays) != 0 {
		t.Error("a stored run cannot be cancelled")
	}
	rows := len(loop.Rows())
	d.keys(kTab, kDown, kDown, kDown, kDown, kDown, kDown) // steps pane, clamped to the last row
	if got := d.model().selected().cursor; got != rows-1 {
		t.Errorf("cursor = %d, want %d", got, rows-1)
	}
	d.keys(kUp)
	if v := d.m.View(); !strings.Contains(v, "all green") {
		t.Errorf("inner step output not shown:\n%s", v)
	}
	cursor := d.model().selected().cursor
	d.keys(kShiftTab, kDown) // to the second run
	if v := d.m.View(); !strings.Contains(v, "boom") {
		t.Errorf("failed run error not shown:\n%s", v)
	}
	// each run keeps its own step cursor
	d.keys(kUp)
	if got := d.model().selected().cursor; got != cursor {
		t.Errorf("cursor not kept per run: %d", got)
	}
}

func TestLayoutFitsTerminal(t *testing.T) {
	b := newBackend(parse(t, wfPlain, wfFlow, wfFlaky))
	long := strings.Repeat("0123456789", 30) + "\n\x1b[31mred\x1b[0m\ttab\r\n"
	b.past = []store.Run{{ID: "old", Workflow: "plain", Status: store.Success, Started: time.Now(),
		Steps: []store.StepResult{{ID: "a", Status: store.Success, Output: strings.Repeat("line\n", 100) + long}}}}
	d := newDriver(t, b)

	for _, size := range [][2]int{{120, 30}, {100, 30}, {80, 24}, {60, 20}, {50, 16}, {40, 12}, {20, 8}} {
		d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, name := range []string{"panes", "palette", "form", "help", "full"} {
			switch name {
			case "palette":
				d.typ("n")
			case "form":
				d.typ("flow")
				d.keys(kEnter)
			case "help":
				d.keys(kEsc, kEsc)
				d.typ("?")
			case "full":
				d.keys(kEsc)
				d.keys(kTab, kEnter)
			}
			lines := strings.Split(d.m.View(), "\n")
			if len(lines) != size[1] {
				t.Errorf("%v %s: %d lines, want %d", size, name, len(lines), size[1])
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w > size[0] {
					t.Errorf("%v %s: line %d is %d cells wide: %q", size, name, i, w, l)
				}
			}
		}
		d.keys(kEsc) // leave full screen
		d.keys(kShiftTab)
	}
	if v := d.m.View(); strings.Contains(v, "\x1b[31m") || strings.Contains(v, "\r") || strings.Contains(v, "\t") {
		t.Error("command output must be sanitised")
	}
}

func TestFormErrorShownAndEscGoesBack(t *testing.T) {
	d := newDriver(t, newBackend(parse(t, wfFlow)))
	d.typ("n")
	d.typ("flow")
	d.keys(kEnter, kCtrlS)
	if v := d.m.View(); !strings.Contains(v, "missing required param \"issue\"") {
		t.Errorf("view:\n%s", v)
	}
	d.keys(kEsc)
	if v := d.m.View(); !strings.Contains(v, "Start a workflow") || !strings.Contains(v, "flow") {
		t.Errorf("esc must return to the palette with its filter:\n%s", v)
	}
	d.keys(kEsc)
	if v := d.m.View(); strings.Contains(v, "required") || !strings.Contains(v, "Press n to start") {
		t.Errorf("second esc must close the palette:\n%s", v)
	}
}

func TestPaletteNoMatch(t *testing.T) {
	d := newDriver(t, newBackend(parse(t, wfFlow)))
	d.typ("n")
	d.typ("nope")
	d.keys(kEnter)
	if v := d.m.View(); !strings.Contains(v, "no workflow matches") || len(d.model().overlays) != 1 {
		t.Errorf("view:\n%s", v)
	}
}

const (
	wfAskInput   = "name: ask-input\nsteps: [{id: gate, input: q}]"
	wfAskApprove = "name: ask-approve\nsteps: [{id: gate, approve: q}]"
)

func startAsk(t *testing.T, b *fakeBackend, name string) *driver {
	t.Helper()
	d := newDriver(t, b)
	d.start(name)
	d.until(contains("Really " + strings.TrimPrefix(name, "ask-") + "?"))
	return d
}

func TestInputStepIsAnsweredInTheTUI(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	d := startAsk(t, b, "ask-input")
	v := d.m.View()
	if !strings.Contains(v, "Really input?") || !strings.Contains(v, "answer:") || !strings.Contains(v, "dflt") || !strings.Contains(v, "1 of 1 waiting") {
		t.Errorf("question/answer box missing:\n%s", v)
	}
	// "n" and "/" are text while the dock is open, not commands
	d.typ("/fix it")
	d.keys(kBksp)
	if v := d.m.View(); !strings.Contains(v, "/fix i") {
		t.Errorf("typed text missing:\n%s", v)
	}
	d.keys(kEsc) // dismisses the dock; the run keeps waiting
	if v := d.m.View(); strings.Contains(v, "answer:") || !strings.Contains(v, "press a") {
		t.Errorf("dock must be closed with a hint to reopen:\n%s", v)
	}
	d.typ("a") // reopens it
	if v := d.m.View(); !strings.Contains(v, "answer:") {
		t.Fatalf("dock not reopened:\n%s", v)
	}
	d.typ("use x")
	d.keys(kAltEnter) // a new line
	d.typ("now")
	d.keys(kEnter)
	got := <-b.answers
	if got.run != "ask-input-1" || got.step != "gate" || got.ans.Text != "use x\nnow" || !got.ans.Approved {
		t.Errorf("answer = %+v", got)
	}
	d.until(contains("got:use x"))
	if len(d.model().overlays) != 0 {
		t.Error("the dock must close for a finished run")
	}
}

func TestInputDefaultIsUsedForAnEmptyAnswer(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	d := startAsk(t, b, "ask-input")
	d.keys(kCtrlS) // the engine turns an empty answer into the step's default
	if got := <-b.answers; got.ans.Text != "" || !got.ans.Approved {
		t.Errorf("answer = %+v", got)
	}
}

func TestApproveStepApproveAndReject(t *testing.T) {
	for _, tc := range []struct {
		keys     []tea.KeyMsg
		approved bool
		text     string
	}{
		{[]tea.KeyMsg{runes("a")}, true, ""},
		{[]tea.KeyMsg{runes("r"), runes("needs tests"), kEnter}, false, "needs tests"},
		{[]tea.KeyMsg{runes("r"), runes("l1"), kAltEnter, runes("l2"), kCtrlS}, false, "l1\nl2"},
	} {
		b := newBackend(parse(t, wfAskApprove))
		d := startAsk(t, b, "ask-approve")
		if v := d.m.View(); !strings.Contains(v, "[a]pprove") || !strings.Contains(v, "[r]eject with feedback") {
			t.Errorf("buttons missing:\n%s", v)
		}
		d.keys(kEnter) // no magic: enter does not approve
		d.keys(runes("y"))
		select {
		case got := <-b.answers:
			t.Fatalf("answered without a decision: %+v", got)
		default:
		}
		d.keys(tc.keys...)
		got := <-b.answers
		if got.ans.Approved != tc.approved || got.ans.Text != tc.text {
			t.Errorf("keys %v: answer = %+v", tc.keys, got)
		}
		d.until(contains("got:" + strings.Split(tc.text, "\n")[0]))
	}
}

func TestRejectCanBeCancelledWithEsc(t *testing.T) {
	b := newBackend(parse(t, wfAskApprove))
	d := startAsk(t, b, "ask-approve")
	d.keys(runes("r"))
	if v := d.m.View(); !strings.Contains(v, "feedback") {
		t.Fatalf("view:\n%s", v)
	}
	d.keys(kEsc) // back to the buttons, the dock stays
	if v := d.m.View(); !strings.Contains(v, "[a]pprove") {
		t.Errorf("view:\n%s", v)
	}
}

func TestAnswerErrorAndNoDoubleSend(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	b.answerErr = errors.New("disk full")
	d := startAsk(t, b, "ask-input")
	d.typ("x")
	d.keys(kEnter)
	if v := d.m.View(); !strings.Contains(v, "disk full") || !strings.Contains(v, "answer:") {
		t.Errorf("error must be shown and the dock kept:\n%s", v)
	}
	b.answerErr = nil
	d.keys(kEnter)
	d.keys(kCtrlS) // the engine has not moved on yet: no second answer
	d.typ("a")
	d.keys(kEnter)
	if got := <-b.answers; got.ans.Text != "x" {
		t.Errorf("answer = %+v", got)
	}
	d.until(contains("got:x"))
	select {
	case extra := <-b.answers:
		t.Errorf("second answer sent: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWaitingRunKeepsNavigationAndCancel(t *testing.T) {
	b := newBackend(parse(t, wfAskInput, wfPlain))
	d := startAsk(t, b, "ask-input")
	d.keys(kEsc)
	d.start("plain") // starting works while another run waits
	d.untilRun("plain-2")
	if d.model().runs[0].run.Workflow != "plain" {
		t.Fatal("the new run must be selected")
	}
	if v := d.m.View(); !strings.Contains(v, "1 run needs answer") {
		t.Errorf("status bar must flag the waiting run:\n%s", v)
	}
	d.typ("]") // jumps to the waiting run and opens its dock
	if m := d.model(); m.selected().run.Workflow != "ask-input" || m.top() == nil {
		t.Fatalf("] must select the waiting run and open the dock: sel %d", m.sel)
	}
	d.keys(kEsc)
	d.typ("x") // cancel the waiting run, with confirmation
	d.typ("y")
	d.until(contains("stopped"))
	// a finished stored run never offers an answer box
	b2 := newBackend(nil)
	b2.past = []store.Run{{ID: "old", Workflow: "x", Status: store.Failed, Steps: []store.StepResult{{ID: "gate", Status: store.Waiting, Kind: "input", Question: "q"}}}}
	d2 := newDriver(t, b2)
	d2.keys(kEsc)
	if v := d2.m.View(); strings.Contains(v, "answer:") || len(d2.model().overlays) != 0 {
		t.Errorf("past run must not offer an answer box:\n%s", v)
	}
	// a stored run that still runs (another process) offers its gate at once,
	// without waiting for a refresh; once its heartbeat is gone it does not
	b3 := newBackend(nil)
	live := store.Run{ID: "ext", Workflow: "x", Status: store.Running, Steps: []store.StepResult{{ID: "gate", Status: store.Waiting, Kind: "input", Question: "q"}}}
	b3.past = []store.Run{live}
	d3 := newDriver(t, b3)
	d3.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	if v := d3.m.View(); !strings.Contains(v, "answer:") || len(d3.model().overlays) != 1 {
		t.Errorf("running stored run must offer its gate:\n%s", v)
	}
	live.Stale = true
	b4 := newBackend(nil)
	b4.past = []store.Run{live}
	d4 := newDriver(t, b4)
	d4.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	if len(d4.model().overlays) != 0 || strings.Contains(d4.m.View(), "answer:") {
		t.Error("stale stored run must not offer its gate")
	}
}

func TestWaitingLayoutFitsSmallTerminals(t *testing.T) {
	for _, name := range []string{"ask-approve", "ask-input"} {
		b := newBackend(parse(t, wfAskApprove, wfAskInput))
		d := startAsk(t, b, name)
		for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 8}, {120, 40}} {
			d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			lines := strings.Split(d.m.View(), "\n")
			if len(lines) != max(size[1], 8) {
				t.Errorf("%s %v: %d lines", name, size, len(lines))
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > max(size[0], 20) {
					t.Errorf("%s %v: line too wide (%d): %q", name, size, ansi.StringWidth(l), l)
				}
			}
		}
	}
}
