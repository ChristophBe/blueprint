package ui

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestResumeKeyOnlyForResumableRuns(t *testing.T) {
	tests := []struct {
		name string
		run  store.Run
		want bool
	}{
		{"stopped", store.Run{ID: "r1", Workflow: "plain", Status: store.Stopped}, true},
		{"failed", store.Run{ID: "r1", Workflow: "plain", Status: store.Failed}, true},
		{"stale", store.Run{ID: "r1", Workflow: "plain", Status: store.Running, Stale: true}, true},
		{"running elsewhere", store.Run{ID: "r1", Workflow: "plain", Status: store.Running}, false},
		{"success", store.Run{ID: "r1", Workflow: "plain", Status: store.Success}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBackend(parse(t, wfPlain))
			b.past = []store.Run{tt.run}
			d := newDriver(t, b)
			d.typ("R")
			if tt.want {
				d.untilRun("r1") // the run goes live under its own id
				if m := d.model(); !m.runs[0].live || len(m.runs) != 1 {
					t.Fatalf("runs = %+v", m.runs)
				}
				b.release("plain")
				d.until(contains("success"))
				if len(b.resumed) != 1 || b.resumed[0] != "r1" {
					t.Errorf("resumed = %v", b.resumed)
				}
				return
			}
			if v := d.m.View(); !strings.Contains(v, "no resumable run selected") || len(b.resumed) != 0 {
				t.Errorf("resumed = %v view:\n%s", b.resumed, v)
			}
		})
	}
}

// A refused resume leaves the run as stored and says why in the notice.
func TestRefusedResumeKeepsTheStoredRun(t *testing.T) {
	for _, status := range []string{store.Stopped, store.Failed} {
		t.Run(status, func(t *testing.T) {
			b := newBackend(parse(t, wfPlain))
			b.past = []store.Run{{ID: "r1", Workflow: "plain", Status: status, Error: "old"}}
			b.refuse = "workflow changed since run r1"
			d := newDriver(t, b)
			d.typ("R")
			d.until(contains("resume refused: workflow changed since run r1"))
			m := d.model()
			if rv := m.runs[0]; rv.live || rv.run.Status != status || rv.run.Error != "old" {
				t.Errorf("run = %+v live = %v", rv.run, rv.live)
			}
			// the TUI never fixes a run and does not point at the CLI
			if len(b.fixed) != 1 || b.fixed[0] || strings.Contains(m.notice, "--fix") {
				t.Errorf("fixed = %v notice = %q", b.fixed, m.notice)
			}
		})
	}
}

// A cancelled run whose final snapshot was dropped shows how the engine really
// ended it, not always "stopped".
func TestCancelledRunShowsHowItEnded(t *testing.T) {
	for _, status := range []string{store.Stopped, store.Failed, store.Success} {
		t.Run(status, func(t *testing.T) {
			b := newBackend(parse(t, wfPlain))
			b.cancelEnds = status
			d := newDriver(t, b)
			d.start("plain")
			d.untilRun("plain-1")
			d.typ("x")
			d.typ("y")
			d.until(func(string) bool { return !d.model().runs[0].live })
			if got := d.model().runs[0].run.Status; got != status {
				t.Errorf("status = %s, want %s", got, status)
			}
		})
	}
}

func TestResumeKeyIsInTheHelp(t *testing.T) {
	d := storedDriver(t, numbered(1))
	d.typ("?")
	if v := d.m.View(); !strings.Contains(v, "resume run") {
		t.Errorf("help must list the resume key:\n%s", v)
	}
}
