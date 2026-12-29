package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

// outputOf is what the output pane shows for the selected step: its output,
// else its error, else the question it waits on.
func outputOf(s store.StepResult) string {
	switch {
	case s.Output != "":
		return s.Output
	case s.Error != "":
		return s.Error
	case s.Status == store.Waiting:
		return s.Question
	case s.CallGate != nil && s.Status == store.Running:
		return s.CallGate.Question
	}
	return ""
}

// selectedStep is the step under the cursor of the selected run.
func (m Model) selectedStep() (store.Row, bool) {
	rv := m.selected()
	if rv == nil {
		return store.Row{}, false
	}
	rows := rv.rows()
	if len(rows) == 0 {
		return store.Row{}, false
	}
	return rows[max(min(rv.cursor, len(rows)-1), 0)], true
}

// syncOutput sizes the viewport and loads the selected step's output into it.
// The output tails while the viewport is at the bottom, so scrolling up
// stops the tailing and scrolling down to the end resumes it.
func (m *Model) syncOutput() {
	g := m.geom()
	m.vp.Width, m.vp.Height = max(g.outW, 1), max(g.outH-1, 1)
	key, text, live := "", "", false
	if row, ok := m.selectedStep(); ok {
		rv := m.selected()
		key = strconv.Itoa(rv.key) + "\x00" + row.Path
		text = ansi.Wrap(clean(outputOf(row.Step)), m.vp.Width, "")
		live = rv.live && row.Step.Status == store.Running
	}
	switch {
	case key != m.vpKey:
		m.vpKey, m.vpText = key, text
		m.vp.SetContent(text)
		if live {
			m.vp.GotoBottom()
		} else {
			m.vp.GotoTop()
		}
	case text != m.vpText:
		atBottom := m.vp.AtBottom()
		m.vpText = text
		m.vp.SetContent(text)
		if atBottom {
			m.vp.GotoBottom()
		}
	}
}

// outputPane is the output pane with its title line.
func (m Model) outputPane(w, h int) []string {
	title := "output"
	row, ok := m.selectedStep()
	if ok {
		title += ": " + row.Step.ID
		if d := row.Step.Description; d != "" {
			title += ": " + oneLine(d)
		}
		if c := row.Step.Call; c != "" {
			title += " (run " + c + ")"
		}
	}
	if rv := m.selected(); rv != nil && rv.live && rv.follow {
		title += " · ⇣ following"
	}
	if m.vp.TotalLineCount() > m.vp.Height {
		title += fmt.Sprintf(" · %d%%", int(m.vp.ScrollPercent()*100))
	}
	if m.full {
		title += " · esc back"
	}
	lines := []string{m.paneTitle(title, focusOutput, w)}
	if !ok || strings.TrimSpace(m.vpText) == "" {
		return append(lines, dimStyle.Render("(no output)"))
	}
	all := strings.Split(m.vpText, "\n")
	for i := m.vp.YOffset; i < len(all) && len(lines) < h; i++ {
		lines = append(lines, all[i])
	}
	return lines
}
