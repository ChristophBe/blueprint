package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// statusLine is the status bar: the selected run's status, progress and time
// on the left, what needs attention on the right.
func (m Model) statusLine(w int) string {
	left := dimStyle.Render("no run selected")
	if rv := m.selected(); rv != nil {
		r := rv.run
		left = statusIcon(r.Status, frameOf(rv.active(), m.frame)) + " " + statusText(r.Status)
		if _, ok := rv.waiting(); ok {
			left = statusIcon(store.Waiting, -1) + " " + selStyle.Render("waiting")
		}
		if done, total := progress(r); total > 0 {
			left += dimStyle.Render(fmt.Sprintf(" · %d/%d steps", done, total))
		}
		if rv.active() && !r.Started.IsZero() {
			left += dimStyle.Render(" · " + elapsed(r.Started))
		}
		if rv.watching() {
			left += dimStyle.Render(" · started elsewhere")
		}
		if rv.abandoned() {
			left += dimStyle.Render(" · owner gone (no heartbeat)")
		}
	}
	var right []string
	if m.notice != "" {
		right = append(right, warnStyle.Render(m.notice))
	}
	if n := len(m.waitingRuns()); n > 0 {
		right = append(right, selStyle.Render("⚠ "+plural(n, "run needs", "runs need")+" answer"))
	}
	r := strings.Join(right, dimStyle.Render(" │ "))
	rw := ansi.StringWidth(r)
	if rw == 0 {
		return left
	}
	if rw+1 >= w {
		return ansi.Truncate(r, w, "…")
	}
	left = ansi.Truncate(left, w-rw-1, "…")
	return left + strings.Repeat(" ", max(w-ansi.StringWidth(left)-rw, 1)) + r
}

// helpLine is the help bar with the keys of the focused pane or overlay.
func (m Model) helpLine(w int) string {
	h := help.New()
	h.Width = w
	return h.ShortHelpView(m.helpKeys().short)
}
