// Package ui holds the Bubble Tea model. It performs no I/O.
package ui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ErrEmptyName is returned by New when the name is blank.
var ErrEmptyName = errors.New("name must not be empty")

// Model is a greeting with a non-negative counter.
type Model struct {
	name  string
	count int
	err   string
}

// New returns a Model for the given name.
func New(name string) (Model, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Model{}, ErrEmptyName
	}
	return Model{name: name}, nil
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.count++
		m.err = ""
	case "down", "j":
		if m.count == 0 {
			m.err = "counter cannot go below 0"
		} else {
			m.count--
			m.err = ""
		}
	}
	return m, nil
}

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Hello, %s!\n\nCount: %d\n", m.name, m.count)
	if m.err != "" {
		fmt.Fprintf(&b, "Error: %s\n", m.err)
	}
	b.WriteString("\n↑/k up · ↓/j down · q quit\n")
	return b.String()
}
