package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
)

// fixClock freezes the clock of elapsed times and returns the frozen time.
func fixClock(t *testing.T) time.Time {
	t.Helper()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	old := now
	now = func() time.Time { return base }
	t.Cleanup(func() { now = old })
	return base
}

func liveModel(t *testing.T, run store.Run) (Model, *runView) {
	t.Helper()
	m, err := New(newBackend(nil))
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan store.Run)
	close(ch) // waitRun then answers at once instead of blocking
	rv := &runView{key: 1, events: ch, live: true, follow: true, run: run}
	m.runs = []*runView{rv}
	m.nextKey = 2
	return m, rv
}

func runningRun(base time.Time) store.Run {
	return store.Run{ID: "r1", Workflow: "develop", Status: store.Running, Started: base.Add(-5 * time.Second),
		Steps: []store.StepResult{
			{ID: "plan", Status: store.Success},
			{ID: "implement", Status: store.Running, Started: base.Add(-3 * time.Second), Output: "compiling…\n"},
			{ID: "test", Status: store.Pending},
		}}
}

func TestStreamingUpdateFollowsRunningStepAndSetsTitle(t *testing.T) {
	base := fixClock(t)
	m, _ := liveModel(t, runningRun(base))
	next, cmd := m.Update(runMsg{key: 1, run: runningRun(base)})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("expected cmds")
	}
	if m.runs[0].cursor != 1 {
		t.Errorf("cursor = %d, want the running step", m.runs[0].cursor)
	}
	if want := "● blueprint · develop · implement"; m.title != want {
		t.Errorf("title = %q, want %q", m.title, want)
	}
	v := m.View()
	for _, s := range []string{"now: implement", "1/3 steps", "compiling…", "3s", "5s"} {
		if !strings.Contains(v, s) {
			t.Errorf("view lacks %q:\n%s", s, v)
		}
	}
	// the same title is not sent again
	_, cmd = m.Update(runMsg{key: 1, run: runningRun(base)})
	if _, isBatch := cmd().(tea.BatchMsg); isBatch {
		t.Error("unchanged title was sent again")
	}
}

func TestTitleForWaitingAndFinished(t *testing.T) {
	m, rv := liveModel(t, store.Run{Workflow: "w", Status: store.Running,
		Steps: []store.StepResult{{ID: "ok?", Status: store.Waiting, Kind: "approve", Question: "go?"}}})
	if got := m.windowTitle(); !strings.HasPrefix(got, "? blueprint · w · waiting") {
		t.Errorf("waiting title = %q", got)
	}
	rv.live, rv.run.Status = false, store.Success
	if got := m.windowTitle(); got != "✓ blueprint · w" {
		t.Errorf("success title = %q", got)
	}
	rv.run.Status = store.Failed
	if got := m.windowTitle(); got != "✗ blueprint · w" {
		t.Errorf("failed title = %q", got)
	}
	m.runs = nil
	if got := m.windowTitle(); got != "blueprint" {
		t.Errorf("idle title = %q", got)
	}
}

func TestTitleIsSanitizedAndCapped(t *testing.T) {
	evil := "a\x1b]0;pwned\x07b\nc\u2028d" + strings.Repeat("x", 200)
	m, _ := liveModel(t, store.Run{Workflow: evil, Status: store.Running,
		Steps: []store.StepResult{{ID: "s\x1b[2Jid\r", Status: store.Running}}})
	got := m.windowTitle()
	for _, r := range got {
		if r < 0x20 || r == 0x7f || r == '\u2028' {
			t.Fatalf("control character %q in title %q", r, got)
		}
	}
	if len([]rune(got)) > 2*maxTitlePart+40 || !strings.Contains(got, "…") {
		t.Errorf("title not capped: %d runes: %q", len([]rune(got)), got)
	}
	if !strings.HasSuffix(got, "· s[2Jid") {
		t.Errorf("step id = %q", got)
	}
}

func TestBackgroundWaitingRunShowsInTitleAndStoredRunsDoNotSpin(t *testing.T) {
	m, rv := liveModel(t, store.Run{Workflow: "bg", Status: store.Running, Steps: []store.StepResult{
		{ID: "ask", Status: store.Waiting, Kind: "input", Question: "q?"}}})
	other := &runView{key: 99, run: store.Run{Workflow: "old", Status: store.Running}}
	m.runs = append([]*runView{other}, m.runs...)
	m.sel = 0 // the stored run is selected, the live one waits in the background
	if got := m.windowTitle(); !strings.Contains(got, "waiting for answer (ask)") || !strings.HasPrefix(got, "? ") {
		t.Errorf("title = %q", got)
	}
	rv.live = false
	if got := m.windowTitle(); got != baseTitle {
		t.Errorf("title = %q", got)
	}
	if a, b := statusIcon(store.Running, -1), frameOf(false, 3); a != "●" || b != -1 {
		t.Errorf("static icon = %q, frame = %d", a, b)
	}
}

func TestNowLineCountsTopLevelStepsOnly(t *testing.T) {
	m, rv := liveModel(t, store.Run{})
	rv.run = store.Run{Steps: []store.StepResult{
		{ID: "a", Status: store.Success},
		{ID: "l", Status: store.Running, Max: 3, Iterations: []store.Iteration{
			{Index: 1, Steps: []store.StepResult{{ID: "c", Status: store.Success}}},
			{Index: 2, Steps: []store.StepResult{{ID: "c", Status: store.Running}}},
		}},
	}}
	if got := m.nowLine(rv, rv.run.Rows()); !strings.Contains(got, "1/2 steps") {
		t.Errorf("now line = %q", got)
	}
}

func TestPushAndRestoreTitleWriteTheTitleStackSequences(t *testing.T) {
	var b bytes.Buffer
	PushTitle(&b)
	RestoreTitle(&b)
	if b.String() != "\x1b[22;0t\x1b[23;0t" {
		t.Errorf("sequences = %q", b.String())
	}
}

func TestInitSetsTitle(t *testing.T) {
	m, _ := liveModel(t, store.Run{})
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init returned no command")
	}
}

func TestTickAdvancesSpinnerOnlyWhileLive(t *testing.T) {
	base := fixClock(t)
	m, rv := liveModel(t, runningRun(base))
	m.ticking = true
	next, cmd := m.Update(tickMsg{})
	m = next.(Model)
	if m.frame != 1 || cmd == nil {
		t.Fatalf("frame = %d, cmd nil = %v", m.frame, cmd == nil)
	}
	rv.live = false
	next, cmd = m.Update(tickMsg{})
	m = next.(Model)
	if m.frame != 1 || m.ticking || hasTick(cmd) {
		t.Errorf("frame = %d ticking = %v after the run ended", m.frame, m.ticking)
	}
}

// hasTick reports whether running cmd (or a command of its batch) yields the
// next tick. Commands that block for longer than the tick interval are ignored.
func hasTick(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	res := make(chan tea.Msg, 1)
	go func() { res <- cmd() }()
	select {
	case msg := <-res:
		if _, ok := msg.(tickMsg); ok {
			return true
		}
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				if hasTick(c) {
					return true
				}
			}
		}
	case <-time.After(3 * tickInterval):
	}
	return false
}

// cmdSize is how many commands cmd stands for: the size of a batch, else 1.
func cmdSize(cmd tea.Cmd) int {
	if b, ok := cmd().(tea.BatchMsg); ok {
		return len(b)
	}
	return 1
}

func startRun(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	cmd := m.startRun(startReq{workflow: "w", params: map[string]string{}})
	nm := m
	t.Cleanup(func() {
		for _, rv := range nm.runs {
			rv.stop()
		}
	})
	return nm, cmd
}

func TestStartSchedulesTicksOnlyOnce(t *testing.T) {
	m, err := New(newBackend(nil))
	if err != nil {
		t.Fatal(err)
	}
	m, cmd := startRun(t, m)
	if !m.ticking || cmdSize(cmd) != 2 { // waiting for the run + the tick
		t.Fatalf("first start: ticking = %v, cmds = %d", m.ticking, cmdSize(cmd))
	}
	m, cmd = startRun(t, m)
	if !m.ticking || cmdSize(cmd) != 1 {
		t.Errorf("second start: ticking = %v, cmds = %d, want no second tick chain", m.ticking, cmdSize(cmd))
	}
}

func TestRunEndingAndStartingAgainKeepsOneTickChain(t *testing.T) {
	m, err := New(newBackend(nil))
	if err != nil {
		t.Fatal(err)
	}
	m, _ = startRun(t, m)
	key := m.runs[0].key

	// the new run starts before the pending tick arrives: that tick is the chain
	next, _ := m.Update(doneMsg{key: key})
	m = next.(Model)
	m, cmd := startRun(t, m)
	if cmdSize(cmd) != 1 {
		t.Errorf("start while a tick is pending scheduled another chain")
	}
	next, cmd = m.Update(tickMsg{})
	m = next.(Model)
	if !m.ticking || !hasTick(cmd) {
		t.Errorf("chain broken: ticking = %v", m.ticking)
	}

	// the tick arrives while nothing runs, then a run starts: a new chain begins
	next, _ = m.Update(doneMsg{key: m.runs[0].key})
	m = next.(Model)
	next, cmd = m.Update(tickMsg{})
	m = next.(Model)
	if m.ticking || hasTick(cmd) {
		t.Fatalf("tick without live runs: ticking = %v", m.ticking)
	}
	m, cmd = startRun(t, m)
	if !m.ticking || cmdSize(cmd) != 2 {
		t.Errorf("restart: ticking = %v, cmds = %d", m.ticking, cmdSize(cmd))
	}
}

func TestFollowStopsWhenCursorLeavesAndResumesOnReturn(t *testing.T) {
	base := fixClock(t)
	m, rv := liveModel(t, runningRun(base))
	m.focus = focusSteps // j/k act in the focused pane
	update := func(msg tea.Msg) {
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	key := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

	update(runMsg{key: 1, run: runningRun(base)})
	if rv.cursor != 1 || !rv.follow {
		t.Fatalf("cursor = %d follow = %v", rv.cursor, rv.follow)
	}
	update(key("k")) // away from the running step
	if rv.cursor != 0 || rv.follow {
		t.Fatalf("after moving away: cursor = %d follow = %v", rv.cursor, rv.follow)
	}
	update(runMsg{key: 1, run: runningRun(base)})
	if rv.cursor != 0 {
		t.Errorf("cursor was pulled back to %d while not following", rv.cursor)
	}
	update(key("j")) // back on the running step
	if rv.cursor != 1 || !rv.follow {
		t.Errorf("after returning: cursor = %d follow = %v", rv.cursor, rv.follow)
	}
}

func TestProgressViewKeepsSizeAndContent(t *testing.T) {
	base := fixClock(t)
	m, _ := liveModel(t, runningRun(base))
	for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 8}} {
		m.width, m.height = size[0], size[1]
		lines := strings.Split(m.View(), "\n")
		if len(lines) != max(size[1], 8) {
			t.Errorf("%v: %d lines", size, len(lines))
		}
	}
	// room for everything: header, now line, all steps and the output
	m.width, m.height = 100, 24
	m.runs[0].cursor = 1 // the running step, whose output is shown
	v := m.View()
	for _, want := range []string{"develop", "now: implement", "plan", "implement", "test", "compiling…"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	// stored (not live) runs have no now line and no blank line in its place
	m.runs[0].live = false
	m.runs[0].run.Status = store.Success
	pane := m.stepsPane(60, 20)
	if strings.Contains(strings.Join(pane, "\n"), "now:") || len(pane) < 3 || pane[1] != "" {
		t.Errorf("stored run pane = %q", pane)
	}
}

func TestCallStepShowsChildRun(t *testing.T) {
	base := fixClock(t)
	run := store.Run{ID: "r1", Workflow: "caller", Status: store.Running, Started: base,
		Steps: []store.StepResult{
			{ID: "build", Status: store.Running, Started: base, Call: "child-42", CallWorkflow: "callee", Output: "building"},
		}}
	m, _ := liveModel(t, run)
	m.width, m.height = 100, 24
	v := m.View()
	for _, want := range []string{"→ callee child-42", "(run child-42)", "building"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
}

func callGateRun(base time.Time) store.Run {
	return store.Run{ID: "r1", Workflow: "caller", Status: store.Running, Started: base,
		Steps: []store.StepResult{
			{ID: "build", Status: store.Running, Started: base, Call: "child-42", CallWorkflow: "callee", CallWaiting: "ask: Name?",
				CallGate: &store.Gate{Run: "child-42", Step: "ask", Kind: "input", Question: "Name?"}},
		}}
}

func TestCallStepShowsChildGate(t *testing.T) {
	m, _ := liveModel(t, callGateRun(fixClock(t)))
	m.width, m.height = 120, 24
	v := strings.Join(m.stepsPane(100, 20), "\n") // before the dock opened
	for _, want := range []string{"⏸ waiting in child-42 (ask: Name?)", "press a"} {
		if !strings.Contains(v, want) {
			t.Errorf("steps pane lacks %q:\n%s", want, v)
		}
	}
	v = open(m).View()
	for _, want := range []string{"Name?", "answer:", "1 of 1 waiting", "step ask"} {
		if !strings.Contains(v, want) {
			t.Errorf("dock lacks %q:\n%s", want, v)
		}
	}
}

func TestChildGateIsAnsweredOnTheChildRun(t *testing.T) {
	m, _ := liveModel(t, callGateRun(fixClock(t)))
	b := newBackend(nil)
	m.backend = b
	m.width, m.height = 120, 24
	var tm tea.Model = open(m)
	for _, k := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("Ada")}, {Type: tea.KeyEnter}} {
		tm, _ = tm.Update(k)
	}
	got := <-b.answers
	if got.run != "child-42" || got.step != "ask" || got.ans.Text != "Ada" || !got.ans.Approved {
		t.Errorf("answer = %+v", got)
	}
}

func TestElapsed(t *testing.T) {
	base := fixClock(t)
	if got := elapsed(base.Add(-65 * time.Second)); got != "1m05s" {
		t.Errorf("elapsed = %q", got)
	}
	if got := elapsed(base.Add(time.Second)); got != "0s" { // clock skew never goes negative
		t.Errorf("elapsed = %q", got)
	}
}
