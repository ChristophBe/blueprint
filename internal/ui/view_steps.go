package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

// stepsBlock is the steps pane with its title line.
func (m Model) stepsBlock(w, h int) []string {
	title := "steps"
	if rv := m.selected(); rv != nil && rv.live && rv.follow {
		title += " · ⇣ following"
	}
	return append([]string{m.paneTitle(title, focusSteps, w)}, m.stepsPane(w, h-1)...)
}

// emptyState is what the steps pane shows while no run is selected.
func (m Model) emptyState() []string {
	if len(m.workflows) == 0 {
		return []string{dimStyle.Render("No workflows found in .blueprint/workflows/")}
	}
	lines := []string{titleStyle.Render("blueprint"), ""}
	if len(m.runs) > 0 {
		lines = append(lines, dimStyle.Render("No run matches the filter."))
	} else {
		lines = append(lines, dimStyle.Render("No runs yet. Press n to start a workflow."))
	}
	lines = append(lines, "", dimStyle.Render("workflows:"))
	for _, wf := range m.workflows {
		l := "  " + wf.Name
		if wf.Description != "" {
			l += dimStyle.Render("  " + oneLine(wf.Description))
		}
		lines = append(lines, l)
	}
	return lines
}

// stepsPane is the selected run's header and step list, h lines at most.
func (m Model) stepsPane(w, h int) []string {
	rv := m.selected()
	if rv == nil {
		return m.emptyState()
	}
	r := rv.run
	rows := rv.rows()
	rest := "  " + statusText(r.Status)
	if rv.active() && !r.Started.IsZero() {
		rest += dimStyle.Render(" · " + elapsed(r.Started))
	}
	rest += dimStyle.Render("  " + r.ID)
	head := titleStyle.Render(r.Workflow)
	if n := r.Name; n != "" {
		// the name is clipped so that status, time and id stay visible
		room := w - ansi.StringWidth(r.Workflow) - 1 - ansi.StringWidth(rest)
		if room >= 4 {
			head += " " + titleStyle.Render(ansi.Truncate(n, room, "…"))
		}
	}
	lines := []string{head + rest}
	if nl := m.nowLine(rv, rows); nl != "" {
		lines = append(lines, nl)
	}
	if rv.needsAnswer() && !m.dockOpen() {
		lines = append(lines, selStyle.Render("? waiting for your answer · press a"))
	}
	// warnings (e.g. a run_name that failed to render) stay visible under the header
	for i, wn := range r.Warnings {
		if i == maxShownWarnings {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("  … %d more warnings", len(r.Warnings)-i)))
			break
		}
		lines = append(lines, warnStyle.Render(ansi.Truncate("! "+wn, max(w, 1), "…")))
	}
	lines = append(lines, "")

	errLines := 0
	if r.Error != "" {
		errLines = 2
	}
	cursor := max(min(rv.cursor, len(rows)-1), 0)
	rowsMax := max(h-len(lines)-errLines, 1)
	start := max(cursor-rowsMax+1, 0)
	for i := start; i < len(rows) && i < start+rowsMax; i++ {
		lines = append(lines, cursorLine(i == cursor, m.stepLine(rv, rows[i], w)))
	}
	if r.Error != "" {
		lines = append(lines, "", errStyle.Render(r.Error))
	}
	return lines
}

func (m Model) dockOpen() bool {
	_, ok := m.top().(*gateOverlay)
	return ok
}

// stepLine is one row of the step list.
func (m Model) stepLine(rv *runView, row store.Row, w int) string {
	s := row.Step
	line := strings.Repeat("  ", row.Depth) + statusIcon(s.Status, frameOf(rv.active(), m.frame)) + " " + s.ID
	tail := ""
	if rv.collapsed[row.Path] {
		line += " ▸"
		tail += fmt.Sprintf("  +%d hidden", rv.hidden(row.Path))
	}
	if s.Max > 0 {
		tail += fmt.Sprintf("  ↻ %d/%d", len(s.Iterations), s.Max)
	}
	if s.Attempt > 1 {
		tail += fmt.Sprintf("  attempt %d", s.Attempt)
	}
	if s.Call != "" {
		line += dimStyle.Render("  → " + s.CallWorkflow + " " + s.Call)
	}
	if s.CallWaiting != "" {
		line += errStyle.Render("  ⏸ waiting in " + s.Call + " (" + s.CallWaiting + ")")
	}
	if s.Status == store.Running && !s.Started.IsZero() {
		tail += "  " + elapsed(s.Started)
	}
	// the description is clipped so that the iteration count and the time stay visible
	if d := s.Description; d != "" {
		if room := w - 2 - ansi.StringWidth(line) - ansi.StringWidth(tail) - 2; room >= 2 {
			line += dimStyle.Render("  " + ansi.Truncate(d, room, "…"))
		}
	}
	return line + dimStyle.Render(tail)
}

// hidden is the number of rows under the row at path.
func (rv *runView) hidden(path string) int {
	all := rv.run.Rows()
	for i, r := range all {
		if r.Path != path {
			continue
		}
		n := 0
		for _, c := range all[i+1:] {
			if c.Depth <= r.Depth {
				break
			}
			n++
		}
		return n
	}
	return 0
}

// nowLine says what a live run is working on, with the progress so far.
func (m Model) nowLine(rv *runView, rows []store.Row) string {
	if !rv.active() {
		return ""
	}
	done, total := progress(rv.run)
	line := fmt.Sprintf("%d/%d steps", done, total)
	if i := activeRow(rows); i >= 0 {
		verb := "now: "
		if rows[i].Step.Status == store.Waiting {
			verb = "waiting: "
		}
		line = verb + rows[i].Step.ID + " · " + line
	}
	return dimStyle.Render(line)
}

// progress counts the run's own (top-level) steps that are finished: a loop is
// one step, so the total is fixed and the count never goes back when an
// iteration starts.
func progress(r store.Run) (done, total int) {
	for _, s := range r.Steps {
		switch s.Status {
		case store.Success, store.Failed, store.Skipped:
			done++
		}
	}
	return done, len(r.Steps)
}
