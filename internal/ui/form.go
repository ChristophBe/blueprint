package ui

import (
	"errors"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/workflow"
)

const formAreaHeight = 4 // lines of a multi-line field

// field is one param of the form.
type field struct {
	name string
	p    workflow.Param
	long bool // multi-line (textarea) instead of one line (textinput)
	ti   textinput.Model
	ta   textarea.Model
	err  string
}

func (f *field) value() string {
	if f.long {
		return f.ta.Value()
	}
	return f.ti.Value()
}

// isLong decides which params get a textarea: those declared `multiline: true`
// and those whose default has a newline. The name plays no role.
func isLong(p workflow.Param) bool {
	return p.Multiline || strings.Contains(p.Default, "\n")
}

// form shows all params of a workflow at once.
type form struct {
	wf     workflow.Workflow
	fields []*field
	cur    int
	err    string
}

// newForm builds the form; values (optional, e.g. of an earlier run) prefill the fields.
func newForm(wf workflow.Workflow, values map[string]string) *form {
	f := &form{wf: wf}
	for _, n := range wf.ParamNames() {
		p := wf.Params[n]
		fd := &field{name: n, p: p, long: isLong(p)}
		if fd.long {
			fd.ta = textarea.New()
			fd.ta.ShowLineNumbers = false
			fd.ta.Prompt = ""
			fd.ta.CharLimit = 0
			fd.ta.MaxHeight = 0
			fd.ta.Placeholder = p.Default
			fd.ta.SetHeight(formAreaHeight)
			fd.ta.SetValue(values[n])
		} else {
			fd.ti = textinput.New()
			fd.ti.Prompt = "> "
			fd.ti.Placeholder = p.Default
			fd.ti.SetValue(values[n])
		}
		f.fields = append(f.fields, fd)
	}
	f.focusField(0)
	return f
}

func (f *form) focusField(i int) {
	for j, fd := range f.fields {
		switch {
		case j != i && fd.long:
			fd.ta.Blur()
		case j != i:
			fd.ti.Blur()
		case fd.long:
			fd.ta.Focus()
		default:
			fd.ti.Focus()
		}
	}
	f.cur = i
}

// clearErr drops the validation errors, which describe the field just left.
func (f *form) clearErr() {
	for _, fd := range f.fields {
		fd.err = ""
	}
	f.err = ""
}

func (f *form) step(d int) {
	f.focusField((f.cur + d + len(f.fields)) % len(f.fields))
}

func (f *form) update(m *Model, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	fd := f.fields[f.cur]
	switch s := k.String(); s {
	case "esc":
		m.pop() // back to the palette, if it opened the form
		return nil
	case "tab":
		f.clearErr()
		f.step(1)
	case "shift+tab":
		f.clearErr()
		f.step(-1)
	case "up", "down":
		if !fd.long {
			f.clearErr()
			d := 1
			if s == "up" {
				d = -1
			}
			f.step(d)
			return nil
		}
		fd.ta, _ = fd.ta.Update(k)
	case "ctrl+s":
		return f.submit(m)
	case "enter":
		if fd.long {
			fd.ta, _ = fd.ta.Update(k) // a new line
			return nil
		}
		if f.cur == len(f.fields)-1 {
			return f.submit(m)
		}
		f.clearErr()
		f.step(1)
	default:
		fd.err, f.err = "", ""
		if fd.long {
			fd.ta, _ = fd.ta.Update(k)
		} else {
			fd.ti, _ = fd.ti.Update(k)
		}
	}
	return nil
}

// validate resolves the values with workflow.ResolveParams (the one place of
// the rules) and shows its error next to the field it names. It returns the
// values to start with.
func (f *form) validate() (map[string]string, bool) {
	in := map[string]string{}
	for _, fd := range f.fields {
		fd.err = ""
		in[fd.name] = fd.value()
	}
	f.err = ""
	out, err := f.wf.ResolveParams(in)
	if err != nil {
		var pe *workflow.ParamError
		if errors.As(err, &pe) {
			for i, fd := range f.fields {
				if fd.name == pe.Param {
					fd.err = err.Error()
					f.focusField(i)
					return nil, false
				}
			}
		}
		f.err = err.Error()
		return nil, false
	}
	return out, true
}

func (f *form) submit(m *Model) tea.Cmd {
	params, ok := f.validate()
	if !ok {
		return nil
	}
	return m.startRun(startReq{workflow: f.wf.Name, params: params})
}

func (f *form) view(_ Model, w, h int) []string {
	lines := []string{titleStyle.Render("▌ Run " + f.wf.Name), dimStyle.Render("  * required · empty = default · tab next field")}
	if d := f.wf.Description; d != "" {
		lines[1] = dimStyle.Render("  " + oneLine(d))
	}
	lines = append(lines, "")
	head := len(lines)
	var body []string
	var from, to int
	for i, fd := range f.fields {
		label := fd.name
		if fd.p.Required {
			label += " *"
		}
		if fd.p.Default != "" {
			label += dimStyle.Render("  (default: " + oneLine(fd.p.Default) + ")")
		}
		start := len(body)
		body = append(body, cursorLine(i == f.cur, label))
		if fd.long {
			if tw := max(w-4, 8); tw != fd.ta.Width() {
				fd.ta.SetWidth(tw)
			}
			body = append(body, strings.Split(fd.ta.View(), "\n")...)
		} else {
			fd.ti.Width = max(w-6, 4)
			body = append(body, "  "+fd.ti.View())
		}
		if fd.err != "" {
			body = append(body, errStyle.Render("  ✗ "+fd.err))
		}
		if i == f.cur {
			from, to = start, len(body)
		}
		body = append(body, "")
	}
	if f.err != "" {
		body = append(body, errStyle.Render("  ✗ "+f.err))
	}
	room := max(h-head, 1)
	start := max(min(to-room, len(body)-room), 0)
	if from < start {
		start = from
	}
	for i := start; i < len(body) && len(lines) < h; i++ {
		lines = append(lines, ansi.Truncate(body[i], w, "…"))
	}
	return lines
}

func (f *form) help() ctxKeys {
	short := []key.Binding{hint("tab/shift+tab", "field"), keys.Send}
	switch fd := f.fields[f.cur]; {
	case fd.long:
		short = append(short, hint("enter", "newline"))
	case f.cur == len(f.fields)-1:
		short = append(short, hint("enter", "run"))
	default:
		short = append(short, hint("enter", "next"))
	}
	return ctxKeys{short: append(short, hint("esc", "back"))}
}
