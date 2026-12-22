package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func liveModel(t *testing.T, run store.Run) (Model, *runView) {
	t.Helper()
	m, err := New(newBackend(nil))
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan store.Run)
	close(ch) // waitRun then answers at once instead of blocking
	rv := &runView{key: 1, events: ch, live: true, follow: true, run: run}
	m.runs = []*runView{rv}
	m.nextKey = 2
	return m, rv
}

func runningRun() store.Run {
	return store.Run{ID: "r1", Workflow: "develop", Status: store.Running, Started: time.Now().Add(-5 * time.Second),
		Steps: []store.StepResult{
			{ID: "plan", Status: store.Success},
			{ID: "implement", Status: store.Running, Started: time.Now().Add(-3 * time.Second), Output: "compiling…\n"},
			{ID: "test", Status: store.Pending},
		}}
}

func TestStreamingUpdateFollowsRunningStepAndSetsTitle(t *testing.T) {
	m, _ := liveModel(t, runningRun())
	next, cmd := m.Update(runMsg{key: 1, run: runningRun()})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("expected cmds")
	}
	if m.runs[0].cursor != 1 {
		t.Errorf("cursor = %d, want the running step", m.runs[0].cursor)
	}
	if want := "● dev-flow · develop · implement"; m.title != want {
		t.Errorf("title = %q, want %q", m.title, want)
	}
	v := m.View()
	for _, s := range []string{"now: implement", "1/3 steps", "compiling…", "3s"} {
		if !strings.Contains(v, s) {
			t.Errorf("view lacks %q:\n%s", s, v)
		}
	}
	// the same title is not sent again
	_, cmd = m.Update(runMsg{key: 1, run: runningRun()})
	if _, isBatch := cmd().(tea.BatchMsg); isBatch {
		t.Error("unchanged title was sent again")
	}
}

func TestTitleForWaitingAndFinished(t *testing.T) {
	m, rv := liveModel(t, store.Run{Workflow: "w", Status: store.Running,
		Steps: []store.StepResult{{ID: "ok?", Status: store.Waiting, Kind: "approve", Question: "go?"}}})
	if got := m.windowTitle(); !strings.HasPrefix(got, "? dev-flow · w · waiting") {
		t.Errorf("waiting title = %q", got)
	}
	rv.live, rv.run.Status = false, store.Success
	if got := m.windowTitle(); got != "✓ dev-flow · w" {
		t.Errorf("success title = %q", got)
	}
	rv.run.Status = store.Failed
	if got := m.windowTitle(); got != "✗ dev-flow · w" {
		t.Errorf("failed title = %q", got)
	}
	m.runs = nil
	if got := m.windowTitle(); got != "dev-flow" {
		t.Errorf("idle title = %q", got)
	}
}

func TestTickAdvancesSpinnerOnlyWhileLive(t *testing.T) {
	m, rv := liveModel(t, runningRun())
	m.ticking = true
	next, cmd := m.Update(tickMsg{})
	m = next.(Model)
	if m.frame != 1 || cmd == nil {
		t.Fatalf("frame = %d, cmd nil = %v", m.frame, cmd == nil)
	}
	rv.live = false
	next, cmd = m.Update(tickMsg{})
	m = next.(Model)
	if m.frame != 1 || m.ticking {
		t.Errorf("frame = %d ticking = %v after the run ended", m.frame, m.ticking)
	}
	_ = cmd
}

func TestProgressViewKeepsSize(t *testing.T) {
	m, _ := liveModel(t, runningRun())
	for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 8}} {
		m.width, m.height = size[0], size[1]
		lines := strings.Split(m.View(), "\n")
		if len(lines) != max(size[1], 8) {
			t.Errorf("%v: %d lines", size, len(lines))
		}
	}
}

func TestElapsed(t *testing.T) {
	if got := elapsed(time.Now().Add(-65 * time.Second)); got != "1m05s" {
		t.Errorf("elapsed = %q", got)
	}
}
