package app

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/ui"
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

func typeText(m tea.Model, s string) tea.Model {
	for _, r := range s {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return m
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

	m, err := ui.New(other)
	must(t, err)
	var model tea.Model = m
	model, _ = model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	p := waitPending(t, other, "ask")

	// the first reload of the session finds the run started elsewhere
	model = settle(t, model, model.Init())
	v := model.View()
	if !strings.Contains(v, "started elsewhere") || !strings.Contains(v, "answer:") || !strings.Contains(v, "Name?") {
		t.Fatalf("TUI does not show the foreign run and its gate:\n%s", v)
	}
	model = typeText(model, "Ada")
	waitPending(t, other, "ok")
	model = settle(t, model, model.Init())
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
