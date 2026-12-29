package main

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/store"
)

func TestRunTUIPushesAndRestoresTitleAroundTheProgram(t *testing.T) {
	for name, progErr := range map[string]error{"quit": nil, "error": errors.New("boom")} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := runTUIWith(app.App{Dir: t.TempDir()}, &out, true, func(tea.Model) error {
				if out.String() != "\x1b[22;0t" {
					t.Errorf("before the program: %q", out.String())
				}
				return progErr
			})
			if err != progErr {
				t.Errorf("err = %v, want %v", err, progErr)
			}
			if out.String() != "\x1b[22;0t\x1b[23;0t" {
				t.Errorf("written = %q", out.String())
			}
		})
	}
}

func TestRunTUIRestoresTitleOnPanic(t *testing.T) {
	var out bytes.Buffer
	func() {
		defer func() { _ = recover() }()
		_ = runTUIWith(app.App{Dir: t.TempDir()}, &out, true, func(tea.Model) error { panic("x") })
	}()
	if !strings.HasSuffix(out.String(), "\x1b[23;0t") {
		t.Errorf("written = %q", out.String())
	}
}

func TestRunTUIWritesNoTitleSequencesOffATerminal(t *testing.T) {
	var out bytes.Buffer
	called := false
	if err := runTUIWith(app.App{Dir: t.TempDir()}, &out, false, func(tea.Model) error { called = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if !called || out.Len() != 0 {
		t.Errorf("called = %v, written = %q", called, out.String())
	}
	if isTerminal(&out) {
		t.Error("a buffer is not a terminal")
	}
}

func TestCleanDropsControlCharactersButKeepsTextTabAndNewline(t *testing.T) {
	in := "ok\ttab\n\x1b]0;pwned\x07\x1b[2J\rtext\u009b\u2028é"
	want := "ok\ttab\n]0;pwned[2Jtexté"
	if got := clean(in); got != want {
		t.Errorf("clean = %q, want %q", got, want)
	}
	var b bytes.Buffer
	progressPrinter(&b)(mkRun(step("a", store.Success, "x\x1b]0;t\x07y\n")))
	if strings.ContainsAny(b.String(), "\x1b\x07") {
		t.Errorf("escape reached the output: %q", b.String())
	}
}

func TestAsyncUpdatesNeverBlocksThePusherAndKeepsOrder(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var got []string
	push, wait := asyncUpdates(func(r store.Run) {
		<-release // a consumer that is stuck, like a full stderr pipe
		mu.Lock()
		got = append(got, r.ID)
		mu.Unlock()
	})
	pushed := make(chan struct{})
	go func() {
		for _, id := range []string{"1", "2", "3", "4"} {
			push(store.Run{ID: id})
		}
		close(pushed)
	}()
	select {
	case <-pushed:
	case <-time.After(2 * time.Second):
		t.Fatal("push blocked on a stuck consumer")
	}
	close(release)
	wait()
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, "") != "1234" {
		t.Errorf("handled = %v", got)
	}
}

func TestAsyncUpdatesWaitWithNothingPushed(t *testing.T) {
	_, wait := asyncUpdates(func(store.Run) { t.Error("unexpected update") })
	wait()
}
