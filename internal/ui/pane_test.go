package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristophBe/blueprint/internal/store"
)

// numbered is a stored run whose first step has n lines of output.
func numbered(n int) store.Run {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, fmt.Sprintf("line %03d", i))
	}
	return store.Run{ID: "old", Workflow: "big", Status: store.Success, Started: time.Now(), Steps: []store.StepResult{
		{ID: "first", Status: store.Success, Output: strings.Join(out, "\n")},
		{ID: "second", Status: store.Success, Output: "second out"},
	}}
}

func storedDriver(t *testing.T, runs ...store.Run) *driver {
	t.Helper()
	b := newBackend(parse(t, wfPlain, wfFlow))
	b.past = runs
	return newDriver(t, b)
}

func TestFocusRingAndPaneKeys(t *testing.T) {
	d := storedDriver(t, numbered(5), store.Run{ID: "old2", Workflow: "other", Status: store.Success})
	if d.model().focus != focusRuns {
		t.Fatalf("focus = %v", d.model().focus)
	}
	d.keys(kTab)
	d.keys(kTab)
	if d.model().focus != focusOutput {
		t.Errorf("focus = %v, want output", d.model().focus)
	}
	d.keys(kTab)
	if d.model().focus != focusRuns {
		t.Error("tab must wrap around")
	}
	d.keys(kShiftTab)
	if d.model().focus != focusOutput {
		t.Error("shift+tab goes back")
	}
	d.typ("h")
	d.keys(tea.KeyMsg{Type: tea.KeyLeft})
	if d.model().focus != focusRuns {
		t.Errorf("h/left must move focus left, got %v", d.model().focus)
	}
	d.typ("l")
	d.keys(tea.KeyMsg{Type: tea.KeyRight})
	if d.model().focus != focusOutput {
		t.Errorf("l/right must move focus right, got %v", d.model().focus)
	}
	// the title of the focused pane is marked, not only coloured
	if v := ansi.Strip(d.m.View()); !strings.Contains(v, "▶ output") || strings.Contains(v, "▶ runs") {
		t.Errorf("focus marker:\n%s", v)
	}
	// j/k act in the focused pane: runs move the selection, steps the cursor
	d.keys(kShiftTab, kShiftTab) // runs
	d.typ("j")
	if d.model().sel != 1 {
		t.Errorf("sel = %d", d.model().sel)
	}
	d.typ("k")
	d.keys(kTab)
	d.typ("j")
	if d.model().selected().cursor != 1 || d.model().sel != 0 {
		t.Errorf("cursor = %d sel = %d", d.model().selected().cursor, d.model().sel)
	}
}

func TestOutputScrollsAndFullScreen(t *testing.T) {
	d := storedDriver(t, numbered(200))
	d.send(tea.WindowSizeMsg{Width: 120, Height: 20})
	d.keys(kTab, kTab) // output
	v := d.m.View()
	if !strings.Contains(v, "line 001") || strings.Contains(v, "line 100") {
		t.Fatalf("output must start at the top of a stored step:\n%s", v)
	}
	d.keys(kPgDown)
	if v := d.m.View(); strings.Contains(v, "line 001") || !strings.Contains(v, "line 02") {
		t.Errorf("pgdn:\n%s", v)
	}
	d.typ("G")
	if v := d.m.View(); !strings.Contains(v, "line 200") || !strings.Contains(v, "100%") {
		t.Errorf("G:\n%s", v)
	}
	d.typ("g")
	if v := d.m.View(); !strings.Contains(v, "line 001") {
		t.Errorf("g:\n%s", v)
	}
	d.typ("j")
	d.typ("j")
	if d.model().vp.YOffset != 2 {
		t.Errorf("offset = %d", d.model().vp.YOffset)
	}
	d.send(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	if d.model().vp.YOffset != 5 {
		t.Errorf("wheel offset = %d", d.model().vp.YOffset)
	}
	d.send(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}) // clicks are ignored
	if d.model().vp.YOffset != 5 {
		t.Error("only the wheel is used")
	}

	// full screen: the output alone, esc leaves
	d.keys(kEnter)
	if !d.model().full {
		t.Fatal("enter must open the full-screen output")
	}
	v = d.m.View()
	if strings.Contains(v, "runs") && strings.Contains(v, "│") {
		t.Errorf("panes must be hidden:\n%s", v)
	}
	if lines := strings.Split(v, "\n"); len(lines) != 20 || !strings.Contains(v, "esc back") {
		t.Errorf("full view: %d lines\n%s", len(lines), v)
	}
	d.keys(kPgDown)
	d.keys(kEsc)
	if d.model().full {
		t.Error("esc must leave the full-screen output")
	}
}

func TestOutputTailsLiveStepUntilScrolledAndFollowKeyResumes(t *testing.T) {
	base := fixClock(t)
	run := runningRun(base)
	var out []string
	for i := 0; i < 100; i++ {
		out = append(out, fmt.Sprintf("out %03d", i))
	}
	run.Steps[1].Output = strings.Join(out, "\n")
	m, rv := liveModel(t, run)
	m.width, m.height = 120, 20
	m.focus = focusOutput
	tm := tea.Model(m)
	update := func(msg tea.Msg) { tm, _ = tm.Update(msg) }
	update(runMsg{key: 1, run: run})
	if v := tm.View(); !strings.Contains(v, "out 099") || !strings.Contains(v, "⇣ following") {
		t.Fatalf("live output must tail:\n%s", v)
	}
	// new output keeps tailing while at the bottom
	more := runningRun(base)
	more.Steps[1].Output = run.Steps[1].Output + "\nout 100\nout 101"
	update(runMsg{key: 1, run: more})
	if v := tm.View(); !strings.Contains(v, "out 101") {
		t.Errorf("not tailing:\n%s", v)
	}
	// scrolling up stops the tailing
	update(kPgUp)
	top := tm.(Model).vp.YOffset
	more2 := runningRun(base)
	more2.Steps[1].Output = more.Steps[1].Output + "\nout 102"
	update(runMsg{key: 1, run: more2})
	if tm.(Model).vp.YOffset != top {
		t.Errorf("view moved while scrolled up: %d -> %d", top, tm.(Model).vp.YOffset)
	}
	// f re-enables following
	rv.follow = false
	update(runes("f"))
	if v := tm.View(); !strings.Contains(v, "out 102") || !rv.follow {
		t.Errorf("f must resume following:\n%s", v)
	}
}

func TestCollapseAndExpandLoopRows(t *testing.T) {
	run := store.Run{ID: "old", Workflow: "heal", Status: store.Success, Steps: []store.StepResult{
		{ID: "retry", Status: store.Success, Max: 3, Iterations: []store.Iteration{
			{Index: 1, Steps: []store.StepResult{{ID: "check", Status: store.Failed}}},
			{Index: 2, Steps: []store.StepResult{{ID: "check", Status: store.Success}}},
		}},
		{ID: "after", Status: store.Success},
	}}
	d := storedDriver(t, run)
	all := len(run.Rows())
	d.keys(kTab) // steps
	if rows := len(d.model().selected().rows()); rows != all || all < 3 {
		t.Fatalf("rows = %d, all = %d", rows, all)
	}
	d.typ(" ")
	v := d.m.View()
	if rows := len(d.model().selected().rows()); rows != 2 || !strings.Contains(v, "retry ▸") || !strings.Contains(v, "hidden") {
		t.Errorf("collapsed: rows = %d\n%s", rows, v)
	}
	d.typ(" ")
	if rows := len(d.model().selected().rows()); rows != all {
		t.Errorf("expanded: rows = %d", rows)
	}
	d.typ("j") // on "check": nothing to collapse
	d.typ(" ")
	if rows := len(d.model().selected().rows()); rows != all {
		t.Errorf("leaf collapsed: rows = %d", rows)
	}
}

func TestFilterRunsByTextAndStatus(t *testing.T) {
	d := storedDriver(t,
		store.Run{ID: "a", Workflow: "alpha", Status: store.Success},
		store.Run{ID: "b", Workflow: "beta", Status: store.Failed, Error: "boom"},
		store.Run{ID: "c", Workflow: "gamma", Status: store.Failed})
	d.typ("/")
	d.typ("bet")
	if got := d.model().visible(); len(got) != 1 || got[0] != 1 || d.model().selected().run.Workflow != "beta" {
		t.Errorf("visible = %v", got)
	}
	d.keys(kEnter) // keep the filter
	if v := d.m.View(); !strings.Contains(v, "/ bet") || strings.Contains(v, "alpha") {
		t.Errorf("view:\n%s", v)
	}
	d.keys(kDown) // no other run to go to
	if d.model().sel != 1 {
		t.Errorf("sel = %d", d.model().sel)
	}
	d.typ("/")
	d.keys(kEsc) // esc clears
	if len(d.model().visible()) != 3 {
		t.Errorf("visible = %v", d.model().visible())
	}
	d.typ("s") // running
	if len(d.model().visible()) != 0 || d.model().selected() != nil {
		t.Errorf("running filter: %v", d.model().visible())
	}
	if v := d.m.View(); !strings.Contains(v, "no run matches") || !strings.Contains(v, "[running]") {
		t.Errorf("view:\n%s", v)
	}
	d.typ("s")
	d.typ("s") // failed
	if got := d.model().visible(); len(got) != 2 || d.model().sel != 1 {
		t.Errorf("failed filter: %v sel %d", got, d.model().sel)
	}
	d.typ("s") // success
	if got := d.model().visible(); len(got) != 1 {
		t.Errorf("success filter: %v", got)
	}
	d.typ("s") // stopped
	if got := d.model().visible(); len(got) != 0 {
		t.Errorf("stopped filter: %v", got)
	}
	d.typ("s") // all again
	if len(d.model().visible()) != 3 {
		t.Error("s must cycle back to all")
	}
}

func TestHelpOverlayListsTheBindings(t *testing.T) {
	d := storedDriver(t, numbered(3))
	d.typ("?")
	v := d.m.View()
	for _, want := range []string{"Keys", "next pane", "full-screen output", "answer gate", "quit"} {
		if !strings.Contains(v, want) {
			t.Errorf("help lacks %q:\n%s", want, v)
		}
	}
	d.keys(kEsc)
	if d.model().top() != nil {
		t.Error("esc must close the help")
	}
	// the help bar follows the focus
	if bar := lastLine(d.m.View()); !strings.Contains(bar, "filter runs") {
		t.Errorf("runs help bar = %q", bar)
	}
	d.keys(kTab, kTab)
	if bar := lastLine(d.m.View()); !strings.Contains(bar, "top") && !strings.Contains(bar, "page up") {
		t.Errorf("output help bar = %q", bar)
	}
}

func lastLine(v string) string {
	lines := strings.Split(v, "\n")
	return lines[len(lines)-1]
}

// Every state at every width: exactly h lines of at most w cells, and the
// state is readable without colour (status words, focus marker).
func TestViewFitsEveryStateAndWidth(t *testing.T) {
	base := fixClock(t)
	b := newBackend(parse(t, wfPlain, wfFlow))
	b.past = []store.Run{numbered(300), {ID: "old2", Workflow: "failed-one", Status: store.Failed, Error: "step failed: boom"}}
	long := strings.Repeat("W", 300)
	for _, size := range [][2]int{{120, 30}, {100, 24}, {99, 24}, {80, 24}, {60, 20}, {59, 20}, {50, 16}, {30, 10}, {20, 8}} {
		for _, state := range []string{"empty", "stored", "live", "waiting", "palette", "form", "help", "confirm", "full"} {
			var d *driver
			switch state {
			case "empty":
				d = newDriver(t, newBackend(parse(t, wfPlain)))
			default:
				d = newDriver(t, b)
			}
			d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			switch state {
			case "live", "waiting":
				run := runningRun(base)
				run.Name = long
				run.Warnings = []string{long}
				if state == "waiting" {
					run.Steps[1].Status, run.Steps[1].Kind, run.Steps[1].Question = store.Waiting, "input", long+"\n"+long
				}
				m := d.model()
				ch := make(chan store.Run)
				close(ch)
				m.runs = append([]*runView{{key: 50, events: ch, live: true, follow: true, run: run}}, m.runs...)
				m.sel = 0
				d.m = m
				d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			case "palette":
				d.typ("n")
			case "form":
				d.typ("n")
				d.typ("flow")
				d.keys(kEnter)
			case "help":
				d.typ("?")
			case "confirm":
				d.keys(kCtrlX)
				d.typ("q")
			case "full":
				d.keys(kTab, kEnter)
			}
			v := d.m.View()
			lines := strings.Split(v, "\n")
			if len(lines) != max(size[1], 8) {
				t.Errorf("%v %s: %d lines", size, state, len(lines))
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w > max(size[0], 20) {
					t.Errorf("%v %s: line %d is %d cells wide: %q", size, state, i, w, l)
				}
			}
			if state == "live" && size[0] >= 60 && !strings.Contains(v, "running") {
				t.Errorf("%v: status word missing:\n%s", size, v)
			}
			if state == "waiting" && size[0] >= 60 && !strings.Contains(v, "waiting") {
				t.Errorf("%v: waiting word missing:\n%s", size, v)
			}
		}
	}
}

func TestSingleNarrowPaneFollowsFocus(t *testing.T) {
	d := storedDriver(t, numbered(3))
	d.send(tea.WindowSizeMsg{Width: 50, Height: 16})
	v := d.m.View()
	if !strings.Contains(v, "▶ runs") || strings.Contains(v, "steps") && strings.Contains(v, "output:") {
		t.Errorf("one pane expected:\n%s", v)
	}
	d.keys(kTab)
	if v := d.m.View(); !strings.Contains(v, "▶ steps") || !strings.Contains(v, "first") {
		t.Errorf("steps:\n%s", v)
	}
	d.keys(kTab)
	if v := d.m.View(); !strings.Contains(v, "▶ output") || !strings.Contains(v, "line 001") {
		t.Errorf("output:\n%s", v)
	}
}
