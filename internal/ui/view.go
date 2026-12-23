package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/dev-flow/internal/store"
)

var (
	titleStyle = lipgloss.NewStyle().Bold(true)
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	dimStyle   = lipgloss.NewStyle().Faint(true)
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

const (
	sidebarMax = 28
	minBody    = 3
	maxPicker  = 5
)

// maxShownWarnings is how many run warnings the main pane shows.
const maxShownWarnings = 3

// View implements tea.Model. The result has exactly m.height lines of at most m.width cells.
func (m Model) View() string {
	w, h := max(m.width, 20), max(m.height, 8)
	foot := m.footer(w, h)
	bodyH := max(h-len(foot)-1, minBody)
	sw := min(sidebarMax, w/3)
	mw := w - sw - 1

	left, right := m.sidebar(sw, bodyH), m.mainPane(mw, bodyH)
	sep := dimStyle.Render("│")
	lines := make([]string, 0, h)
	for i := 0; i < bodyH; i++ {
		lines = append(lines, fit(at(left, i), sw)+sep+fit(at(right, i), mw))
	}
	lines = append(lines, foot...)
	lines = append(lines, fit(dimStyle.Render(m.help()), w))
	return strings.Join(lines, "\n")
}

func (m Model) sidebar(w, h int) []string {
	lines := []string{titleStyle.Render("runs")}
	if len(m.runs) == 0 {
		return append(lines, dimStyle.Render("none yet"))
	}
	visible := max(h-1, 1)
	start := max(m.sel-visible+1, 0)
	for i := start; i < len(m.runs) && len(lines) < h; i++ {
		r := m.runs[i].run
		icon := statusIcon(r.Status, frameOf(m.runs[i].live, m.frame))
		if _, ok := m.runs[i].waiting(); ok {
			icon = statusIcon(store.Waiting, -1)
		}
		suffix := ""
		switch {
		case m.runs[i].live && !r.Started.IsZero():
			suffix = "  " + elapsed(r.Started)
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
		lines = append(lines, cursorLine(i == m.sel, label))
	}
	return lines
}

// reservedBelowSteps is the number of lines the step list leaves for what
// follows it: the run error (blank line + message), and the selected step's
// output (blank line, ─ title ─, and at least two lines of output).
const reservedBelowSteps = 6

func (m Model) mainPane(w, h int) []string {
	rv := m.selected()
	if rv == nil {
		if len(m.workflows) == 0 {
			return []string{dimStyle.Render("No workflows found in .dev-flow/workflows/")}
		}
		return []string{titleStyle.Render("dev-flow"), "", dimStyle.Render("No runs yet. Type / to start a workflow.")}
	}
	r := rv.run
	rows := r.Rows()
	rest := "  " + statusText(r.Status)
	if rv.live && !r.Started.IsZero() {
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
	// warnings (e.g. a run_name that failed to render) stay visible under the header
	for i, wn := range r.Warnings {
		if i == maxShownWarnings {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("  … %d more warnings", len(r.Warnings)-i)))
			break
		}
		lines = append(lines, warnStyle.Render(ansi.Truncate("! "+wn, max(w, 1), "…")))
	}
	lines = append(lines, "")

	cursor := max(min(rv.cursor, len(rows)-1), 0)
	rowsMax := max(h-len(lines)-reservedBelowSteps, 1)
	start := max(cursor-rowsMax+1, 0)
	for i := start; i < len(rows) && i < start+rowsMax; i++ {
		s := rows[i].Step
		line := strings.Repeat("  ", rows[i].Depth) + statusIcon(s.Status, frameOf(rv.live, m.frame)) + " " + s.ID
		tail := ""
		if s.Max > 0 {
			tail += fmt.Sprintf("  ↻ %d/%d", len(s.Iterations), s.Max)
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
		lines = append(lines, cursorLine(i == cursor, line+dimStyle.Render(tail)))
	}
	if r.Error != "" {
		lines = append(lines, "", errStyle.Render(r.Error))
	}
	if step, ok := rv.waiting(); ok {
		return questionPane(lines, step, w, h)
	}
	if cursor < len(rows) {
		out := rows[cursor].Step.Output
		if out == "" {
			out = rows[cursor].Step.Error
		}
		if avail := h - len(lines) - 2; avail > 0 && out != "" {
			title := "─ " + rows[cursor].Step.ID
			if d := rows[cursor].Step.Description; d != "" {
				title += ": " + d
			}
			if c := rows[cursor].Step.Call; c != "" {
				title += " (run " + c + ")"
			}
			title += " ─"
			lines = append(lines, "", dimStyle.Render(ansi.Truncate(title, max(w, 1), "…")))
			for _, l := range strings.Split(tail(clean(out), avail-1), "\n") {
				lines = append(lines, dimStyle.Render(l))
			}
		}
	}
	return lines
}

// questionPane appends the question of the waiting step, wrapped to w and clipped to h lines.
func questionPane(lines []string, step store.StepResult, w, h int) []string {
	avail := h - len(lines) - 2
	if avail < 1 {
		return lines
	}
	lines = append(lines, "", selStyle.Render("? "+step.ID+" ("+step.Kind+")"))
	q := strings.Split(ansi.Wrap(clean(step.Question), max(w-2, 1), ""), "\n")
	if len(q) > avail {
		q = append([]string{"…"}, q[len(q)-avail+1:]...)
	}
	return append(lines, q...)
}

// footer is the picker, an error line and the input line. It leaves room for
// the help line and a minimal body.
func (m Model) footer(w, h int) []string {
	in := m.in
	room := max(h-1-1-minBody, 0) // minus help line, prompt line, minimal body
	var lines []string
	if in.err != "" && room > 0 {
		room--
	}
	if in.mode == modePicker {
		n := min(min(len(in.matches), maxPicker), room)
		start := max(in.sel-n+1, 0)
		for i := start; i < start+n; i++ {
			wf := in.matches[i]
			line := "/" + wf.Name
			if wf.Description != "" {
				line += dimStyle.Render("  " + wf.Description)
			}
			lines = append(lines, fit(cursorLine(i == in.sel, line), w))
		}
	}
	if in.err != "" && h-1-1-minBody > 0 {
		lines = append(lines, errStyle.Render("  "+in.err))
	}
	return append(lines, fit(m.prompt(), w))
}

func (m Model) prompt() string {
	in := m.in
	switch in.mode {
	case modePicker:
		return "> " + in.text + "█"
	case modeParams:
		name, p := in.param()
		s := dimStyle.Render(fmt.Sprintf("%s %d/%d  ", in.wf.Name, in.idx+1, len(in.names))) + name + " ▸ " + in.text + "█"
		if in.text == "" && p.Default != "" {
			s += dimStyle.Render(" " + p.Default)
		}
		return s
	}
	if rv := m.selected(); rv != nil {
		if step, ok := rv.waiting(); ok {
			return answerPrompt(rv, step)
		}
	}
	return "> " + dimStyle.Render("type / to start a workflow")
}

func answerPrompt(rv *runView, step store.StepResult) string {
	s := step.Kind + " ▸ " + rv.answer + "█"
	if n := len(rv.run.WaitingSteps()); n > 1 && !rv.sent() {
		s = fmt.Sprintf("%s (+%d more waiting)", s, n-1)
	}
	switch {
	case rv.sent():
		return dimStyle.Render(step.Kind + " ▸ answered…")
	case rv.answer == "" && step.Kind == "input" && step.Default != "":
		s += dimStyle.Render(" " + step.Default)
	case rv.answer == "" && step.Kind == "approve":
		s += dimStyle.Render(" enter = approve, or type feedback to reject")
	}
	return s
}

func (m Model) help() string {
	switch m.in.mode {
	case modePicker:
		return "↑/↓ choose · tab complete · enter select · esc cancel"
	case modeParams:
		return "enter confirm (empty = default) · esc cancel · ctrl+n/p runs"
	}
	if rv := m.selected(); rv != nil {
		if _, ok := rv.waiting(); ok {
			return "enter send · esc clear · tab runs · ctrl+x cancel run · ctrl+c quit"
		}
	}
	return "/ workflow · tab runs · ↑/↓ steps · ctrl+x cancel run · ctrl+c quit"
}

func cursorLine(selected bool, text string) string {
	if selected {
		return selStyle.Render("> ") + text
	}
	return "  " + text
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// nowLine says what a live run is working on, with the progress so far.
func (m Model) nowLine(rv *runView, rows []store.Row) string {
	if !rv.live {
		return ""
	}
	// Only the run's own (top-level) steps are counted: a loop is one step, so
	// the total is fixed and the count never goes back when an iteration starts.
	done := 0
	for _, s := range rv.run.Steps {
		switch s.Status {
		case store.Success, store.Failed, store.Skipped:
			done++
		}
	}
	line := fmt.Sprintf("%d/%d steps", done, len(rv.run.Steps))
	if i := activeRow(rows); i >= 0 {
		verb := "now: "
		if rows[i].Step.Status == store.Waiting {
			verb = "waiting: "
		}
		line = verb + rows[i].Step.ID + " · " + line
	}
	return dimStyle.Render(line)
}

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

// tail keeps the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if n < 1 {
		n = 1
	}
	if len(lines) > n {
		lines = append([]string{"…"}, lines[len(lines)-n+1:]...)
	}
	return strings.Join(lines, "\n")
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
