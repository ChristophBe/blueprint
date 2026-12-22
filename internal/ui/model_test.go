package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestNew(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr error
	}{
		{"valid", "Ada", nil},
		{"empty", "", ErrEmptyName},
		{"blank", "   ", ErrEmptyName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestUpdateCounter(t *testing.T) {
	tests := []struct {
		name    string
		keys    []string
		want    int
		wantErr bool
	}{
		{"up", []string{"up"}, 1, false},
		{"k", []string{"k", "k"}, 2, false},
		{"up then down", []string{"up", "down"}, 0, false},
		{"j", []string{"k", "j"}, 0, false},
		{"down at zero errors", []string{"down"}, 0, true},
		{"error cleared by up", []string{"down", "up"}, 1, false},
		{"unknown key ignored", []string{"x"}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m tea.Model
			m, _ = New("Ada")
			for _, k := range tt.keys {
				m, _ = m.Update(key(k))
			}
			got := m.(Model)
			if got.count != tt.want {
				t.Errorf("count = %d, want %d", got.count, tt.want)
			}
			if (got.err != "") != tt.wantErr {
				t.Errorf("err = %q, wantErr %v", got.err, tt.wantErr)
			}
		})
	}
}

func TestUpdateQuit(t *testing.T) {
	for _, k := range []string{"q", "ctrl+c"} {
		m, _ := New("Ada")
		_, cmd := m.Update(key(k))
		if cmd == nil {
			t.Fatalf("%s: expected quit cmd", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%s: cmd did not produce QuitMsg", k)
		}
	}
}

func TestUpdateNonKeyMsg(t *testing.T) {
	m, _ := New("Ada")
	got, cmd := m.Update(tea.WindowSizeMsg{})
	if cmd != nil || got.(Model) != m {
		t.Error("non-key message must be a no-op")
	}
}

func TestView(t *testing.T) {
	m, _ := New("Ada")
	if v := m.View(); !strings.Contains(v, "Hello, Ada!") || !strings.Contains(v, "Count: 0") {
		t.Errorf("unexpected view:\n%s", v)
	}
	next, _ := m.Update(key("down"))
	if v := next.View(); !strings.Contains(v, "Error:") {
		t.Errorf("error missing from view:\n%s", v)
	}
}
