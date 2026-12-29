package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestStartedHereIsNarrow(t *testing.T) {
	t0 := time.Now()
	starting := []*runView{{run: store.Run{Workflow: "w", Started: t0}}}
	for name, tc := range map[string]struct {
		r    store.Run
		want bool
	}{
		"same workflow, just after": {store.Run{Workflow: "w", Started: t0.Add(time.Second)}, true},
		"other workflow":            {store.Run{Workflow: "x", Started: t0.Add(time.Second)}, false},
		"before":                    {store.Run{Workflow: "w", Started: t0.Add(-time.Second)}, false},
		"long after":                {store.Run{Workflow: "w", Started: t0.Add(time.Hour)}, false},
		"called run":                {store.Run{Workflow: "w", Parent: "p", Started: t0.Add(time.Second)}, false},
	} {
		if got := startedHere(starting, tc.r); got != tc.want {
			t.Errorf("%s: startedHere = %v, want %v", name, got, tc.want)
		}
	}
}

func waitingRun(id string) store.Run {
	return store.Run{ID: id, Workflow: "wfx", Status: store.Running, Started: time.Now(),
		Steps: []store.StepResult{{ID: "gate", Status: store.Waiting, Kind: "input", Question: "Really input?"}}}
}

func refresh(d *driver, runs ...store.Run) {
	d.send(refreshMsg{runs: runs})
}

func ids(m Model) []string {
	var out []string
	for _, rv := range m.runs {
		out = append(out, rv.run.ID)
	}
	return out
}

func TestRefreshAddsNewRunAndKeepsSelection(t *testing.T) {
	d := storedDriver(t,
		store.Run{ID: "a", Workflow: "old", Status: store.Success},
		store.Run{ID: "z", Workflow: "older", Status: store.Success})
	d.keys(kDown) // select the second run
	if d.model().selected().run.ID != "z" {
		t.Fatalf("setup: selected %s", d.model().selected().run.ID)
	}
	refresh(d,
		store.Run{ID: "c", Workflow: "newest", Status: store.Success},
		store.Run{ID: "b", Workflow: "newer", Status: store.Success},
		store.Run{ID: "a", Workflow: "old", Status: store.Success},
		store.Run{ID: "z", Workflow: "older", Status: store.Success})
	m := d.model()
	if got := strings.Join(ids(m), ","); got != "c,b,a,z" {
		t.Fatalf("runs = %s, want c,b,a,z", got)
	}
	if m.selected().run.ID != "z" || m.sel != 3 {
		t.Errorf("selection moved to %s (index %d)", m.selected().run.ID, m.sel)
	}
}

func TestRefreshUpdatesForeignRunAndStopsWatching(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "x", Workflow: "ext", Status: store.Running, Steps: []store.StepResult{{ID: "s", Status: store.Running}}})
	d.model() // New does not tick
	refresh(d, store.Run{ID: "x", Workflow: "ext", Status: store.Running, Steps: []store.StepResult{{ID: "s", Status: store.Success}, {ID: "t", Status: store.Running}}})
	m := d.model()
	if len(m.runs[0].run.Steps) != 2 || !m.runs[0].watching() || !m.ticking {
		t.Fatalf("running run must update, be watched and tick: %+v", m.runs[0].run)
	}
	v := d.m.View()
	if !strings.Contains(v, "started elsewhere") || !strings.Contains(v, " ext") {
		t.Errorf("status must say it started elsewhere and the sidebar mark it ext:\n%s", v)
	}
	refresh(d, store.Run{ID: "x", Workflow: "ext", Status: store.Success, Steps: []store.StepResult{{ID: "s", Status: store.Success}}})
	m = d.model()
	if m.runs[0].watching() || m.anyLive() {
		t.Error("finished run must not be watched")
	}
	d.send(tickMsg(time.Now()))
	if d.model().ticking {
		t.Error("ticking must stop")
	}
}

func TestRefreshDoesNotTouchSessionRuns(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	d := startAsk(t, b, "ask-input")
	refresh(d, store.Run{ID: "ask-input-1", Workflow: "ask-input", Status: store.Failed, Error: "stale"})
	rv := d.model().runs[0]
	if rv.run.Status != store.Running || !rv.live {
		t.Errorf("session run overwritten: %+v", rv.run)
	}
	if len(d.model().runs) != 1 {
		t.Errorf("session run duplicated: %d", len(d.model().runs))
	}
}

// A run started here has no id until its first snapshot arrives; a reload in
// that window must not add the stored run a second time.
func TestRefreshDoesNotDuplicateStartingSessionRun(t *testing.T) {
	d := newDriver(t, newBackend(nil))
	m := d.model()
	m.runs = append(m.runs, &runView{key: 7, live: true, events: make(chan store.Run), run: store.Run{Workflow: "w", Status: store.Pending, Started: time.Now().Add(-time.Second)}})
	d.m = m
	refresh(d, store.Run{ID: "new-1", Workflow: "w", Status: store.Running, Started: time.Now()})
	if n := len(d.model().runs); n != 1 {
		t.Fatalf("starting session run duplicated: %v", ids(d.model()))
	}
	// a run another process started earlier is still picked up
	refresh(d, store.Run{ID: "old-1", Workflow: "w", Status: store.Running, Started: time.Now().Add(-time.Hour)})
	if n := len(d.model().runs); n != 2 {
		t.Errorf("earlier foreign run not added: %v", ids(d.model()))
	}
}

func TestRefreshSkipsCallsOfSessionRuns(t *testing.T) {
	b := newBackend(parse(t, wfAskInput))
	d := startAsk(t, b, "ask-input")
	refresh(d, store.Run{ID: "child", Parent: "ask-input-1", Workflow: "c", Status: store.Running,
		Steps: []store.StepResult{{ID: "g", Status: store.Waiting, Kind: "input"}}})
	if n := len(d.model().runs); n != 1 {
		t.Errorf("call of a session run listed on its own: %v", ids(d.model()))
	}
}

func TestForeignGateIsAnsweredOnce(t *testing.T) {
	b := newBackend(nil)
	d := newDriver(t, b)
	refresh(d, waitingRun("ext-1"))
	if v := d.m.View(); !strings.Contains(v, "answer:") {
		t.Fatalf("gate dock missing for a foreign run:\n%s", v)
	}
	d.typ("yes")
	d.keys(kEnter)
	got := <-b.answers
	if got.run != "ext-1" || got.step != "gate" || got.ans.Text != "yes" {
		t.Errorf("answer = %+v", got)
	}
	// the run still waits in the store: the question is not offered again
	refresh(d, waitingRun("ext-1"))
	if len(d.model().overlays) != 0 || d.model().runs[0].needsAnswer() {
		t.Error("answered question offered again")
	}
	select {
	case extra := <-b.answers:
		t.Errorf("second answer: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestForeignGateOfNextStepIsOfferedAgain(t *testing.T) {
	b := newBackend(nil)
	d := newDriver(t, b)
	refresh(d, waitingRun("e"))
	d.typ("one")
	d.keys(kEnter)
	<-b.answers
	second := waitingRun("e")
	second.Steps = []store.StepResult{
		{ID: "gate", Status: store.Success},
		{ID: "gate2", Status: store.Waiting, Kind: "input", Question: "Second?"},
	}
	refresh(d, second)
	if len(d.model().overlays) != 1 || !d.model().runs[0].needsAnswer() {
		t.Fatalf("second gate not offered:\n%s", d.m.View())
	}
	d.typ("two")
	d.keys(kEnter)
	if got := <-b.answers; got.step != "gate2" {
		t.Errorf("answer = %+v", got)
	}
}

func TestForeignAnswerErrorKeepsGateOpen(t *testing.T) {
	b := newBackend(nil)
	b.answerErr = errors.New("disk full")
	d := newDriver(t, b)
	refresh(d, waitingRun("e"))
	d.typ("yes")
	d.keys(kEnter)
	m := d.model()
	if len(m.overlays) != 1 || !m.runs[0].needsAnswer() {
		t.Fatalf("gate closed after a failed answer")
	}
	if v := d.m.View(); !strings.Contains(v, "disk full") {
		t.Errorf("error not shown:\n%s", v)
	}
	b.answerErr = nil
	d.keys(kEnter)
	if got := <-b.answers; got.run != "e" {
		t.Errorf("retry = %+v", got)
	}
}

func TestPendingForeignRunIsWatched(t *testing.T) {
	d := storedDriver(t)
	refresh(d, store.Run{ID: "p", Workflow: "wfx", Status: store.Pending, Started: time.Now()})
	m := d.model()
	if !m.runs[0].watching() || !m.anyLive() || !m.ticking {
		t.Fatalf("pending foreign run must be watched: %+v", m.runs[0].run)
	}
	if v := d.m.View(); !strings.Contains(v, " ext") || !strings.Contains(v, "started elsewhere") {
		t.Errorf("sidebar ' ext' or status missing:\n%s", v)
	}
}

func TestStaleRunIsNotLive(t *testing.T) {
	r := waitingRun("dead")
	r.Stale = true
	d := storedDriver(t, r)
	m := d.model()
	rv := m.runs[0]
	if rv.watching() || rv.active() || m.anyLive() || rv.needsAnswer() || len(m.overlays) != 0 {
		t.Fatalf("stale run treated as live")
	}
	v := d.m.View()
	if strings.Contains(v, "answer:") || strings.Contains(v, " ext") || !strings.Contains(v, "owner gone") {
		t.Errorf("stale run not shown as abandoned:\n%s", v)
	}
	// a run that was live and goes stale loses its dock and stops being live
	d2 := newDriver(t, newBackend(nil))
	refresh(d2, waitingRun("x"))
	if len(d2.model().overlays) != 1 {
		t.Fatalf("setup: no dock")
	}
	dead := waitingRun("x")
	dead.Stale = true
	refresh(d2, dead)
	if len(d2.model().overlays) != 0 || d2.model().anyLive() {
		t.Error("run that went stale still live")
	}
}

func TestForeignRunThatDisappearsStays(t *testing.T) {
	d := newDriver(t, newBackend(nil))
	refresh(d, waitingRun("e"))
	refresh(d)
	if m := d.model(); len(m.runs) != 1 {
		t.Fatalf("run vanished from the list: %v", ids(m))
	}
}

func TestRefreshErrorIsShownOnlyWhenLastingAndCleared(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "a", Workflow: "old", Status: store.Success})
	for i := 1; i < failedRefreshes; i++ {
		d.send(refreshMsg{err: errors.New("disk gone")})
		if n := d.model().notice; n != "" {
			t.Fatalf("transient error shown after %d failures: %q", i, n)
		}
	}
	d.send(refreshMsg{err: errors.New("disk gone")})
	m := d.model()
	if len(m.runs) != 1 || !strings.Contains(m.notice, "disk gone") {
		t.Fatalf("runs %d notice %q", len(m.runs), m.notice)
	}
	refresh(d, store.Run{ID: "a", Workflow: "old", Status: store.Success})
	if n := d.model().notice; n != "" {
		t.Errorf("notice not cleared after success: %q", n)
	}
	// another notice survives a successful reload
	m = d.model()
	m.notice = "something else"
	d.m = m
	refresh(d, store.Run{ID: "a", Workflow: "old", Status: store.Success})
	if n := d.model().notice; n != "something else" {
		t.Errorf("unrelated notice lost: %q", n)
	}
}

func TestRefreshKeepsFilterWorking(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "a", Workflow: "alpha", Status: store.Success})
	d.typ("/")
	d.typ("alpha")
	d.keys(kEnter)
	refresh(d, store.Run{ID: "b", Workflow: "beta", Status: store.Success}, store.Run{ID: "a", Workflow: "alpha", Status: store.Success})
	m := d.model()
	if m.selected() == nil || m.selected().run.ID != "a" {
		t.Fatalf("selection lost under filter")
	}
	if vis := m.visible(); len(vis) != 1 {
		t.Errorf("filter shows %d runs", len(vis))
	}
}

// A new run that matches the filter is added in front: the selection must stay
// on the same run, not on the index it had.
func TestRefreshKeepsSelectionWhenAddedRunMatchesFilter(t *testing.T) {
	d := storedDriver(t,
		store.Run{ID: "a", Workflow: "alpha", Status: store.Success},
		store.Run{ID: "b", Workflow: "alpine", Status: store.Success})
	d.typ("/")
	d.typ("al")
	d.keys(kEnter)
	d.keys(kDown)
	if d.model().selected().run.ID != "b" {
		t.Fatalf("setup: selected %s", d.model().selected().run.ID)
	}
	refresh(d,
		store.Run{ID: "n", Workflow: "alp-new", Status: store.Success},
		store.Run{ID: "a", Workflow: "alpha", Status: store.Success},
		store.Run{ID: "b", Workflow: "alpine", Status: store.Success})
	m := d.model()
	if m.selected() == nil || m.selected().run.ID != "b" {
		t.Fatalf("selection moved: %v sel=%d", ids(m), m.sel)
	}
	if vis := m.visible(); len(vis) != 3 {
		t.Errorf("filter shows %d runs", len(vis))
	}
}

func TestCancelOfForeignRunIsRefused(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "x", Workflow: "ext", Status: store.Running})
	d.typ("x")
	if n := d.model().notice; !strings.Contains(n, "started elsewhere") || len(d.model().overlays) != 0 {
		t.Errorf("notice %q", n)
	}
}

// refreshMsgs runs cmd (descending into batches) and returns the refreshMsgs.
func refreshMsgs(cmd tea.Cmd) []refreshMsg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case refreshMsg:
		return []refreshMsg{msg}
	case tea.BatchMsg:
		var out []refreshMsg
		for _, c := range msg {
			out = append(out, refreshMsgs(c)...)
		}
		return out
	}
	return nil
}

func TestRefreshLoopKeepsGoing(t *testing.T) {
	old := refreshInterval
	refreshInterval = time.Millisecond
	t.Cleanup(func() { refreshInterval = old })
	b := newBackend(nil)
	b.past = []store.Run{{ID: "a", Workflow: "w", Status: store.Success}}
	m, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	got := refreshMsgs(m.Init())
	if len(got) != 1 || len(got[0].runs) != 1 {
		t.Fatalf("Init must start a refresh: %+v", got)
	}
	_, cmd := m.Update(got[0])
	if again := refreshMsgs(cmd); len(again) != 1 {
		t.Fatalf("refreshMsg must re-arm the refresh: %+v", again)
	}
	// the error path keeps the loop going too
	b.runsErr = errors.New("boom")
	_, cmd = m.Update(refreshMsg{err: errors.New("boom")})
	if again := refreshMsgs(cmd); len(again) != 1 || again[0].err == nil {
		t.Errorf("failing reload must report its error and re-arm: %+v", again)
	}
}

type stampBackend struct {
	*fakeBackend
	stamp string
	loads int
}

func (s *stampBackend) Stamp() (string, error) { return s.stamp, nil }
func (s *stampBackend) Runs() ([]store.Run, error) {
	s.loads++
	return s.fakeBackend.Runs()
}

func TestLoadRunsSkipsParsingWhenStoreUnchanged(t *testing.T) {
	b := &stampBackend{fakeBackend: newBackend(nil), stamp: "1"}
	first := loadRuns(b, "")
	if first.unchanged || b.loads != 1 || first.stamp != "1" {
		t.Fatalf("first load = %+v loads=%d", first, b.loads)
	}
	if again := loadRuns(b, first.stamp); !again.unchanged || b.loads != 1 {
		t.Errorf("unchanged store reloaded: %+v loads=%d", again, b.loads)
	}
	b.stamp = "2"
	if changed := loadRuns(b, "1"); changed.unchanged || b.loads != 2 {
		t.Errorf("changed store not reloaded: %+v", changed)
	}
	b.runsErr = errors.New("x")
	if bad := loadRuns(b, "1"); bad.err == nil || bad.stamp != "" {
		t.Errorf("failed load must not remember the stamp: %+v", bad)
	}
}
