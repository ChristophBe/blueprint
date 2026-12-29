package app

import (
	"context"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestPendingCarriesRunName(t *testing.T) {
	a := gateProject(t)
	done := make(chan store.Run, 1)
	go func() { r, _ := a.RunWith(context.Background(), "gated", nil, nil, WithName("my run")); done <- r }()

	p := waitPending(t, a, "ask")
	if p.Name != "my run" {
		t.Fatalf("pending = %+v", p)
	}
	if err := a.Answer(p.RunID, "ask", store.Answer{Text: "x", Approved: true}); err != nil {
		t.Fatal(err)
	}
	p = waitPending(t, a, "ok")
	if err := a.Answer(p.RunID, "ok", store.Answer{Approved: true}); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.Name != "my run" || r.Status != store.Success {
		t.Errorf("run = %+v", r)
	}
}
