package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestAnnounceWaitingAnnouncesEveryParallelGateOnce(t *testing.T) {
	var out bytes.Buffer
	announce := announceWaiting(&out)
	run := store.Run{ID: "r", Steps: []store.StepResult{{ID: "p", Status: store.Running, Branches: []store.StepResult{
		{ID: "a", Status: store.Waiting, Kind: "input", Question: "qa?"},
		{ID: "b", Status: store.Waiting, Kind: "approve", Question: "qb?"},
	}}}}
	announce(run)
	announce(run) // unchanged: nothing new
	s := out.String()
	if strings.Count(s, "waiting for") != 2 || !strings.Contains(s, "qa?") || !strings.Contains(s, "qb?") {
		t.Errorf("output = %q", s)
	}
}
