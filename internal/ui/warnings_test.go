package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestWarningsAreShownInTheMainPane(t *testing.T) {
	base := fixClock(t)
	run := runningRun(base)
	run.Warnings = []string{"run_name: boom\x1b[31m", "two", "three", "four", "five"}
	run = run.Normalize() // the UI shows texts as loaded; the store sanitizes them
	m, _ := liveModel(t, run)
	lines := m.mainPane(60, 20)
	v := strings.Join(lines, "\n")
	for _, s := range []string{"! run_name: boom", "! two", "! three", "2 more warnings"} {
		if !strings.Contains(v, s) {
			t.Errorf("pane lacks %q:\n%s", s, v)
		}
	}
	if strings.Contains(v, "four") || strings.Contains(v, "\x1b[31m") {
		t.Errorf("pane shows too much:\n%q", v)
	}
}

// A long description is clipped; the iteration count and the duration stay visible.
func TestLongDescriptionKeepsLoopCountAndDuration(t *testing.T) {
	base := fixClock(t)
	run := runningRun(base)
	run.Steps[1].Description = strings.Repeat("long description ", 12)
	run.Steps[1].Max = 3
	m, _ := liveModel(t, run)
	for _, w := range []int{30, 50, 80} {
		var line string
		for _, l := range m.mainPane(w, 20) {
			if strings.Contains(ansi.Strip(l), "implement") {
				line = ansi.Strip(l)
			}
		}
		if !strings.Contains(line, "↻ 0/3") || !strings.Contains(line, "3s") {
			t.Errorf("w=%d: line = %q", w, line)
		}
		if got := ansi.StringWidth(line); got > w {
			t.Errorf("w=%d: line is %d cells wide", w, got)
		}
	}
}

func TestLongNameKeepsHeaderStatusAndNarrowSidebar(t *testing.T) {
	base := fixClock(t)
	run := runningRun(base)
	run.Name = strings.Repeat("very long name ", 20)
	m, _ := liveModel(t, run)
	head := ansi.Strip(m.mainPane(50, 20)[0])
	if !strings.Contains(head, "r1") || ansi.StringWidth(head) > 50 {
		t.Errorf("header = %q (%d cells)", head, ansi.StringWidth(head))
	}
	for _, w := range []int{6, 8} { // View never gives the sidebar less than 6 cells
		for _, l := range m.sidebar(w, 10)[1:] { // [0] is the heading
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("sidebar w=%d: %q is %d cells", w, l, got)
			}
		}
	}
	m.width, m.height = 20, 10 // smallest supported terminal
	for i, l := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(l) > 20 {
			t.Errorf("view line %d is %d cells", i, ansi.StringWidth(l))
		}
	}
}
