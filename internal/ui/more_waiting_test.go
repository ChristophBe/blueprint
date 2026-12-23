package ui

import (
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func TestAnswerPromptShowsMoreWaiting(t *testing.T) {
	run := store.Run{ID: "r", Status: store.Running, Steps: []store.StepResult{
		{ID: "p", Status: store.Running, Branches: []store.StepResult{
			{ID: "a", Status: store.Waiting, Kind: "input", Question: "qa?"},
			{ID: "b", Status: store.Waiting, Kind: "input", Question: "qb?"},
		}},
	}}
	_, rv := liveModel(t, run)
	step, ok := rv.waiting()
	if !ok {
		t.Fatal("no waiting step")
	}
	if got := answerPrompt(rv, step); !strings.Contains(got, "(+1 more waiting)") {
		t.Errorf("prompt = %q", got)
	}
}
