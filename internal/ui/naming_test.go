package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestLongRunNameKeepsElapsedTimeInSidebar(t *testing.T) {
	base := fixClock(t)
	run := runningRun(base)
	run.Name = strings.Repeat("very long name ", 20)
	m, _ := liveModel(t, run)
	lines := m.sidebar(30, 10)
	if len(lines) < 1 || !strings.Contains(lines[0], "5s") || !strings.Contains(lines[0], "…") {
		t.Errorf("sidebar line = %q", lines)
	}
	if w := ansi.StringWidth(lines[0]); w > 30 {
		t.Errorf("line is %d cells wide", w)
	}
}

func TestNameAndDescriptionAreShown(t *testing.T) {
	base := fixClock(t)
	run := runningRun(base)
	run.Name = "issue 42"
	run.Steps[1].Description = "build\x1b[31m it\nnow"
	run = run.Normalize() // the UI shows texts as loaded; the store sanitizes them
	m, _ := liveModel(t, run)
	if want := "● blueprint · develop: issue 42 · implement"; m.windowTitle() != want {
		t.Errorf("title = %q, want %q", m.windowTitle(), want)
	}
	v := m.View()
	for _, s := range []string{"develop: issue 42", "develop issue 42", "build it now"} {
		if !strings.Contains(v, s) {
			t.Errorf("view lacks %q:\n%s", s, v)
		}
	}
	m.runs[0].run.Steps[1].Status = store.Waiting
	m.runs[0].run.Steps[1].Kind = "input"
	if got := m.windowTitle(); !strings.HasPrefix(got, "? blueprint · develop: issue 42 · waiting") {
		t.Errorf("waiting title = %q", got)
	}
}
