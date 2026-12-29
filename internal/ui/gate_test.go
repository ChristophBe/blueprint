package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
)

// twoGates is a model with two live runs that both wait: "second" (selected,
// newest) and "first".
func twoGates(t *testing.T) (tea.Model, *fakeBackend) {
	t.Helper()
	m, _ := liveModel(t, store.Run{ID: "r1", Workflow: "first", Status: store.Running, Steps: []store.StepResult{
		{ID: "ga", Status: store.Waiting, Kind: "input", Question: "first question?"}}})
	b := newBackend(nil)
	m.backend = b
	m.runs = append([]*runView{{key: 2, live: true, run: store.Run{ID: "r2", Workflow: "second", Status: store.Running, Steps: []store.StepResult{
		{ID: "gb", Status: store.Waiting, Kind: "approve", Question: "second question?"}}}}}, m.runs...)
	return open(m), b
}

// nextAnswer is the next answer the backend got; it fails instead of hanging.
func nextAnswer(t *testing.T, b *fakeBackend) answerCall {
	t.Helper()
	select {
	case a := <-b.answers:
		return a
	case <-time.After(3 * time.Second):
		t.Fatal("no answer reached the backend")
	}
	return answerCall{}
}

func TestTwoGatesAreAnsweredInTheirOwnRun(t *testing.T) {
	tm, b := twoGates(t)
	v := tm.View()
	for _, want := range []string{"second question?", "1 of 2 waiting", "2 runs need answer", "[a]pprove"} {
		if !strings.Contains(v, want) {
			t.Errorf("dock lacks %q:\n%s", want, v)
		}
	}
	tm, _ = tm.Update(runes("]")) // approve gates accept ] directly
	if v := tm.View(); !strings.Contains(v, "first question?") || !strings.Contains(v, "2 of 2 waiting") {
		t.Fatalf("] must open the other gate:\n%s", v)
	}
	// in a text gate `]` is typed, so alt+] is what jumps
	tm, _ = tm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]"), Alt: true})
	if v := tm.View(); !strings.Contains(v, "second question?") {
		t.Fatalf("alt+] must jump from a text gate:\n%s", v)
	}
	tm, _ = tm.Update(runes("a"))
	if got := nextAnswer(t, b); got.run != "r2" || got.step != "gb" || !got.ans.Approved {
		t.Errorf("answer = %+v", got)
	}
	// the answered run no longer counts and the dock is closed
	v = tm.View()
	if strings.Contains(v, "[a]pprove") || !strings.Contains(v, "1 run needs answer") {
		t.Errorf("view:\n%s", v)
	}
	// ] on the panes jumps to the run that still waits and opens its dock
	tm, _ = tm.Update(runes("]"))
	if v := tm.View(); !strings.Contains(v, "first question?") {
		t.Errorf("view:\n%s", v)
	}
	tm, _ = tm.Update(runes("ok"))
	_, _ = tm.Update(kCtrlS)
	got := nextAnswer(t, b)
	if got.run != "r1" || got.step != "ga" || got.ans.Text != "ok" {
		t.Errorf("answer = %+v", got)
	}
}

func TestDismissedGateStaysClosedUntilReopenedOrNewQuestion(t *testing.T) {
	m, rv := liveModel(t, gateRun("a", "A?", store.Waiting))
	tm := tea.Model(open(m))
	tm, _ = tm.Update(kEsc)
	v := tm.View()
	if strings.Contains(v, "answer:") || !strings.Contains(v, "press a") {
		t.Fatalf("esc must close the dock:\n%s", v)
	}
	// more snapshots of the same question do not reopen it
	tm, _ = tm.Update(runMsg{key: 1, run: gateRun("a", "A?", store.Waiting)})
	if strings.Contains(tm.View(), "answer:") {
		t.Error("same question reopened the dock")
	}
	// a new question does
	tm, _ = tm.Update(runMsg{key: 1, run: gateRun("b", "B?", store.Waiting)})
	if v := tm.View(); !strings.Contains(v, "B?") || !strings.Contains(v, "answer:") {
		t.Errorf("new question must open the dock:\n%s", v)
	}
	tm, _ = tm.Update(kEsc)
	tm, _ = tm.Update(runes("a"))
	if !strings.Contains(tm.View(), "answer:") || rv.dismissed != "" {
		t.Error("a must reopen the dock")
	}
}

func TestLongQuestionScrolls(t *testing.T) {
	var q []string
	for i := 0; i < 60; i++ {
		q = append(q, "plan line "+strings.Repeat("x", i%7)+" "+string(rune('A'+i%26)))
	}
	m, _ := liveModel(t, gateRun("a", strings.Join(q, "\n"), store.Waiting))
	m.width, m.height = 80, 24
	tm := tea.Model(open(m))
	if v := tm.View(); !strings.Contains(v, "plan line") || !strings.Contains(v, "pgup/pgdn scroll") {
		t.Fatalf("view:\n%s", v)
	}
	g := tm.(Model).top().(*gateOverlay)
	before := g.q.YOffset
	tm, _ = tm.Update(kPgDown)
	if g.q.YOffset <= before {
		t.Errorf("pgdn did not scroll: %d", g.q.YOffset)
	}
	page := g.q.YOffset
	tm, _ = tm.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	if g.q.YOffset != page-3 { // one wheel step is 3 lines
		t.Errorf("wheel up: YOffset = %d, want %d", g.q.YOffset, page-3)
	}
	tm, _ = tm.Update(runes("typed")) // the answer box still takes text
	if !strings.Contains(tm.View(), "typed") {
		t.Error("typing must reach the answer box")
	}
}

func TestQuitConfirmationOverGateDockReturnsToDock(t *testing.T) {
	tm, _ := twoGates(t)
	// ctrl+c in the dock asks to quit
	tm, _ = tm.Update(kCtrlC)
	if v := tm.View(); !strings.Contains(v, "Quit blueprint?") {
		t.Fatalf("view:\n%s", v)
	}
	tm, _ = tm.Update(runes("n"))
	// the dock comes back for the selected run
	if v := tm.View(); !strings.Contains(v, "second question?") {
		t.Errorf("view:\n%s", v)
	}
}
