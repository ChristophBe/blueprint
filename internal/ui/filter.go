package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// statusFilters are the values of the `s` key, in cycling order.
var statusFilters = []string{"all", "running", "waiting", "failed", "success"}

// statusOf is the status a run is filtered by: waiting is a live run with an
// open question, otherwise the run's own status.
func statusOf(rv *runView) string {
	if rv.needsAnswer() {
		return "waiting"
	}
	switch rv.run.Status {
	case store.Running, store.Pending:
		return "running"
	}
	return rv.run.Status
}

// matches reports whether the run passes the status and the text filter.
func (m Model) matches(rv *runView) bool {
	if m.statusFilter == 0 && m.fq.Value() == "" { // no filter: the common, cheap case
		return true
	}
	if f := statusFilters[m.statusFilter]; f != "all" && statusOf(rv) != f {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(m.fq.Value()))
	if q == "" {
		return true
	}
	hay := strings.ToLower(runLabel(rv.run, nil) + " " + statusOf(rv) + " " + rv.run.Status + " " + rv.run.ID)
	return strings.Contains(hay, q)
}

func (m Model) filterActive() bool {
	return m.filtering || m.statusFilter != 0 || strings.TrimSpace(m.fq.Value()) != ""
}

// visible are the indexes of the runs the filter shows.
func (m Model) visible() []int {
	var out []int
	for i, rv := range m.runs {
		if m.matches(rv) {
			out = append(out, i)
		}
	}
	return out
}

// fixSel moves the selection to a shown run when the filter hides the selected
// one. If the filter hides every run the selection stays, but selected()
// reports none, so no action (cancel, rerun, title, status) applies to a run
// the user cannot see.
func (m *Model) fixSel() {
	vis := m.visible()
	if len(vis) == 0 {
		return
	}
	for _, i := range vis {
		if i == m.sel {
			return
		}
	}
	m.sel = vis[0]
}

// filterKey edits the filter text: enter keeps it, esc clears it.
func (m *Model) filterKey(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyEnter:
		m.filtering = false
		m.fq.Blur()
	case tea.KeyEsc:
		m.filtering = false
		m.fq.SetValue("")
		m.fq.Blur()
	default:
		m.fq, _ = m.fq.Update(k)
	}
	m.fixSel()
}

// filterLine describes the active filter for the runs pane.
func (m Model) filterLine() string {
	s := "/ " + m.fq.Value()
	if m.filtering {
		s += "█"
	}
	if f := statusFilters[m.statusFilter]; f != "all" {
		s += fmt.Sprintf(" [%s]", f)
	}
	return s
}
