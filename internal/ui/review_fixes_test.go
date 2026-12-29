package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

func TestResolveParamsErrorsAreTyped(t *testing.T) {
	w := parse(t, "name: w\nparams: {a: {default: x}, ab: {required: true}}\nsteps: [{id: s, run: x}]")[0]
	_, err := w.ResolveParams(nil)
	var pe *workflow.ParamError
	if !errors.As(err, &pe) || pe.Param != "ab" || pe.Unknown {
		t.Fatalf("err = %#v", err)
	}
	_, err = w.ResolveParams(map[string]string{"ab": "1", "zz": "1"})
	if !errors.As(err, &pe) || pe.Param != "zz" || !pe.Unknown {
		t.Fatalf("err = %#v", err)
	}
}

func TestFormErrorLandsOnTheNamedField(t *testing.T) {
	// "a" is a substring of "ab": the error of "ab" must not land on "a"
	wf := parse(t, "name: flow\nparams: {a: {default: x}, ab: {required: true}}\nsteps: [{id: s, run: x}]")[0]
	f := newForm(wf, nil)
	if _, ok := f.validate(); ok {
		t.Fatal("ab is required")
	}
	if f.fields[0].err != "" || f.fields[1].err == "" || f.cur != 1 {
		t.Errorf("errs = %q %q cur %d", f.fields[0].err, f.fields[1].err, f.cur)
	}
}

func TestFormDefaultRequiredOverrideAndPrefill(t *testing.T) {
	wf := parse(t, wfFlow)[0] // issue (required), mode (default fast)
	f := newForm(wf, nil)
	f.fields[0].ti.SetValue("7")
	out, ok := f.validate()
	if !ok || out["issue"] != "7" || out["mode"] != "fast" {
		t.Fatalf("empty = default: %v %v", out, ok)
	}
	f.fields[1].ti.SetValue("slow")
	if out, _ := f.validate(); out["mode"] != "slow" {
		t.Errorf("typed value must override the default: %v", out)
	}
	f = newForm(wf, map[string]string{"issue": "3", "mode": "x"})
	if f.fields[0].value() != "3" || f.fields[1].value() != "x" {
		t.Errorf("prefill = %q %q", f.fields[0].value(), f.fields[1].value())
	}
	f.fields[0].ti.SetValue("")
	if _, ok := f.validate(); ok {
		t.Error("required must fail when empty")
	}
}

func TestMultilineIsExplicit(t *testing.T) {
	if isLong(workflow.Param{}) || !isLong(workflow.Param{Multiline: true}) || !isLong(workflow.Param{Default: "a\nb"}) {
		t.Error("isLong must follow the hint and newline defaults")
	}
	wf := parse(t, "name: f\nparams: {prompt_id: {}, text: {multiline: true}}\nsteps: [{id: s, run: x}]")[0]
	f := newForm(wf, nil)
	if f.fields[0].long || !f.fields[1].long { // prompt_id, text
		t.Errorf("long = %v %v", f.fields[0].long, f.fields[1].long)
	}
}

func TestSelectionFollowsStatusFilterInSync(t *testing.T) {
	m, rv := liveModel(t, runningRun(now()))
	other := &runView{key: 5, run: store.Run{ID: "old", Workflow: "x", Status: store.Success}}
	m.runs = append(m.runs, other)
	m.statusFilter = 4 // success
	m.sel = 0          // a hidden run is selected
	m.sync()
	if m.runs[m.sel] != other || m.selected() != other {
		t.Errorf("sync must move the selection to a shown run")
	}
	_ = rv
}

func TestHiddenRunIsNeverSelected(t *testing.T) {
	m, _ := liveModel(t, runningRun(now()))
	m.statusFilter = 3 // failed: nothing matches
	m.sync()
	if m.selected() != nil {
		t.Fatal("no run is shown, none may be selected")
	}
	if nm, _ := m.rerun(); len(nm.overlays) != 0 {
		t.Error("rerun must not act on a hidden run")
	}
	m.askCancel()
	if len(m.overlays) != 0 {
		t.Error("cancel must not act on a hidden run")
	}
}

func TestStatusFilterCyclesThroughSuccess(t *testing.T) {
	found := false
	for _, s := range statusFilters {
		found = found || s == "success"
	}
	if !found {
		t.Errorf("filters = %v", statusFilters)
	}
}

func TestTypedKeysAreTextInOverlays(t *testing.T) {
	const typed = "qn?xr"
	feed := func(tm tea.Model) tea.Model {
		for _, r := range typed {
			tm, _ = tm.Update(runes(string(r)))
		}
		return tm
	}
	t.Run("palette", func(t *testing.T) {
		m, err := New(newBackend(parse(t, wfFlow)))
		if err != nil {
			t.Fatal(err)
		}
		m.workflows = parse(t, wfFlow)
		tm, _ := tea.Model(m).Update(runes("n"))
		tm = feed(tm)
		p, ok := tm.(Model).top().(*palette)
		if !ok || p.in.Value() != typed {
			t.Fatalf("palette filter = %v", tm.(Model).top())
		}
	})
	t.Run("form", func(t *testing.T) {
		d, f := openForm(t, wfFlow)
		d.model()
		for _, r := range typed {
			d.typ(string(r))
		}
		if f.fields[0].value() != typed || d.model().top() != overlay(f) {
			t.Errorf("value = %q", f.fields[0].value())
		}
	})
	t.Run("gate", func(t *testing.T) {
		m, _ := liveModel(t, gateRun("a", "A?", store.Waiting))
		tm := feed(open(m))
		g, ok := tm.(Model).top().(*gateOverlay)
		if !ok || g.ta.Value() != typed {
			t.Fatalf("answer = %v", tm.(Model).top())
		}
	})
}

func TestGateKeepsAnswerBoxOnSmallScreens(t *testing.T) {
	for _, size := range [][2]int{{50, 10}, {20, 8}} {
		m, _ := liveModel(t, gateRun("a", strings.Repeat("a long question ", 20), store.Waiting))
		tm := tea.Model(open(m))
		tm, _ = tm.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		tm, _ = tm.Update(runes("typed"))
		v := tm.View()
		if !strings.Contains(v, "typed") {
			t.Errorf("%v: the answer box is hidden:\n%s", size, v)
		}
		if n := len(strings.Split(v, "\n")); n != size[1] {
			t.Errorf("%v: %d lines", size, n)
		}
	}
}

func TestGateWrapIsCached(t *testing.T) {
	m, _ := liveModel(t, gateRun("a", "line\nline\nline", store.Waiting))
	m.width, m.height = 80, 24
	tm := tea.Model(open(m))
	g := tm.(Model).top().(*gateOverlay)
	tm.View()
	g.q.SetContent("changed behind the cache")
	tm.View() // same width and text: not wrapped again
	if g.q.TotalLineCount() != 1 {
		t.Error("the question was wrapped again on an unchanged frame")
	}
}

func TestGateSendOnChangedQuestionSaysSo(t *testing.T) {
	m, rv := liveModel(t, gateRun("a", "A?", store.Waiting))
	tm := open(m)
	g := tm.top().(*gateOverlay)
	rv.run = gateRun("b", "B?", store.Waiting)
	g.send(&tm, rv, store.Answer{Text: "x"})
	if g.err != "question changed" {
		t.Errorf("err = %q", g.err)
	}
}
