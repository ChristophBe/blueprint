package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/workflow"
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
	kEnter = tea.KeyMsg{Type: tea.KeyEnter}
	kEsc   = tea.KeyMsg{Type: tea.KeyEsc}
	kBksp  = tea.KeyMsg{Type: tea.KeyBackspace}
	kTab   = tea.KeyMsg{Type: tea.KeyTab}
	kUp    = tea.KeyMsg{Type: tea.KeyUp}
	kDown  = tea.KeyMsg{Type: tea.KeyDown}
)

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// feed sends keys to the input and returns the last request.
func feed(in *input, all []workflow.Workflow, keys ...tea.KeyMsg) (req *startReq) {
	for _, k := range keys {
		if r := in.key(k, all); r != nil {
			req = r
		}
	}
	return req
}

func names(in input) []string {
	var out []string
	for _, w := range in.matches {
		out = append(out, w.Name)
	}
	return out
}

func TestIdleIgnoresPlainTyping(t *testing.T) {
	var in input
	all := parse(t, wfPlain)
	if req := feed(&in, all, runes("hello"), kEnter, kEsc); req != nil || in.mode != modeIdle || in.text != "" {
		t.Errorf("idle must ignore text: %+v", in)
	}
}

func TestPickerFiltersAndOrders(t *testing.T) {
	all := parse(t, wfPlain, wfFlow, wfFlaky)
	var in input
	feed(&in, all, runes("/"))
	if in.mode != modePicker || len(in.matches) != 3 {
		t.Fatalf("after /: %+v", names(in))
	}
	feed(&in, all, runes("flow"))
	// exact match first, then prefix, then substring
	if got := names(in); len(got) != 2 || got[0] != "flow" || got[1] != "flaky-flow" {
		t.Errorf("matches = %v", got)
	}
	feed(&in, all, kBksp, kBksp, kBksp, kBksp) // "/" left
	if in.mode != modePicker || len(in.matches) != 3 {
		t.Errorf("back to all: %v", names(in))
	}
	feed(&in, all, kBksp) // removes "/"
	if in.mode != modeIdle {
		t.Errorf("mode = %v, want idle", in.mode)
	}
}

func TestPickerSelectAndComplete(t *testing.T) {
	all := parse(t, wfPlain, wfFlow)
	var in input
	feed(&in, all, runes("/"), kDown, kDown, kDown) // clamped to last
	if in.sel != 1 {
		t.Errorf("sel = %d", in.sel)
	}
	feed(&in, all, kUp, kUp)
	if in.sel != 0 {
		t.Errorf("sel = %d", in.sel)
	}
	feed(&in, all, kDown, kTab)
	if in.text != "/flow" || in.matches[0].Name != "flow" {
		t.Errorf("tab complete: text %q", in.text)
	}
}

func TestPickerErrorsAndEsc(t *testing.T) {
	all := parse(t, wfPlain)
	var in input
	feed(&in, all, runes("/zzz"), kEnter)
	if in.err == "" || in.mode != modePicker {
		t.Errorf("no match must show an error: %+v", in)
	}
	feed(&in, all, kBksp) // typing clears the error
	if in.err != "" {
		t.Errorf("err = %q", in.err)
	}
	feed(&in, all, kTab) // nothing to complete: no panic
	feed(&in, all, kEsc)
	if in.mode != modeIdle || in.text != "" {
		t.Errorf("esc must reset: %+v", in)
	}
}

func TestWorkflowWithoutInputsStartsImmediately(t *testing.T) {
	all := parse(t, wfPlain)
	var in input
	req := feed(&in, all, runes("/plain"), kEnter)
	if req == nil || req.workflow != "plain" || len(req.params) != 0 || in.mode != modeIdle {
		t.Errorf("req = %+v mode %v", req, in.mode)
	}
}

func TestParamsCollectedWithDefaults(t *testing.T) {
	all := parse(t, wfFlow)
	var in input
	feed(&in, all, runes("/flow"), kEnter)
	if in.mode != modeParams {
		t.Fatalf("mode = %v", in.mode)
	}
	// params are asked in alphabetical order: issue (required), mode (default fast)
	if n, _ := in.param(); n != "issue" {
		t.Fatalf("first param = %s", n)
	}
	feed(&in, all, runes("TestFoo"), kEnter)
	if n, p := in.param(); n != "mode" || p.Default != "fast" || in.text != "" {
		t.Fatalf("second param = %s %+v text %q", n, p, in.text)
	}
	req := feed(&in, all, kEnter) // empty = default
	if req == nil || req.params["issue"] != "TestFoo" || req.params["mode"] != "fast" {
		t.Errorf("req = %+v", req)
	}
	if in.mode != modeIdle {
		t.Error("input must reset after start")
	}
}

func TestParamsTypedValueReplacesDefault(t *testing.T) {
	all := parse(t, wfFlow)
	var in input
	req := feed(&in, all, runes("/flow"), kEnter, runes("a b"), tea.KeyMsg{Type: tea.KeySpace}, runes("c"), kEnter, runes("slow"), kBksp, kEnter)
	if req == nil || req.params["issue"] != "a b c" || req.params["mode"] != "slo" {
		t.Errorf("req = %+v", req)
	}
}

func TestParamsRequiredAndEsc(t *testing.T) {
	all := parse(t, wfFlow)
	var in input
	feed(&in, all, runes("/flow"), kEnter, kEnter)
	if in.err != "issue is required" || in.idx != 0 {
		t.Fatalf("err = %q idx = %d", in.err, in.idx)
	}
	feed(&in, all, kBksp) // backspace on empty text must not panic
	feed(&in, all, runes("x"), kEnter)
	if in.err != "" || in.idx != 1 {
		t.Errorf("err must clear: %q idx %d", in.err, in.idx)
	}
	feed(&in, all, kEsc)
	if in.mode != modeIdle || in.values != nil {
		t.Errorf("esc must abort: %+v", in)
	}
}
