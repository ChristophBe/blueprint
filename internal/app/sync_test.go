package app

import (
	"context"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// A second App on the same dir (another process, e.g. the TUI) sees the run
// another App executes, sees its gate while it waits, and can answer it.
func TestOtherAppSeesAndAnswersRun(t *testing.T) {
	a := gateProject(t)
	other := App{Dir: a.Dir, Poll: time.Millisecond}
	done := make(chan store.Run, 1)
	go func() { r, _ := a.Run(context.Background(), "gated", nil, nil); done <- r }()
	p := waitPending(t, other, "ask")

	runs, err := other.Runs()
	must(t, err)
	var seen store.Run
	for _, r := range runs {
		if r.ID == p.RunID {
			seen = r
		}
	}
	if seen.Status != store.Running {
		t.Fatalf("run not listed as running: %+v", seen)
	}
	if g, ok := seen.Gate(); !ok || g.Step != "ask" {
		t.Fatalf("gate = %+v %v", g, ok)
	}
	must(t, other.Answer(p.RunID, "ask", store.Answer{Text: "Ada", Approved: true}))
	waitPending(t, other, "ok")
	must(t, other.Answer(p.RunID, "ok", store.Answer{Text: "fine", Approved: true}))
	if r := <-done; r.Status != store.Success {
		t.Fatalf("run = %+v", r)
	}
	runs, _ = other.Runs()
	for _, r := range runs {
		if r.ID == p.RunID && r.Status != store.Success {
			t.Errorf("stored run = %+v", r)
		}
	}
}
