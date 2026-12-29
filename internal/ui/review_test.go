package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestEnterDoesNotConfirmQuit(t *testing.T) {
	m, _ := liveModel(t, runningRun(now()))
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	tm, _ = tm.Update(runes("q"))
	if !strings.Contains(tm.View(), "Quit") {
		t.Fatalf("no quit confirmation:\n%s", tm.View())
	}
	tm, cmd := tm.Update(kEnter)
	if cmd != nil || !strings.Contains(tm.View(), "Quit") {
		t.Fatalf("enter must not confirm:\n%s", tm.View())
	}
}

func TestRejectNeedsFeedback(t *testing.T) {
	tm, b := twoGates(t)
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	tm, _ = tm.Update(runes("r"))
	tm, _ = tm.Update(kEnter)
	if v := tm.View(); !strings.Contains(v, "say what needs to change") {
		t.Fatalf("empty feedback must be refused:\n%s", v)
	}
	_ = b
}

func TestGateFitsShortTerminals(t *testing.T) {
	for _, h := range []int{8, 10, 14} {
		tm, _ := twoGates(t)
		tm, _ = tm.Update(tea.WindowSizeMsg{Width: 60, Height: h})
		if n := len(strings.Split(tm.View(), "\n")); n != h {
			t.Errorf("height %d: view has %d lines", h, n)
		}
		tm, _ = tm.Update(runes("]"))
		tm, _ = tm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]"), Alt: true})
		if n := len(strings.Split(tm.View(), "\n")); n != h {
			t.Errorf("height %d (input gate): view has %d lines", h, n)
		}
	}
}

func TestFilterFollowsRunUpdates(t *testing.T) {
	m, rv := liveModel(t, runningRun(now()))
	m.runs = append(m.runs, &runView{key: 5, run: store.Run{ID: "old", Workflow: "x", Status: store.Success}})
	m.statusFilter = 1 // running
	m.fixSel()
	if m.selected() != rv {
		t.Fatal("running run must be selected")
	}
	fin := rv.run
	fin.Status = store.Success
	nm, _ := m.update(runMsg{key: rv.key, run: fin})
	// nothing is running any more: the filter shows no run
	if nm.selected() != nil || !strings.Contains(nm.View(), "no run matches") {
		t.Errorf("want the no-match state:\n%s", nm.View())
	}
}

func TestCollapseKeepsCursorAndFollow(t *testing.T) {
	m, rv := liveModel(t, runningRun(now()))
	rv.cursor = 99
	rv.clampCursor()
	if rv.cursor != len(rv.rows())-1 {
		t.Errorf("cursor = %d", rv.cursor)
	}
	rv.collapsed = map[string]bool{rv.rows()[0].Path: true}
	if i := rv.activeVisible(); i < 0 || i >= len(rv.rows()) {
		t.Errorf("activeVisible = %d of %d rows", i, len(rv.rows()))
	}
	_ = m
}
