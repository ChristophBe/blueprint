package ui

import (
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// A run deleted elsewhere stays listed but is no longer watched or answerable.
func TestRefreshMarksVanishedForeignRunStale(t *testing.T) {
	d := newDriver(t, newBackend(nil))
	refresh(d, waitingRun("v"))
	if !d.model().runs[0].needsAnswer() {
		t.Fatal("setup: run does not wait")
	}
	refresh(d)
	m := d.model()
	if len(m.runs) != 1 || m.runs[0].needsAnswer() || m.runs[0].watching() {
		t.Errorf("vanished run still live: %+v", m.runs[0].run)
	}
}

// A foreign run hidden while a session run has no id shows up once it has one.
func TestRefreshShowsForeignRunAfterSessionRunGetsID(t *testing.T) {
	d := newDriver(t, newBackend(nil))
	m := d.model()
	start := time.Now()
	m.runs = append(m.runs, &runView{key: 7, live: true, events: make(chan store.Run), run: store.Run{Workflow: "w", Status: store.Pending, Started: start}})
	d.m = m
	foreign := store.Run{ID: "f-1", Workflow: "w", Status: store.Running, Started: start.Add(time.Second)}
	refresh(d, foreign)
	if n := len(d.model().runs); n != 1 {
		t.Fatalf("expected foreign run hidden in the window: %v", ids(d.model()))
	}
	m = d.model()
	m.runs[0].run.ID = "s-1"
	d.m = m
	refresh(d, store.Run{ID: "s-1", Workflow: "w", Status: store.Running, Started: start}, foreign)
	if n := len(d.model().runs); n != 2 {
		t.Errorf("foreign run still hidden: %v", ids(d.model()))
	}
}
