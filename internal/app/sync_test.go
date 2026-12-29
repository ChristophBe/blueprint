package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/engine"
	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/ui"
)

// settle runs the commands of the model (batches fan out) and feeds their
// messages back, once: it is how a refresh of the TUI's store is driven.
func settle(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = settle(t, m, c)
		}
		return m
	}
	m, _ = m.Update(msg)
	return m
}

// typeText types s and presses enter. The commands of the final key (the
// answer may be sent by one) are run, so an asynchronous answer still arrives.
func typeText(t *testing.T, m tea.Model, s string) tea.Model {
	t.Helper()
	for _, r := range s {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	var cmd tea.Cmd
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return settleBounded(t, m, cmd)
}

// settleBounded is settle that fails instead of hanging when a command blocks.
func settleBounded(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	out := make(chan tea.Model, 1)
	go func() { out <- settle(t, m, cmd) }()
	select {
	case m = <-out:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("a command of the TUI did not finish")
		return m
	}
}

// A TUI on the same dir (another process) sees the run another App executes,
// shows its gate while it waits, and its answer lets that run go on.
func TestTUIOnOtherAppSeesAndAnswersRun(t *testing.T) {
	a := gateProject(t)
	other := App{Dir: a.Dir, Poll: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	type result struct {
		run store.Run
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := a.Run(ctx, "gated", nil, nil)
		done <- result{r, err}
	}()

	t.Cleanup(ui.SetRefreshInterval(time.Millisecond))
	m, err := ui.New(other)
	must(t, err)
	var model tea.Model = m
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	p := waitPending(t, other, "ask")

	// the first reload of the session finds the run started elsewhere
	model = settleBounded(t, model, model.Init())
	v := model.View()
	if !strings.Contains(v, "started elsewhere") || !strings.Contains(v, "answer:") || !strings.Contains(v, "Name?") {
		t.Fatalf("TUI does not show the foreign run and its gate:\n%s", v)
	}
	model = typeText(t, model, "Ada")
	waitPending(t, other, "ok")
	model = settleBounded(t, model, model.Init())
	if v := model.View(); !strings.Contains(v, "Go ahead with Ada?") {
		t.Fatalf("TUI does not show the next gate:\n%s", v)
	}
	must(t, other.Answer(p.RunID, "ok", store.Answer{Text: "fine", Approved: true}))

	select {
	case r := <-done:
		must(t, r.err)
		if r.run.Status != store.Success {
			t.Fatalf("run = %+v", r.run)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish")
	}
	runs, err := other.Runs()
	must(t, err)
	found := false
	for _, r := range runs {
		if r.ID == p.RunID {
			found = true
			if r.Status != store.Success || r.Stale {
				t.Errorf("stored run = %+v", r)
			}
		}
	}
	if !found {
		t.Errorf("run %s missing from the store", p.RunID)
	}
}

// A run that waits at a gate writes no state; only its heartbeat keeps it
// alive. With an old run.json it must still be live for other processes, the
// TUI included, and answerable.
func TestWaitingRunStaysLiveByHeartbeatOnly(t *testing.T) {
	old := engine.HeartbeatEvery
	engine.HeartbeatEvery = 5 * time.Millisecond
	t.Cleanup(func() { engine.HeartbeatEvery = old })
	t.Cleanup(ui.SetRefreshInterval(time.Millisecond))

	a := gateProject(t)
	other := App{Dir: a.Dir, Poll: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = a.Run(ctx, "gated", nil, nil) }()
	t.Cleanup(func() { cancel(); <-done })

	p := waitPending(t, other, "ask")
	aged := time.Now().Add(-10 * store.StaleAfter)
	must(t, os.Chtimes(filepath.Join(other.store().Dir(p.RunID), "run.json"), aged, aged))

	deadline := time.Now().Add(3 * time.Second)
	for {
		r, err := other.Get(p.RunID)
		must(t, err)
		if !r.Stale {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run with an old run.json but a heartbeat is stale")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m, err := ui.New(other)
	must(t, err)
	var model tea.Model = m
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	model = settleBounded(t, model, model.Init())
	if v := model.View(); !strings.Contains(v, "answer:") {
		t.Fatalf("TUI does not offer the answer of a heartbeating run:\n%s", v)
	}
}

// A second answer to a gate that was already answered is rejected once the run
// moved on.
func TestSecondAnswerToTheSameGateIsRejected(t *testing.T) {
	a := gateProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = a.Run(ctx, "gated", nil, nil) }()
	t.Cleanup(func() { cancel(); <-done })

	p := waitPending(t, a, "ask")
	must(t, a.Answer(p.RunID, "ask", store.Answer{Text: "first", Approved: true}))
	waitPending(t, a, "ok")
	if err := a.Answer(p.RunID, "ask", store.Answer{Text: "second", Approved: true}); err == nil {
		t.Error("second answer to an answered gate was accepted")
	}
	r, err := a.Get(p.RunID)
	must(t, err)
	if st, _ := r.Step("ask"); st.Output != "first" {
		t.Errorf("answer of the gate = %q, want the first", st.Output)
	}
}
