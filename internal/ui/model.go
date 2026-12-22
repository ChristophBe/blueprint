// Package ui is the Bubble Tea front end: pick a workflow, fill params, watch the run.
package ui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// Backend is what the UI needs from the application (implemented by app.App).
type Backend interface {
	Workflows() ([]workflow.Workflow, error)
	Run(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run)) (store.Run, error)
}

type screen int

const (
	screenList screen = iota
	screenParams
	screenRun
)

const maxOutputLines = 12

var (
	titleStyle = lipgloss.NewStyle().Bold(true)
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	dimStyle   = lipgloss.NewStyle().Faint(true)
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

type (
	runMsg  store.Run
	doneMsg struct{}
)

// Model is the TUI state.
type Model struct {
	backend   Backend
	workflows []workflow.Workflow
	screen    screen
	cursor    int // selected workflow or step
	err       string

	// params screen
	names  []string
	idx    int
	values map[string]string
	input  string

	// run screen
	run    store.Run
	events <-chan store.Run
	cancel context.CancelFunc
	done   bool
}

// New loads the workflows and returns the initial model.
func New(b Backend) (Model, error) {
	ws, err := b.Workflows()
	if err != nil {
		return Model{}, err
	}
	return Model{backend: b, workflows: ws}, nil
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case runMsg:
		m.run = store.Run(msg)
		return m, waitRun(m.events)
	case doneMsg:
		m.done = true
		return m, nil
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m.quit()
		}
		switch m.screen {
		case screenList:
			return m.updateList(msg)
		case screenParams:
			return m.updateParams(msg)
		default:
			return m.updateRun(msg)
		}
	}
	return m, nil
}

func (m Model) quit() (tea.Model, tea.Cmd) {
	if m.cancel != nil {
		m.cancel()
	}
	return m, tea.Quit
}

func (m Model) updateList(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "q":
		return m.quit()
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(m.workflows)-1)
	case "enter":
		if len(m.workflows) == 0 {
			return m, nil
		}
		wf := m.workflows[m.cursor]
		m.err, m.names, m.idx, m.values = "", wf.ParamNames(), 0, map[string]string{}
		if len(m.names) == 0 {
			return m.start()
		}
		m.screen, m.input = screenParams, wf.Params[m.names[0]].Default
	}
	return m, nil
}

func (m Model) updateParams(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	wf := m.workflows[m.cursor]
	name := m.names[m.idx]
	switch k.Type {
	case tea.KeyEsc:
		m.screen, m.err = screenList, ""
	case tea.KeyBackspace:
		if r := []rune(m.input); len(r) > 0 {
			m.input = string(r[:len(r)-1])
		}
	case tea.KeyEnter:
		if m.input == "" && wf.Params[name].Required {
			m.err = fmt.Sprintf("%s is required", name)
			return m, nil
		}
		m.err, m.values[name] = "", m.input
		if m.idx+1 < len(m.names) {
			m.idx++
			m.input = wf.Params[m.names[m.idx]].Default
			return m, nil
		}
		return m.start()
	case tea.KeyRunes, tea.KeySpace:
		m.input += string(k.Runes)
	}
	return m, nil
}

func (m Model) start() (tea.Model, tea.Cmd) {
	name := m.workflows[m.cursor].Name
	params := m.values
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan store.Run, 64)
	go func() {
		defer close(ch)
		send := func(r store.Run) {
			select {
			case ch <- r:
			case <-ctx.Done():
			}
		}
		if run, err := m.backend.Run(ctx, name, params, send); run.ID == "" && err != nil {
			send(store.Run{Workflow: name, Status: store.Failed, Error: err.Error()})
		}
	}()
	m.screen, m.cursor, m.run, m.done = screenRun, 0, store.Run{Workflow: name, Status: store.Pending}, false
	m.events, m.cancel = ch, cancel
	return m, waitRun(ch)
}

func waitRun(ch <-chan store.Run) tea.Cmd {
	return func() tea.Msg {
		if r, ok := <-ch; ok {
			return runMsg(r)
		}
		return doneMsg{}
	}
}

func (m Model) updateRun(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "q":
		return m.quit()
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(m.run.Steps)-1)
	case "esc":
		if m.cancel != nil {
			m.cancel()
		}
		m.screen, m.cursor, m.cancel = screenList, 0, nil
		for i, w := range m.workflows {
			if w.Name == m.run.Workflow {
				m.cursor = i
			}
		}
	}
	return m, nil
}

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("dev-flow") + "\n\n")
	switch m.screen {
	case screenList:
		m.viewList(&b)
	case screenParams:
		m.viewParams(&b)
	default:
		m.viewRun(&b)
	}
	return b.String()
}

func (m Model) viewList(b *strings.Builder) {
	if len(m.workflows) == 0 {
		b.WriteString("No workflows found in .dev-flow/workflows/\n")
	}
	for i, w := range m.workflows {
		line := w.Name
		if w.Description != "" {
			line += dimStyle.Render("  " + w.Description)
		}
		b.WriteString(cursorLine(i == m.cursor, line))
	}
	b.WriteString(dimStyle.Render("\n↑/↓ select · enter run · q quit") + "\n")
}

func (m Model) viewParams(b *strings.Builder) {
	fmt.Fprintf(b, "%s\n\n", m.workflows[m.cursor].Name)
	for i, n := range m.names {
		switch {
		case i < m.idx:
			fmt.Fprintf(b, "  %s: %s\n", n, m.values[n])
		case i == m.idx:
			fmt.Fprintf(b, "> %s: %s█\n", n, m.input)
		}
	}
	if m.err != "" {
		b.WriteString(errStyle.Render("\n"+m.err) + "\n")
	}
	b.WriteString(dimStyle.Render("\nenter confirm · esc back · ctrl+c quit") + "\n")
}

func (m Model) viewRun(b *strings.Builder) {
	fmt.Fprintf(b, "%s  %s\n\n", m.run.Workflow, statusText(m.run.Status))
	for i, s := range m.run.Steps {
		b.WriteString(cursorLine(i == m.cursor, statusIcon(s.Status)+" "+s.ID))
	}
	if m.run.Error != "" {
		b.WriteString(errStyle.Render("\n"+m.run.Error) + "\n")
	}
	if m.cursor < len(m.run.Steps) {
		if out := tail(m.run.Steps[m.cursor].Output, maxOutputLines); out != "" {
			b.WriteString("\n" + dimStyle.Render(out) + "\n")
		}
	}
	b.WriteString(dimStyle.Render("\n↑/↓ step output · esc back · q quit") + "\n")
}

func cursorLine(selected bool, text string) string {
	if selected {
		return selStyle.Render("> "+text) + "\n"
	}
	return "  " + text + "\n"
}

func statusIcon(s string) string {
	switch s {
	case store.Success:
		return okStyle.Render("✓")
	case store.Failed:
		return errStyle.Render("✗")
	case store.Running:
		return "●"
	}
	return "○"
}

func statusText(s string) string {
	switch s {
	case store.Success:
		return okStyle.Render(s)
	case store.Failed:
		return errStyle.Render(s)
	}
	return dimStyle.Render(s)
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append([]string{"…"}, lines[len(lines)-n:]...)
	}
	return strings.Join(lines, "\n")
}
