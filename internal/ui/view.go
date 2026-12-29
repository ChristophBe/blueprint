package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

// Colours are never the only carrier of meaning: statuses have an icon and a
// word, the focused pane has a ▶ marker. lipgloss drops the colours when
// NO_COLOR is set.
var (
	titleStyle = lipgloss.NewStyle().Bold(true)
	focusStyle = lipgloss.NewStyle().Bold(true).Reverse(true)
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	dimStyle   = lipgloss.NewStyle().Faint(true)
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

const (
	minWidth, minHeight = 20, 8
	wideWidth           = 100 // from here: runs | steps | output
	narrowWidth         = 60  // from here: runs | steps over output; below: one pane
	sidebarMax          = 28
	footerLines         = 2 // status bar and help bar
)

// maxShownWarnings is how many run warnings the steps pane shows.
const maxShownWarnings = 3

// geom is the size of the panes; heights include the pane's title line.
type geom struct {
	tier                int // 0 full-screen output, 1 one pane, 2 runs | detail, 3 three panes
	bodyH               int
	runsW, stepsW, outW int
	stepsH, outH        int
}

func (m Model) geom() geom {
	w, h := max(m.width, minWidth), max(m.height, minHeight)
	g := geom{bodyH: h - footerLines}
	switch {
	case m.full:
		g.tier, g.outW, g.outH = 0, w, g.bodyH
	case w >= wideWidth:
		g.tier = 3
		g.runsW = min(sidebarMax, w/4)
		rest := w - g.runsW - 2
		g.stepsW = rest / 2
		g.outW = rest - g.stepsW
		g.stepsH, g.outH = g.bodyH, g.bodyH
	case w >= narrowWidth:
		g.tier = 2
		g.runsW = min(24, w/4)
		g.stepsW = w - g.runsW - 1
		g.outW = g.stepsW
		g.stepsH = max(g.bodyH*2/5, min(g.bodyH-3, 5))
		g.outH = g.bodyH - g.stepsH
	default:
		g.tier = 1
		g.runsW, g.stepsW, g.outW = w, w, w
		g.stepsH, g.outH = g.bodyH, g.bodyH
	}
	return g
}

// View implements tea.Model. The result has exactly m.height lines of at most m.width cells.
func (m Model) View() string {
	m.syncOutput()
	w, h := max(m.width, minWidth), max(m.height, minHeight)
	bodyH := h - footerLines
	var body []string
	if o := m.top(); o != nil {
		body = o.view(m, w, bodyH)
	} else {
		body = m.panes(w, bodyH)
	}
	lines := make([]string, 0, h)
	for i := 0; i < bodyH; i++ {
		lines = append(lines, fit(at(body, i), w))
	}
	lines = append(lines, fit(m.statusLine(w), w), fit(m.helpLine(w), w))
	return strings.Join(lines, "\n")
}

// panes lays out the runs, steps and output panes for the width tier.
func (m Model) panes(w, h int) []string {
	g := m.geom()
	sep := dimStyle.Render("│")
	join := func(cols ...[]string) []string {
		out := make([]string, 0, h)
		widths := []int{g.runsW, g.stepsW, g.outW}
		if g.tier == 2 {
			widths = []int{g.runsW, g.stepsW}
		}
		for i := 0; i < h; i++ {
			var row []string
			for c, col := range cols {
				row = append(row, fit(at(col, i), widths[c]))
			}
			out = append(out, strings.Join(row, sep))
		}
		return out
	}
	switch g.tier {
	case 0:
		return m.outputPane(g.outW, g.outH)
	case 3:
		return join(m.runsPane(g.runsW, h), m.stepsBlock(g.stepsW, h), m.outputPane(g.outW, h))
	case 2:
		detail := append(m.stepsBlock(g.stepsW, g.stepsH), m.outputPane(g.outW, g.outH)...)
		return join(m.runsPane(g.runsW, h), detail)
	}
	switch m.focus {
	case focusSteps:
		return m.stepsBlock(w, h)
	case focusOutput:
		return m.outputPane(w, h)
	}
	return m.runsPane(w, h)
}

// paneTitle is the title line of a pane; the focused one is reversed and marked ▶.
func (m Model) paneTitle(label string, f focus, w int) string {
	if m.focus == f && !m.full {
		return focusStyle.Render(ansi.Truncate("▶ "+label+" ", max(w, 1), "…"))
	}
	return dimStyle.Render(ansi.Truncate("  "+label, max(w, 1), "…"))
}

func cursorLine(selected bool, text string) string {
	if selected {
		return selStyle.Render("> ") + text
	}
	return "  " + text
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// elapsed formats the time since t, e.g. "7s" or "2m05s".
func elapsed(t time.Time) string {
	d := max(now().Sub(t), 0).Truncate(time.Second)
	if d < time.Minute {
		return d.String()
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// frameOf is the spinner frame for a run: only live runs animate, a stored run
// that is left as "running" (e.g. after a crash) gets the static icon (-1).
func frameOf(live bool, frame int) int {
	if live {
		return frame
	}
	return -1
}

// statusIcon draws a status; a negative frame means no animation.
func statusIcon(s string, frame int) string {
	switch s {
	case store.Success:
		return okStyle.Render("✓")
	case store.Failed:
		return errStyle.Render("✗")
	case store.Running:
		if frame < 0 {
			return "●"
		}
		return selStyle.Render(spinnerFrames[frame%len(spinnerFrames)])
	case store.Waiting:
		return selStyle.Render("?")
	case store.Skipped:
		return dimStyle.Render("–")
	case store.Stopped:
		return dimStyle.Render("■")
	}
	return "○"
}

func statusText(s string) string {
	switch s {
	case store.Success:
		return okStyle.Render(s)
	case store.Failed:
		return errStyle.Render(s)
	}
	return dimStyle.Render(s)
}

// clean makes command output safe to draw: no escape codes, tabs or carriage returns.
func clean(s string) string {
	return ansi.Strip(strings.NewReplacer("\r", "", "\t", "    ").Replace(s))
}

// runLabel is the workflow name, followed by the run's own name when it has one.
// The name was sanitized when it was stored or loaded (store.Run.Normalize).
// clip (optional) is applied to both parts, e.g. titlePart for the window title.
func runLabel(r store.Run, clip func(string) string) string {
	if clip == nil {
		clip = func(s string) string { return s }
	}
	if r.Name != "" {
		return clip(r.Workflow) + ": " + clip(r.Name)
	}
	return clip(r.Workflow)
}

// fit clips s to n cells and pads it with spaces to exactly n cells.
func fit(s string, n int) string {
	s = ansi.Truncate(s, n, "…")
	return s + strings.Repeat(" ", max(n-ansi.StringWidth(s), 0))
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}
