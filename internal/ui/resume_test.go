package ui

import (
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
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

func TestResumeKeyIsInTheHelp(t *testing.T) {
	d := storedDriver(t, numbered(1))
	d.typ("?")
	if v := d.m.View(); !strings.Contains(v, "resume run") {
		t.Errorf("help must list the resume key:\n%s", v)
	}
}
