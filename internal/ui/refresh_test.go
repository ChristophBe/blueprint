package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func waitingRun(id string) store.Run {
	return store.Run{ID: id, Workflow: "ext", Status: store.Running, Started: time.Now(),
		Steps: []store.StepResult{{ID: "gate", Status: store.Waiting, Kind: "input", Question: "Really input?"}}}
}

func refresh(d *driver, runs ...store.Run) {
	d.send(refreshMsg{runs: runs})
}

func TestRefreshAddsNewRunAndKeepsSelection(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "a", Workflow: "old", Status: store.Success})
	refresh(d,
		store.Run{ID: "c", Workflow: "newest", Status: store.Success},
		store.Run{ID: "b", Workflow: "newer", Status: store.Success},
		store.Run{ID: "a", Workflow: "old", Status: store.Success})
	m := d.model()
	if len(m.runs) != 3 || m.runs[0].run.ID != "c" || m.runs[1].run.ID != "b" {
		t.Fatalf("runs not merged newest first: %d", len(m.runs))
	}
	if m.selected().run.ID != "a" {
		t.Errorf("selection moved to %s", m.selected().run.ID)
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
	if v := d.m.View(); !strings.Contains(v, "started elsewhere") {
		t.Errorf("status must say it started elsewhere:\n%s", v)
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

func TestRefreshErrorKeepsRuns(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "a", Workflow: "old", Status: store.Success})
	d.send(refreshMsg{err: errors.New("disk gone")})
	m := d.model()
	if len(m.runs) != 1 || !strings.Contains(m.notice, "disk gone") {
		t.Errorf("runs %d notice %q", len(m.runs), m.notice)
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

func TestCancelOfForeignRunIsRefused(t *testing.T) {
	d := storedDriver(t, store.Run{ID: "x", Workflow: "ext", Status: store.Running})
	d.typ("x")
	if n := d.model().notice; !strings.Contains(n, "started elsewhere") || len(d.model().overlays) != 0 {
		t.Errorf("notice %q", n)
	}
}

func TestRefreshCommandReloadsRuns(t *testing.T) {
	b := newBackend(nil)
	b.past = []store.Run{{ID: "a", Workflow: "w", Status: store.Success}}
	m, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	msg := m.refresh()()
	rm, ok := msg.(refreshMsg)
	if !ok || len(rm.runs) != 1 {
		t.Fatalf("msg = %#v", msg)
	}
}
