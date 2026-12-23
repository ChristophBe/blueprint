package ui

import "github.com/charmbracelet/bubbles/key"

// keyMap is the single source of truth for the keys: the handlers match
// against these bindings, the help bar and the full-help overlay render them.
type keyMap struct {
	// global (no overlay open)
	Quit, Help, New, Cancel, Rerun, NextWait, PrevWait, Reopen key.Binding
	Filter, Status                                             key.Binding
	// focus
	FocusNext, FocusPrev, FocusLeft, FocusRight key.Binding
	// lists and scrolling
	Up, Down, PageUp, PageDown, Top, Bottom key.Binding
	// steps / output
	Toggle, Full, Follow, Back key.Binding
	// overlays
	Select, Accept, Send, Newline, Approve, Reject, Yes, No, Close key.Binding
}

func bind(keys, help, desc string) key.Binding {
	return key.NewBinding(key.WithKeys(splitKeys(keys)...), key.WithHelp(help, desc))
}

func splitKeys(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ' ' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}

func newKeyMap() keyMap {
	return keyMap{
		Quit:       bind("ctrl+c q", "q", "quit"),
		Help:       bind("?", "?", "help"),
		New:        bind("n", "n", "new run"),
		Cancel:     bind("x ctrl+x", "x", "cancel run"),
		Rerun:      bind("r", "r", "rerun"),
		NextWait:   bind("]", "]/[", "next/prev gate"),
		PrevWait:   bind("[", "[", "prev gate"),
		Reopen:     bind("a", "a", "answer gate"),
		Filter:     bind("/", "/", "filter runs"),
		Status:     bind("s", "s", "status filter"),
		FocusNext:  bind("tab", "tab", "next pane"),
		FocusPrev:  bind("shift+tab", "shift+tab", "prev pane"),
		FocusLeft:  bind("h left", "h/←", "focus left"),
		FocusRight: bind("l right", "l/→", "focus right"),
		Up:         bind("up k", "↑/k", "up"),
		Down:       bind("down j", "↓/j", "down"),
		PageUp:     bind("pgup ctrl+u", "pgup", "page up"),
		PageDown:   bind("pgdown ctrl+d", "pgdn", "page down"),
		Top:        bind("g home", "g", "top"),
		Bottom:     bind("G end", "G", "bottom"),
		Toggle:     key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "collapse/expand")),
		Full:       bind("enter", "enter", "full-screen output"),
		Follow:     bind("f", "f", "follow"),
		Back:       bind("esc", "esc", "back"),
		Select:     bind("enter", "enter", "select"),
		Accept:     bind("enter", "enter", "accept"),
		Send:       bind("ctrl+s", "ctrl+s", "send"),
		Newline:    bind("alt+enter", "alt+enter", "newline"),
		Approve:    bind("a", "a", "approve"),
		Reject:     bind("r", "r", "reject with feedback"),
		Yes:        bind("y enter", "y", "yes"),
		No:         bind("n esc", "n/esc", "no"),
		Close:      bind("esc", "esc", "close"),
	}
}

// keys is the one binding set of the program.
var keys = newKeyMap()

// ctxKeys is a help.KeyMap for one context (a pane or an overlay).
type ctxKeys struct {
	short []key.Binding
	full  [][]key.Binding
}

func (c ctxKeys) ShortHelp() []key.Binding  { return c.short }
func (c ctxKeys) FullHelp() [][]key.Binding { return c.full }

// allKeys is the full help: every context's keys, grouped.
func allKeys() ctxKeys {
	k := keys
	return ctxKeys{full: [][]key.Binding{
		{k.FocusNext, k.FocusPrev, k.FocusLeft, k.FocusRight, k.Up, k.Down},
		{k.PageUp, k.PageDown, k.Top, k.Bottom, k.Toggle, k.Full, k.Follow},
		{k.New, k.Rerun, k.Cancel, k.Filter, k.Status},
		{k.NextWait, k.Reopen, k.Help, k.Quit},
	}}
}

// helpKeys are the keys of the focused pane or the open overlay.
func (m Model) helpKeys() ctxKeys {
	k := keys
	if o := m.top(); o != nil {
		return o.help()
	}
	if m.full {
		return ctxKeys{short: []key.Binding{k.Up, k.Down, k.PageUp, k.Top, k.Bottom, k.Back}}
	}
	if m.filtering {
		return ctxKeys{short: []key.Binding{k.Accept, k.Close}}
	}
	common := []key.Binding{k.FocusNext, k.New, k.Help}
	var ctx []key.Binding
	switch m.focus {
	case focusRuns:
		ctx = []key.Binding{k.Up, k.Down, k.Filter, k.Status, k.Rerun, k.Cancel}
	case focusSteps:
		ctx = []key.Binding{k.Up, k.Down, k.Toggle, k.Full, k.Follow}
	default:
		ctx = []key.Binding{k.Up, k.Down, k.PageUp, k.Top, k.Bottom, k.Full, k.Follow}
	}
	if rv := m.selected(); rv != nil {
		if _, ok := rv.waiting(); ok {
			ctx = append([]key.Binding{k.Reopen}, ctx...)
		}
	}
	return ctxKeys{short: append(ctx, append(common, k.Quit)...)}
}

// hint is a binding that is only shown in the help (its keys are handled by
// the component that owns them, e.g. a text input).
func hint(keys, desc string) key.Binding {
	return key.NewBinding(key.WithKeys(keys), key.WithHelp(keys, desc))
}
