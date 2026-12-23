package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// overlay is a modal screen over the panes. The top one of Model.overlays gets
// every key; it closes itself with m.pop() (and may push another one).
type overlay interface {
	// update handles a message. It may change the model through m.
	update(m *Model, msg tea.Msg) tea.Cmd
	// view draws the overlay in at most h lines of at most w cells.
	view(m Model, w, h int) []string
	// help are the keys shown in the help bar while the overlay is open.
	help() ctxKeys
}

// confirm asks a yes/no question before a destructive action.
type confirm struct {
	title, text string
	quit        bool // the quit confirmation: ctrl+c confirms it
	yes         func(m *Model) tea.Cmd
}

func (c *confirm) update(m *Model, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	switch {
	case k.String() == "ctrl+c" || key.Matches(k, keys.Yes):
		m.pop()
		return c.yes(m)
	case key.Matches(k, keys.No):
		m.pop()
	}
	return nil
}

func (c *confirm) view(_ Model, w, _ int) []string {
	lines := []string{titleStyle.Render("▌ " + c.title), ""}
	for _, l := range strings.Split(ansi.Wrap(c.text, max(w-2, 1), ""), "\n") {
		lines = append(lines, "  "+l)
	}
	return append(lines, "", "  [y]es   [n]o")
}

func (c *confirm) help() ctxKeys {
	return ctxKeys{short: []key.Binding{keys.Yes, keys.No}}
}

// helpOverlay lists all keys, from the same bindings as the help bar.
type helpOverlay struct{}

func (helpOverlay) update(m *Model, msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyMsg); ok && (key.Matches(k, keys.Close) || key.Matches(k, keys.Help) || k.String() == "q") {
		m.pop()
	}
	return nil
}

func (helpOverlay) view(_ Model, w, _ int) []string {
	h := help.New()
	h.Width = w
	lines := []string{titleStyle.Render("▌ Keys"), ""}
	lines = append(lines, strings.Split(h.FullHelpView(allKeys().full), "\n")...)
	return append(lines, "",
		dimStyle.Render("  One pane has the focus (marked ▶). Overlays are modal: esc closes them."),
		dimStyle.Render("  Answers to gates: input = ctrl+s or enter, approve = a, reject = r."))
}

func (helpOverlay) help() ctxKeys {
	return ctxKeys{short: []key.Binding{keys.Close}}
}
