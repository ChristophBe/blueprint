package ui

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func names(p *palette) []string {
	var out []string
	for _, w := range p.matches {
		out = append(out, w.Name)
	}
	return out
}

func TestPaletteFiltersAndOrders(t *testing.T) {
	all := parse(t, wfPlain, wfFlow, wfFlaky)
	p := newPalette(all)
	if len(p.matches) != 3 {
		t.Fatalf("all: %v", names(p))
	}
	m := &Model{overlays: []overlay{p}}
	p.update(m, runes("flow"))
	// exact match first, then prefix, then substring
	if got := names(p); len(got) != 2 || got[0] != "flow" || got[1] != "flaky-flow" {
		t.Errorf("matches = %v", got)
	}
	for i := 0; i < 4; i++ {
		p.update(m, kBksp)
	}
	if len(p.matches) != 3 {
		t.Errorf("back to all: %v", names(p))
	}
	p.update(m, runes("pln")) // letters in order
	if got := names(p); len(got) != 1 || got[0] != "plain" {
		t.Errorf("fuzzy = %v", got)
	}
}

func TestPaletteSelectCompleteAndPreview(t *testing.T) {
	d := newDriver(t, newBackend(parse(t, wfPlain, wfFlow)))
	d.typ("n")
	d.keys(kDown, kDown, kDown) // clamped to the last
	p := d.model().top().(*palette)
	if p.sel != 1 {
		t.Errorf("sel = %d", p.sel)
	}
	v := d.m.View()
	for _, want := range []string{"issue * (required)", "mode = fast", "2 params"} {
		if !strings.Contains(v, want) {
			t.Errorf("preview lacks %q:\n%s", want, v)
		}
	}
	d.keys(kUp)
	if v := d.m.View(); !strings.Contains(v, "no inputs") {
		t.Errorf("description missing:\n%s", v)
	}
	d.keys(kDown, kTab) // complete the name
	if p.in.Value() != "flow" || len(p.matches) != 1 {
		t.Errorf("tab complete: %q %v", p.in.Value(), names(p))
	}
}

func TestSlashOpensPaletteExceptInRunsPane(t *testing.T) {
	b := newBackend(parse(t, wfPlain))
	b.past = []store.Run{{ID: "old", Workflow: "plain", Status: store.Success}}
	d := newDriver(t, b)
	d.typ("/") // the runs pane has the focus: filter
	if !d.model().filtering || d.model().top() != nil {
		t.Fatal("/ in the runs pane must filter")
	}
	d.keys(kEsc, kTab)
	d.typ("/") // steps pane: palette
	if _, ok := d.model().top().(*palette); !ok {
		t.Error("/ elsewhere must open the palette")
	}
}

func TestWorkflowWithoutParamsStartsImmediately(t *testing.T) {
	b := newBackend(parse(t, wfPlain))
	d := newDriver(t, b)
	d.start("plain")
	d.untilRun("plain-1")
	if len(d.model().overlays) != 0 {
		t.Error("palette must close")
	}
}

func openForm(t *testing.T, ys ...string) (*driver, *form) {
	t.Helper()
	d := newDriver(t, newBackend(parse(t, ys...)))
	d.start("flow")
	f, ok := d.model().top().(*form)
	if !ok {
		t.Fatalf("no form:\n%s", d.m.View())
	}
	return d, f
}

func TestFormShowsAllParamsWithDefaults(t *testing.T) {
	d, f := openForm(t, wfFlow)
	if len(f.fields) != 2 || f.fields[0].name != "issue" || f.fields[1].name != "mode" {
		t.Fatalf("fields = %+v", f.fields)
	}
	v := d.m.View()
	for _, want := range []string{"issue *", "mode", "(default: fast)", "fast"} {
		if !strings.Contains(v, want) {
			t.Errorf("form lacks %q:\n%s", want, v)
		}
	}
}

func TestFormTypedValueReplacesDefaultAndNavigatesBack(t *testing.T) {
	d, f := openForm(t, wfFlow)
	d.typ("a b c")
	d.keys(kTab)
	d.typ("slow")
	d.keys(kBksp)
	d.keys(kShiftTab) // back to issue: the value is kept
	if f.fields[0].value() != "a b c" || f.cur != 0 {
		t.Errorf("issue = %q cur %d", f.fields[0].value(), f.cur)
	}
	d.keys(kDown, kEnter) // down to mode, enter on the last field runs
	d.untilRun("flow-1")
	if got := d.model().runs[0].run.Params; got["issue"] != "a b c" || got["mode"] != "slo" {
		t.Errorf("params = %v", got)
	}
}

func TestFormRequiredAndInlineErrors(t *testing.T) {
	d, f := openForm(t, wfFlow)
	d.keys(kCtrlS)
	if f.fields[0].err != `missing required param "issue"` || len(d.model().runs) != 0 {
		t.Fatalf("err = %q runs = %d", f.fields[0].err, len(d.model().runs))
	}
	d.keys(kTab) // the error stays until the field is edited
	d.keys(kShiftTab)
	d.typ("x")
	if f.fields[0].err != "" {
		t.Errorf("err must clear on edit: %q", f.fields[0].err)
	}
	d.keys(kBksp, kTab, kCtrlS) // empty again, focus jumps back to the invalid field
	if f.cur != 0 || f.fields[0].err == "" {
		t.Errorf("cur = %d err = %q", f.cur, f.fields[0].err)
	}
}

func TestFormLongParamIsMultiLine(t *testing.T) {
	const wfPrompt = "name: flow\nparams: {prompt: {required: true, multiline: true}, base: {default: main}}\nsteps: [{id: a, run: x}]"
	d, f := openForm(t, wfPrompt)
	if !f.fields[1].long || f.fields[0].long { // base, prompt
		t.Fatalf("long = %v %v", f.fields[0].long, f.fields[1].long)
	}
	d.typ("x")
	d.keys(kTab) // base -> prompt (wraps to first: base is first alphabetically)
	if f.cur != 1 {
		t.Fatalf("cur = %d", f.cur)
	}
	d.typ("line1")
	d.keys(kEnter) // a new line in a textarea, not "run"
	d.typ("line2")
	if len(d.model().runs) != 0 || f.fields[1].value() != "line1\nline2" {
		t.Fatalf("value = %q", f.fields[1].value())
	}
	d.keys(kCtrlS)
	d.untilRun("flow-1")
	if got := d.model().runs[0].run.Params["prompt"]; got != "line1\nline2" {
		t.Errorf("prompt = %q", got)
	}
}

func TestRerunPrefillsTheFormFromTheRun(t *testing.T) {
	b := newBackend(parse(t, wfFlow, wfPlain))
	b.past = []store.Run{
		{ID: "old-1", Workflow: "flow", Status: store.Failed, Params: map[string]string{"issue": "42", "mode": "slow"}},
		{ID: "old-2", Workflow: "plain", Status: store.Success},
		{ID: "old-3", Workflow: "gone", Status: store.Success},
	}
	d := newDriver(t, b)
	d.typ("r")
	f, ok := d.model().top().(*form)
	if !ok || f.fields[0].value() != "42" || f.fields[1].value() != "slow" {
		t.Fatalf("form = %+v", d.model().top())
	}
	d.keys(kEsc) // no palette below: closes
	if d.model().top() != nil {
		t.Error("esc must close a rerun form")
	}
	d.typ("r")
	d.keys(kCtrlS)
	d.untilRun("flow-1")
	if got := d.model().runs[0].run.Params; got["issue"] != "42" || got["mode"] != "slow" {
		t.Errorf("params = %v", got)
	}
	// a run without params starts at once; a missing workflow is reported
	d.keys(kShiftTab)
	d.typ("G")
	d.typ("k") // old-2 (plain)
	d.typ("r")
	d.untilRun("plain-2")
	d.keys(kShiftTab) // starting a run focuses its steps
	d.typ("G")
	d.typ("r")
	if v := d.m.View(); !strings.Contains(v, "workflow gone not found") {
		t.Errorf("view:\n%s", v)
	}
}
