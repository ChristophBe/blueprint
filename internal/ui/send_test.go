package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
)

func gateRun(id, question, status string) store.Run {
	return store.Run{ID: "r1", Workflow: "w", Status: store.Running, Steps: []store.StepResult{
		{ID: id, Kind: "input", Question: question, Status: status},
	}}
}

// Snapshots between "gate A answered" and "gate B waiting" can be dropped when
// the UI is behind; gate B must still accept an answer.
func TestSecondGateIsAnswerableWhenSnapshotsBetweenWereDropped(t *testing.T) {
	b := newBackend(nil)
	m, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan store.Run, 1) // too small for the burst between the gates
	rv := &runView{key: 1, events: ch, live: true, run: gateRun("a", "A?", store.Waiting)}
	m.runs = []*runView{rv}

	var mm tea.Model = open(m) // the dock for gate A opens
	mm, _ = mm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	mm, _ = mm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := <-b.answers; got.step != "a" {
		t.Fatalf("answer = %+v", got)
	}

	send := dropOldestSender(context.Background(), ch)
	send(gateRun("a", "A?", store.Success))
	send(gateRun("work", "", store.Running))
	send(gateRun("b", "B?", store.Waiting)) // the only one that survives
	mm, _ = mm.Update(runMsg{key: 1, run: <-ch})

	mm, _ = mm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	_, _ = mm.Update(tea.KeyMsg{Type: tea.KeyEnter}) // the answer is checked on the backend below
	select {
	case got := <-b.answers:
		if got.step != "b" || got.ans.Text != "y" {
			t.Errorf("answer = %+v", got)
		}
	default:
		t.Error("gate B was treated as already answered")
	}
}

func TestSameGateIsNotAnsweredTwice(t *testing.T) {
	b := newBackend(nil)
	m, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	rv := &runView{key: 1, live: true, run: gateRun("a", "A?", store.Waiting)}
	m.runs = []*runView{rv}
	var mm tea.Model = open(m)
	for i := 0; i < 2; i++ {
		// the second time the dock is closed and does not open again: the
		// question is answered and the engine has not moved on yet
		mm, _ = mm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
		mm, _ = mm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
		mm, _ = mm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if v := mm.View(); strings.Contains(v, "answer:") {
		t.Errorf("answered question must not reopen the dock:\n%s", v)
	}
	if n := len(b.answers); n != 1 {
		t.Errorf("answers = %d, want 1", n)
	}
}

func TestDropOldestSenderNeverBlocksAndKeepsNewest(t *testing.T) {
	ch := make(chan store.Run, 2)
	send := dropOldestSender(context.Background(), ch)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 10; i++ {
			send(store.Run{ID: fmt.Sprint(i)})
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("send blocked on a full channel")
	}
	close(ch)
	var got []string
	for r := range ch {
		got = append(got, r.ID)
	}
	if len(got) != 2 || got[0] != "8" || got[1] != "9" {
		t.Errorf("queued = %v, want the newest [8 9]", got)
	}
}

func TestDropOldestSenderReturnsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan store.Run) // unbuffered, nobody reads: a send can never succeed
	send := dropOldestSender(ctx, ch)
	done := make(chan struct{})
	go func() { send(store.Run{}); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("send did not return after cancel")
	}
}
