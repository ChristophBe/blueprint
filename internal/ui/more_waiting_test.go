package ui

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestAnswerPromptShowsMoreWaiting(t *testing.T) {
	run := store.Run{ID: "r", Status: store.Running, Steps: []store.StepResult{
		{ID: "p", Status: store.Running, Branches: []store.StepResult{
			{ID: "a", Status: store.Waiting, Kind: "input", Question: "qa?"},
			{ID: "b", Status: store.Waiting, Kind: "input", Question: "qb?"},
		}},
	}}
	m, rv := liveModel(t, run)
	if _, ok := rv.waiting(); !ok {
		t.Fatal("no waiting step")
	}
	if v := open(m).View(); !strings.Contains(v, "1 more in this run") {
		t.Errorf("dock lacks the hint:\n%s", v)
	}
}
