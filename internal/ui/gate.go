package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

const gateAnswerHeight = 5 // lines of the answer box

// gateOverlay is the dock for a question a run waits on: the question in a
// scrollable viewport and, below it, the answer box (input) or the approve /
// reject choice (approve).
type gateOverlay struct {
	runKey    int
	id        string // gateID of the question it was opened for
	kind      string
	def       string
	q         viewport.Model
	qText     string
	ta        textarea.Model
	rejecting bool // approve gates: the feedback box is open
	err       string

	taW      int    // width last given to the textarea
	wrapW    int    // width and text the question was last wrapped for
	wrapText string // (the wrap is redone only when they change)
}

func newGate(rv *runView, id string, step store.StepResult) *gateOverlay {
	g := &gateOverlay{runKey: rv.key, id: id, kind: step.Kind, def: step.Default, qText: clean(step.Question)}
	g.q = viewport.New(10, 3)
	g.ta = textarea.New()
	g.ta.ShowLineNumbers = false
	g.ta.Prompt = ""
	g.ta.CharLimit = 0
	g.ta.MaxHeight = 0
	g.ta.SetHeight(gateAnswerHeight - 2)
	// enter sends; alt+enter (or ctrl+j) adds a line
	g.ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	if step.Kind == "input" {
		g.ta.Placeholder = step.Default
		g.ta.Focus()
	}
	return g
}

func (g *gateOverlay) textMode() bool { return g.kind != "approve" || g.rejecting }

func (g *gateOverlay) scroll(d int) {
	if d < 0 {
		g.q.ScrollUp(-d)
	} else {
		g.q.ScrollDown(d)
	}
}

func (g *gateOverlay) update(m *Model, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	rv := m.find(g.runKey)
	if rv == nil {
		m.pop()
		return nil
	}
	switch s := k.String(); {
	case s == "esc":
		if g.rejecting {
			g.rejecting = false
			g.ta.Blur()
			g.ta.Reset()
			return nil
		}
		rv.dismissed = g.id // the run keeps waiting; `a` opens the dock again
		m.pop()
		return nil
	case s == "pgup":
		g.q.PageUp()
		return nil
	case s == "pgdown":
		g.q.PageDown()
		return nil
	case s == "alt+]" || (s == "]" && !g.textMode()):
		m.jumpWait(1)
		return nil
	case s == "alt+[" || (s == "[" && !g.textMode()):
		m.jumpWait(-1)
		return nil
	}
	if !g.textMode() { // approve or reject
		switch {
		case key.Matches(k, keys.Approve):
			g.send(m, rv, store.Answer{Approved: true})
		case key.Matches(k, keys.Reject):
			g.rejecting = true
			g.ta.Placeholder = "what needs to change?"
			g.ta.Focus()
		case key.Matches(k, keys.Up):
			g.q.ScrollUp(1)
		case key.Matches(k, keys.Down):
			g.q.ScrollDown(1)
		}
		return nil
	}
	if key.Matches(k, keys.Send) || key.Matches(k, keys.Accept) {
		if g.kind == "approve" && strings.TrimSpace(g.ta.Value()) == "" {
			g.err = "say what needs to change"
			return nil
		}
		g.send(m, rv, store.Answer{Text: g.ta.Value(), Approved: g.kind != "approve"})
		return nil
	}
	g.err = ""
	g.ta, _ = g.ta.Update(k)
	return nil
}

// send answers the question the dock was opened for. The answer goes to the
// run that holds the gate (the child run for a call step). The same question
// is never answered twice: rv.sent() is derived from the question's identity,
// so it holds even if snapshots were dropped in between.
func (g *gateOverlay) send(m *Model, rv *runView, a store.Answer) {
	if rv.sent() {
		g.err = "already answered"
		return
	}
	if id, _ := rv.gateID(); id != g.id {
		g.err = "question changed"
		return
	}
	gate, ok := rv.gate()
	if !ok {
		return
	}
	if err := m.backend.Answer(gate.Run, gate.Step, a); err != nil {
		g.err = err.Error()
		return
	}
	rv.answered = g.id
	m.pop()
}

func (g *gateOverlay) view(m Model, w, h int) []string {
	rv := m.find(g.runKey)
	head := titleStyle.Render("▌ ? " + g.kind)
	if rv != nil {
		head = titleStyle.Render("▌ ? "+g.kind) + dimStyle.Render("  "+runLabel(rv.run, nil))
		if gate, ok := rv.gate(); ok {
			head += dimStyle.Render("  step " + gate.Step)
		}
	}
	ws := m.waitingRuns()
	sub := ""
	if n := len(ws); n > 0 {
		pos := 1
		for i, idx := range ws {
			if m.runs[idx].key == g.runKey {
				pos = i + 1
			}
		}
		sub = fmt.Sprintf("%d of %d waiting", pos, n)
		if n > 1 {
			sub += " · ]/[ next/prev run"
		}
	}
	if rv != nil {
		if n := len(rv.run.Gates()); n > 1 {
			sub += fmt.Sprintf(" · %d more in this run", n-1)
		}
	}
	lines := []string{ansi.Truncate(head, w, "…"), dimStyle.Render(sub)}

	// answer area
	var ans []string
	// Idempotent: SetWidth runs only when the width we last applied changes,
	// never on every frame.
	if tw := max(w-2, 8); tw != g.taW {
		g.ta.SetWidth(tw)
		g.taW = tw
	}
	switch {
	case g.kind == "approve" && !g.rejecting:
		ans = []string{selStyle.Render("[a]pprove") + "   " + selStyle.Render("[r]eject with feedback")}
	case g.kind == "approve":
		ans = append([]string{errStyle.Render("reject — feedback:")}, strings.Split(g.ta.View(), "\n")...)
		ans = append(ans, dimStyle.Render("enter/ctrl+s send · alt+enter newline · esc back"))
	default:
		ans = append([]string{"answer:"}, strings.Split(g.ta.View(), "\n")...)
		hint := "enter/ctrl+s send · alt+enter newline"
		if g.def != "" {
			hint += " · empty = default"
		}
		ans = append(ans, dimStyle.Render(hint))
	}
	if rv != nil && rv.sent() {
		ans = []string{dimStyle.Render("answered…")}
	}
	if g.err != "" {
		ans = append(ans, errStyle.Render("✗ "+g.err))
	}
	// The rows left for the question (after a blank line); a scrollable
	// question gives one of them to the scroll indicator.
	// On a screen too small for both, the answer box wins: the user must see
	// what they type. The sub line goes first, then the box's label and hint.
	if len(lines)+len(ans) > h && lines[1] != "" {
		lines = lines[:1]
	}
	if len(lines)+len(ans) > h {
		ans = trimAnswer(ans, max(h-len(lines), 1))
	}
	avail := max(h-len(lines)-len(ans)-1, 0)
	g.fit(max(w-2, 8), max(avail, 1))
	qh, indicator := avail, false
	if g.q.TotalLineCount() > avail && avail >= 3 {
		qh, indicator = avail-1, true
		g.q.Height = qh
	}
	qlines := strings.Split(g.q.View(), "\n")
	if avail > 0 {
		lines = append(lines, "")
	}
	for i := 0; i < qh; i++ {
		lines = append(lines, "  "+at(qlines, i))
	}
	if indicator {
		lines = append(lines, dimStyle.Render(fmt.Sprintf("  ↕ %d%% · pgup/pgdn scroll", int(g.q.ScrollPercent()*100))))
	}
	lines = append(lines, ans...)
	if len(lines) > h { // a very short screen: never exceed the height
		lines = lines[len(lines)-max(h, 0):] // keep the bottom: the answer box
	}
	return lines
}

// fit sizes the question viewport and the answer box. The question is only
// wrapped again when its width or text changed, not on every frame.
func (g *gateOverlay) fit(w, h int) {
	g.q.Height = h
	if g.wrapW != w || g.wrapText != g.qText {
		g.q.Width = w
		g.q.SetContent(ansi.Wrap(g.qText, w, ""))
		g.wrapW, g.wrapText = w, g.qText
	}
}

// trimAnswer cuts the answer box (label, textarea, hint or error) to n lines:
// the label goes first, then lines from the bottom.
func trimAnswer(ans []string, n int) []string {
	if len(ans) > n {
		ans = ans[1:]
	}
	return ans[:max(min(len(ans), n), 1)]
}

func (g *gateOverlay) help() ctxKeys {
	if g.kind == "approve" && !g.rejecting {
		return ctxKeys{short: []key.Binding{keys.Approve, keys.Reject, keys.Up, keys.NextWait, keys.Close}}
	}
	return ctxKeys{short: []key.Binding{keys.Send, keys.Newline, hint("pgup/pgdn", "scroll"), keys.Close}}
}
