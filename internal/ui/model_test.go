package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

type fakeBackend struct {
	wfs     []workflow.Workflow
	loadErr error
	runErr  error // returned with an empty run (e.g. bad params)
	failRun bool
	got     map[string]string
}

func (f *fakeBackend) Workflows() ([]workflow.Workflow, error) { return f.wfs, f.loadErr }

func (f *fakeBackend) Run(_ context.Context, name string, params map[string]string, on func(store.Run)) (store.Run, error) {
	f.got = params
	if f.runErr != nil {
		return store.Run{}, f.runErr
	}
	run := store.Run{ID: "r1", Workflow: name, Status: store.Running,
		Steps: []store.StepResult{{ID: "a", Status: store.Running}}}
	on(run)
	run.Steps[0] = store.StepResult{ID: "a", Status: store.Success, Output: "line1\nline2\n"}
	run.Status = store.Success
	if f.failRun {
		run.Steps[0].Status, run.Status, run.Error = store.Failed, store.Failed, `step "a" failed: boom`
	}
	on(run)
	return run, nil
}

func wfs(t *testing.T, ys ...string) []workflow.Workflow {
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
	plain  = "name: plain\ndescription: no params\nsteps: [{id: a, run: x}]"
	params = "name: withp\nparams: {issue: {required: true}, mode: {default: fast}}\nsteps: [{id: a, run: 'x {{.params.issue}} {{.params.mode}}'}]"
)

func press(m tea.Model, keys ...tea.KeyMsg) tea.Model {
	for _, k := range keys {
		m, _ = m.Update(k)
	}
	return m
}

func typeText(m tea.Model, s string) tea.Model {
	return press(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

var (
	enter = tea.KeyMsg{Type: tea.KeyEnter}
	down  = tea.KeyMsg{Type: tea.KeyDown}
	esc   = tea.KeyMsg{Type: tea.KeyEsc}
	bksp  = tea.KeyMsg{Type: tea.KeyBackspace}
)

// settle feeds the commands returned by Update back until the run is finished.
func settle(t *testing.T, m tea.Model, cmd tea.Cmd) tea.Model {
	t.Helper()
	for cmd != nil {
		m, cmd = m.Update(cmd())
	}
	return m
}

func newModel(t *testing.T, b *fakeBackend) tea.Model {
	t.Helper()
	m, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestNewLoadError(t *testing.T) {
	if _, err := New(&fakeBackend{loadErr: errors.New("bad yaml")}); err == nil {
		t.Error("expected load error")
	}
}

func TestListView(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain, params)})
	v := m.View()
	if !strings.Contains(v, "plain") || !strings.Contains(v, "no params") || !strings.Contains(v, "withp") {
		t.Errorf("view:\n%s", v)
	}
	if v := newModel(t, &fakeBackend{}).View(); !strings.Contains(v, "No workflows") {
		t.Errorf("empty view:\n%s", v)
	}
	// enter on empty list is a no-op
	m = press(newModel(t, &fakeBackend{}), enter)
	if m.(Model).screen != screenList {
		t.Error("should stay on list")
	}
}

func TestRunWithoutParams(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain)})
	m, cmd := m.Update(enter)
	m = settle(t, m, cmd)
	v := m.View()
	if !strings.Contains(v, "success") || !strings.Contains(v, "line2") {
		t.Errorf("run view:\n%s", v)
	}
	if !m.(Model).done {
		t.Error("run should be done")
	}
}

func TestParamsHappyPath(t *testing.T) {
	b := &fakeBackend{wfs: wfs(t, params)}
	m := newModel(t, b)
	m = press(m, enter)
	if !strings.Contains(m.View(), "issue") {
		t.Fatalf("params view:\n%s", m.View())
	}
	m = typeText(m, "42")
	m = press(m, enter) // -> mode, prefilled with default
	if !strings.Contains(m.View(), "fast") {
		t.Errorf("default missing:\n%s", m.View())
	}
	m = press(m, bksp, bksp, bksp, bksp, bksp) // clear more than present: must not panic
	m = typeText(m, "slow")
	m, cmd := m.Update(enter)
	settle(t, m, cmd)
	if b.got["issue"] != "42" || b.got["mode"] != "slow" {
		t.Errorf("params passed = %v", b.got)
	}
}

func TestParamsRequiredAndBack(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, params)})
	m = press(m, enter, enter) // empty required param
	if v := m.View(); !strings.Contains(v, "issue is required") {
		t.Errorf("want required error:\n%s", v)
	}
	m = press(m, esc)
	if m.(Model).screen != screenList || strings.Contains(m.View(), "required") {
		t.Errorf("esc should return to list and clear error:\n%s", m.View())
	}
}

func TestRunFailureShown(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain), failRun: true})
	m, cmd := m.Update(enter)
	m = settle(t, m, cmd)
	if v := m.View(); !strings.Contains(v, "failed") || !strings.Contains(v, "boom") {
		t.Errorf("failure not shown:\n%s", v)
	}
}

func TestRunStartError(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain), runErr: errors.New("cannot start")})
	m, cmd := m.Update(enter)
	m = settle(t, m, cmd)
	if v := m.View(); !strings.Contains(v, "cannot start") {
		t.Errorf("start error not shown:\n%s", v)
	}
}

func TestRunNavigationAndBack(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain)})
	m, cmd := m.Update(enter)
	m = settle(t, m, cmd)
	m = press(m, down, tea.KeyMsg{Type: tea.KeyUp}) // clamped, no panic
	m = press(m, esc)
	if m.(Model).screen != screenList {
		t.Error("esc should go back to list")
	}
}

func typeKey(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func TestQuit(t *testing.T) {
	for name, keys := range map[string][]tea.KeyMsg{
		"list q":        {typeKey("q")},
		"list ctrl+c":   {{Type: tea.KeyCtrlC}},
		"params ctrl+c": {enter, {Type: tea.KeyCtrlC}},
	} {
		m := newModel(t, &fakeBackend{wfs: wfs(t, params)})
		var cmd tea.Cmd
		for _, k := range keys {
			m, cmd = m.Update(k)
		}
		if cmd == nil {
			t.Errorf("%s: no cmd", name)
			continue
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%s: not a quit", name)
		}
	}
	// q on run screen
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain)})
	m, cmd := m.Update(enter)
	m = settle(t, m, cmd)
	if _, cmd = m.Update(typeKey("q")); cmd == nil {
		t.Error("q on run screen should quit")
	}
	// typing q in params is text, not quit
	m = newModel(t, &fakeBackend{wfs: wfs(t, params)})
	m = press(m, enter)
	if _, cmd = m.Update(typeKey("q")); cmd != nil {
		t.Error("q in params must be input")
	}
}

func TestIgnoresOtherMessages(t *testing.T) {
	m := newModel(t, &fakeBackend{wfs: wfs(t, plain)})
	if got, cmd := m.Update(tea.WindowSizeMsg{}); cmd != nil || got.View() != m.View() {
		t.Error("expected no-op")
	}
}

func TestTail(t *testing.T) {
	if got := tail("a\nb\nc\nd\n", 2); got != "…\nc\nd" {
		t.Errorf("tail = %q", got)
	}
}
