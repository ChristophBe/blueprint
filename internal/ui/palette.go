package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/workflow"
)

// palette is the workflow picker: a filter field, the matching workflows and
// a preview of the highlighted one.
type palette struct {
	all     []workflow.Workflow
	in      textinput.Model
	matches []workflow.Workflow
	sel     int
}

func newPalette(all []workflow.Workflow) *palette {
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "filter workflows"
	in.Focus()
	p := &palette{all: all, in: in}
	p.refilter()
	return p
}

// filterWorkflows lists the workflows matching q: exact name first, then
// prefix, substring, and finally letters in order (fuzzy).
func filterWorkflows(all []workflow.Workflow, q string) []workflow.Workflow {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []workflow.Workflow
	for pass := 0; pass < 4; pass++ {
		for _, w := range all {
			n := strings.ToLower(w.Name)
			ok := false
			switch pass {
			case 0:
				ok = n == q
			case 1:
				ok = n != q && strings.HasPrefix(n, q)
			case 2:
				ok = !strings.HasPrefix(n, q) && strings.Contains(n, q)
			case 3:
				ok = !strings.Contains(n, q) && subsequence(n, q)
			}
			if ok {
				out = append(out, w)
			}
		}
	}
	return out
}

func subsequence(s, sub string) bool {
	rs := []rune(sub)
	i := 0
	for _, r := range s {
		if i < len(rs) && r == rs[i] {
			i++
		}
	}
	return i == len(rs)
}

func (p *palette) refilter() {
	p.matches = filterWorkflows(p.all, p.in.Value())
	p.sel = 0
}

func (p *palette) update(m *Model, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	switch k.String() {
	case "esc":
		m.pop()
	case "up", "ctrl+p":
		p.sel = max(p.sel-1, 0)
	case "down", "ctrl+n":
		p.sel = max(min(p.sel+1, len(p.matches)-1), 0)
	case "tab":
		if len(p.matches) > 0 {
			p.in.SetValue(p.matches[p.sel].Name)
			p.in.CursorEnd()
			p.refilter()
		}
	case "enter":
		if len(p.matches) == 0 {
			return nil
		}
		wf := p.matches[p.sel]
		if len(wf.ParamNames()) == 0 {
			return m.startRun(startReq{workflow: wf.Name, params: map[string]string{}})
		}
		m.push(newForm(wf, nil)) // the palette stays below: esc in the form comes back to it
	default:
		before := p.in.Value()
		p.in, _ = p.in.Update(k)
		if p.in.Value() != before {
			p.refilter()
		}
	}
	return nil
}

// paramSummary is one line per param: name, required marker, default.
func paramSummary(wf workflow.Workflow) []string {
	var out []string
	for _, n := range wf.ParamNames() {
		p := wf.Params[n]
		s := n
		switch {
		case p.Required && p.Default == "":
			s += " * (required)"
		case p.Default != "":
			s += " = " + oneLine(p.Default)
		default:
			s += " (optional)"
		}
		out = append(out, s)
	}
	return out
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func (p *palette) view(_ Model, w, h int) []string {
	p.in.Width = max(w-4, 4)
	lines := []string{titleStyle.Render("▌ Start a workflow"), p.in.View(), ""}
	if len(p.all) == 0 {
		return append(lines, dimStyle.Render("No workflows found in .blueprint/workflows/"))
	}
	if len(p.matches) == 0 {
		return append(lines, errStyle.Render("no workflow matches “"+p.in.Value()+"”"))
	}
	room := max(h-len(lines), 1)
	listW := w
	side := w >= 70
	if side {
		listW = w / 2
	}
	start := max(p.sel-room+1, 0)
	var list []string
	for i := start; i < len(p.matches) && len(list) < room; i++ {
		wf := p.matches[i]
		line := wf.Name
		if !side && wf.Description != "" {
			line += dimStyle.Render("  " + oneLine(wf.Description))
		}
		list = append(list, fit(cursorLine(i == p.sel, line), listW))
	}
	if !side {
		return append(lines, list...)
	}
	prev := p.preview(p.matches[p.sel], w-listW-3)
	for i := 0; i < max(len(list), len(prev)) && len(lines) < h; i++ {
		lines = append(lines, fit(at(list, i), listW)+dimStyle.Render(" │ ")+at(prev, i))
	}
	return lines
}

func (p *palette) preview(wf workflow.Workflow, w int) []string {
	w = max(w, 1)
	lines := []string{titleStyle.Render(ansi.Truncate(wf.Name, w, "…"))}
	if wf.Description != "" {
		lines = append(lines, strings.Split(ansi.Wrap(oneLine(wf.Description), w, ""), "\n")...)
	}
	lines = append(lines, "", dimStyle.Render(fmt.Sprintf("%s · %d steps", plural(len(wf.Params), "param", "params"), len(wf.Steps))))
	for _, s := range paramSummary(wf) {
		lines = append(lines, "  "+ansi.Truncate(s, max(w-2, 1), "…"))
	}
	return lines
}

func (p *palette) help() ctxKeys {
	return ctxKeys{short: []key.Binding{
		hint("↑/↓", "choose"), hint("tab", "complete"),
		keys.Select, keys.Close,
	}}
}
