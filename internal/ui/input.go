package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/workflow"
)

type mode int

const (
	modeIdle   mode = iota // nothing typed; "/" opens the picker
	modePicker             // choosing a workflow: "/he"
	modeParams             // collecting the inputs (params) of the chosen workflow
)

// startReq is returned once a workflow and all its inputs are chosen.
type startReq struct {
	workflow string
	params   map[string]string
}

// input is the state machine behind the input box. It performs no I/O.
type input struct {
	mode mode
	text string
	err  string

	matches []workflow.Workflow // picker
	sel     int

	wf     workflow.Workflow // params
	names  []string
	idx    int
	values map[string]string
}

func (in *input) reset() { *in = input{} }

// key handles one key press and returns a request when a run should start.
func (in *input) key(k tea.KeyMsg, all []workflow.Workflow) *startReq {
	if k.Type == tea.KeyEsc {
		in.reset()
		return nil
	}
	switch in.mode {
	case modePicker:
		return in.pickerKey(k, all)
	case modeParams:
		return in.paramKey(k)
	}
	if t := string(k.Runes); k.Type == tea.KeyRunes && strings.HasPrefix(t, "/") { // also a pasted "/flow"
		in.mode, in.text = modePicker, t
		in.filter(all)
	}
	return nil
}

// filter lists workflows matching the text after "/": exact, prefix, then substring.
func (in *input) filter(all []workflow.Workflow) {
	q := strings.ToLower(strings.TrimPrefix(in.text, "/"))
	in.matches, in.sel, in.err = nil, 0, ""
	for pass := 0; pass < 3; pass++ {
		for _, w := range all {
			n := strings.ToLower(w.Name)
			ok := (pass == 0 && n == q) || (pass == 1 && n != q && strings.HasPrefix(n, q)) ||
				(pass == 2 && !strings.HasPrefix(n, q) && strings.Contains(n, q))
			if ok {
				in.matches = append(in.matches, w)
			}
		}
	}
}

func (in *input) pickerKey(k tea.KeyMsg, all []workflow.Workflow) *startReq {
	switch k.Type {
	case tea.KeyUp:
		in.sel = max(in.sel-1, 0)
	case tea.KeyDown:
		in.sel = max(min(in.sel+1, len(in.matches)-1), 0)
	case tea.KeyTab:
		if len(in.matches) > 0 {
			in.text = "/" + in.matches[in.sel].Name
			in.filter(all)
		}
	case tea.KeyBackspace:
		in.text = dropLast(in.text)
		if in.text == "" {
			in.reset()
			return nil
		}
		in.filter(all)
	case tea.KeyRunes:
		in.text += string(k.Runes)
		in.filter(all)
	case tea.KeyEnter:
		if len(in.matches) == 0 {
			in.err = "no workflow matches " + in.text
			return nil
		}
		return in.choose(in.matches[in.sel])
	}
	return nil
}

func (in *input) choose(wf workflow.Workflow) *startReq {
	names := wf.ParamNames()
	if len(names) == 0 {
		in.reset()
		return &startReq{workflow: wf.Name, params: map[string]string{}}
	}
	*in = input{mode: modeParams, wf: wf, names: names, values: map[string]string{}}
	return nil
}

// param returns the name and declaration of the input being asked for.
func (in *input) param() (string, workflow.Param) {
	n := in.names[in.idx]
	return n, in.wf.Params[n]
}

func (in *input) paramKey(k tea.KeyMsg) *startReq {
	switch k.Type {
	case tea.KeyBackspace:
		in.text = dropLast(in.text)
	case tea.KeyRunes:
		in.text += string(k.Runes)
	case tea.KeySpace:
		in.text += " "
	case tea.KeyEnter:
		name, p := in.param()
		v := in.text
		if v == "" {
			v = p.Default
		}
		if v == "" && p.Required {
			in.err = name + " is required"
			return nil
		}
		in.values[name], in.text, in.err = v, "", ""
		if in.idx++; in.idx == len(in.names) {
			req := &startReq{workflow: in.wf.Name, params: in.values}
			in.reset()
			return req
		}
	}
	return nil
}

func dropLast(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return string(r[:len(r)-1])
}
