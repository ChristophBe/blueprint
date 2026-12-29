package ui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/workflow"
)

func parse(t *testing.T, ys ...string) []workflow.Workflow {
	t.Helper()
	var out []workflow.Workflow
	for _, y := range ys {
		w, err := workflow.Parse([]byte(y))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, w)
	}
	return out
}

const (
	wfPlain = "name: plain\ndescription: no inputs\nsteps: [{id: a, run: x}]"
	wfFlow  = "name: flow\nparams: {issue: {required: true}, mode: {default: fast}}\nsteps: [{id: a, run: 'x {{.params.issue}} {{.params.mode}}'}]"
	wfFlaky = "name: flaky-flow\nsteps: [{id: a, run: x}]"
)

var (
	kEnter    = tea.KeyMsg{Type: tea.KeyEnter}
	kAltEnter = tea.KeyMsg{Type: tea.KeyEnter, Alt: true}
	kEsc      = tea.KeyMsg{Type: tea.KeyEsc}
	kBksp     = tea.KeyMsg{Type: tea.KeyBackspace}
	kTab      = tea.KeyMsg{Type: tea.KeyTab}
	kShiftTab = tea.KeyMsg{Type: tea.KeyShiftTab}
	kUp       = tea.KeyMsg{Type: tea.KeyUp}
	kDown     = tea.KeyMsg{Type: tea.KeyDown}
	kCtrlS    = tea.KeyMsg{Type: tea.KeyCtrlS}
	kCtrlC    = tea.KeyMsg{Type: tea.KeyCtrlC}
	kCtrlX    = tea.KeyMsg{Type: tea.KeyCtrlX}
	kPgUp     = tea.KeyMsg{Type: tea.KeyPgUp}
	kPgDown   = tea.KeyMsg{Type: tea.KeyPgDown}
)

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// untilRun waits until a run with this id has been reported by the backend.
func (d *driver) untilRun(id string) {
	d.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		for _, rv := range d.model().runs {
			if rv.run.ID == id {
				return
			}
		}
		select {
		case msg := <-d.msgs:
			d.send(msg)
		case <-deadline:
			d.t.Fatalf("run %s not started, view:\n%s", id, d.m.View())
		}
	}
}

// open syncs the model so that the dock of a waiting run opens (Update does
// it after every message it handles).
func open(m Model) Model {
	m.sync()
	return m
}

// start opens the palette, picks the workflow and fills the form with the
// values (in the order of the params; "" keeps the default), then runs it.
func (d *driver) start(name string, values ...string) {
	d.t.Helper()
	d.typ("n")
	d.typ(name)
	d.keys(kEnter)
	if len(values) == 0 {
		return
	}
	for i, v := range values {
		if v != "" {
			d.typ(v)
		}
		if i < len(values)-1 {
			d.keys(kTab)
		}
	}
	d.keys(kCtrlS)
}
