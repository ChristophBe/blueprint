package ui

import (
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

// runsPane is the sidebar with its title line.
func (m Model) runsPane(w, h int) []string {
	return append([]string{m.paneTitle("runs", focusRuns, w)}, m.sidebar(w, h-1)...)
}

// sidebar lists the runs that the filter shows, h lines at most.
func (m Model) sidebar(w, h int) []string {
	var lines []string
	vis := m.visible()
	room := h
	if m.filterActive() && h > 1 {
		room--
	}
	switch {
	case len(m.runs) == 0:
		lines = append(lines, dimStyle.Render("none yet"))
	case len(vis) == 0:
		lines = append(lines, dimStyle.Render("no run matches"))
	default:
		pos := 0
		for i, idx := range vis {
			if idx == m.sel {
				pos = i
			}
		}
		start := max(pos-room+1, 0)
		for i := start; i < len(vis) && len(lines) < room; i++ {
			lines = append(lines, m.runLine(m.runs[vis[i]], vis[i] == m.sel, w))
		}
	}
	if m.filterActive() && h > 1 {
		lines = append(lines, ansi.Truncate(m.filterLine(), max(w, 1), "…"))
	}
	return lines
}

func (m Model) runLine(rv *runView, selected bool, w int) string {
	r := rv.run
	icon := statusIcon(r.Status, frameOf(rv.active(), m.frame))
	waits := rv.needsAnswer()
	if _, ok := rv.waiting(); ok {
		icon = statusIcon(store.Waiting, -1)
	}
	suffix := ""
	switch {
	case waits:
		suffix = "  waiting"
	case rv.active() && !r.Started.IsZero():
		suffix = "  " + elapsed(r.Started)
		if rv.watching() {
			suffix += " ext"
		}
	case !r.Started.IsZero():
		suffix = "  " + r.Started.Local().Format("15:04")
	}
	// the cursor takes 2 cells; a long name is clipped, never the time
	// on a very narrow sidebar the time is dropped before the label vanishes
	if w-2-ansi.StringWidth(suffix) < 4 {
		suffix = ""
	}
	room := max(w-2-ansi.StringWidth(suffix), 1)
	label := ansi.Truncate(icon+" "+runLabel(r, nil), room, "…") + dimStyle.Render(suffix)
	return cursorLine(selected, label)
}
