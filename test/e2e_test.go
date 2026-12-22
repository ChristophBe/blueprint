// Package test holds end-to-end tests.
package test

import (
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"

	"github.com/christoph/dev-flow/internal/ui"
)

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// TestFlow drives the full TUI: keys in, rendered output, clean exit.
func TestFlow(t *testing.T) {
	tests := []struct {
		name string
		keys []tea.KeyMsg
		want string
	}{
		{"happy: increment", []tea.KeyMsg{runes("k"), {Type: tea.KeyUp}}, "Count: 2"},
		{"error: decrement below zero", []tea.KeyMsg{{Type: tea.KeyDown}}, "counter cannot go below 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ui.New("Ada")
			if err != nil {
				t.Fatal(err)
			}
			tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(80, 24))
			for _, k := range tt.keys {
				tm.Send(k)
			}
			tm.Send(runes("q"))
			tm.WaitFinished(t, teatest.WithFinalTimeout(3*time.Second))
			out, err := io.ReadAll(tm.FinalOutput(t))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), tt.want) {
				t.Errorf("output missing %q:\n%s", tt.want, out)
			}
		})
	}
}

// TestBinary builds the real binary and checks exit codes of non-interactive paths.
func TestBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "dev-flow")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/dev-flow").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{"help", []string{"-h"}, 0, "-name"},
		{"unknown flag", []string{"-bogus"}, 2, "bogus"},
		{"empty name", []string{"-name", ""}, 2, "must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(bin, tt.args...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			code := 0
			if err := cmd.Run(); err != nil {
				ee, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatal(err)
				}
				code = ee.ExitCode()
			}
			if code != tt.wantCode {
				t.Errorf("code = %d, want %d", code, tt.wantCode)
			}
			if !strings.Contains(stderr.String(), tt.wantErr) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tt.wantErr)
			}
		})
	}
}
