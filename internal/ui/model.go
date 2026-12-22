// Package ui is the Bubble Tea front end: one interactive session in which
// workflows are started and several runs (live or past) can be followed.
package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// Backend is what the UI needs from the application (implemented by app.App).
type Backend interface {
	Workflows() ([]workflow.Workflow, error)
	Runs() ([]store.Run, error)
	Run(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run)) (store.Run, error)
}

type (
	runMsg struct {
		key int
		run store.Run
	}
	doneMsg struct{ key int }
)

// runView is one entry of the sidebar: a live run of this session or a stored one.
type runView struct {
	key       int
	run       store.Run
	cursor    int // selected step row
	events    <-chan store.Run
	cancel    context.CancelFunc
	live      bool
	cancelled bool
}

// Model is the session state.
type Model struct {
	backend   Backend
	workflows []workflow.Workflow
	runs      []*runView // newest first
	sel       int        // selected run
	in        input
	nextKey   int
	width     int
	height    int
}

// New loads the workflows and the stored runs and returns the initial model.
func New(b Backend) (Model, error) {
	ws, err := b.Workflows()
	if err != nil {
		return Model{}, err
	}
	past, err := b.Runs()
	if err != nil {
		return Model{}, err
	}
	m := Model{backend: b, workflows: ws, width: 100, height: 30}
	for _, r := range past {
		m.runs = append(m.runs, &runView{key: m.nextKey, run: r})
		m.nextKey++
	}
	return m, nil
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case runMsg:
		if rv := m.find(msg.key); rv != nil {
			rv.run = msg.run
			return m, waitRun(rv.key, rv.events)
		}
	case doneMsg:
		if rv := m.find(msg.key); rv != nil {
			rv.finish()
		}
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) find(key int) *runView {
	for _, rv := range m.runs {
		if rv.key == key {
			return rv
		}
	}
	return nil
}

func (m Model) selected() *runView {
	if m.sel < len(m.runs) {
		return m.runs[m.sel]
	}
	return nil
}

func (m *Model) move(d int) {
	if n := len(m.runs); n > 0 {
		m.sel = (m.sel + d + n) % n
	}
}

func (m Model) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "ctrl+c":
		for _, rv := range m.runs {
			rv.stop()
		}
		return m, tea.Quit
	case "ctrl+x":
		if rv := m.selected(); rv != nil {
			rv.stop()
		}
		return m, nil
	case "ctrl+n":
		m.move(1)
		return m, nil
	case "ctrl+p":
		m.move(-1)
		return m, nil
	}
	if m.in.mode == modeIdle {
		switch k.String() {
		case "tab":
			m.move(1)
			return m, nil
		case "shift+tab":
			m.move(-1)
			return m, nil
		case "up", "k":
			m.moveCursor(-1)
			return m, nil
		case "down", "j":
			m.moveCursor(1)
			return m, nil
		}
	}
	if req := m.in.key(k, m.workflows); req != nil {
		return m.start(*req)
	}
	return m, nil
}

func (m Model) moveCursor(d int) {
	if rv := m.selected(); rv != nil {
		rv.cursor = max(min(rv.cursor+d, len(rv.run.Rows())-1), 0)
	}
}

// start runs the workflow in the background and selects the new run.
func (m Model) start(req startReq) (tea.Model, tea.Cmd) {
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
		if run, err := m.backend.Run(ctx, req.workflow, req.params, send); run.ID == "" && err != nil {
			send(store.Run{Workflow: req.workflow, Status: store.Failed, Error: err.Error()})
		}
	}()
	rv := &runView{
		key: m.nextKey, events: ch, cancel: cancel, live: true,
		run: store.Run{Workflow: req.workflow, Params: req.params, Status: store.Pending, Started: time.Now()},
	}
	m.nextKey++
	m.runs = append([]*runView{rv}, m.runs...)
	m.sel = 0
	return m, waitRun(rv.key, ch)
}

func waitRun(key int, ch <-chan store.Run) tea.Cmd {
	return func() tea.Msg {
		if r, ok := <-ch; ok {
			return runMsg{key, r}
		}
		return doneMsg{key}
	}
}

// stop cancels a live run; stored runs are unaffected.
func (rv *runView) stop() {
	if rv.live && rv.cancel != nil {
		rv.cancelled = true
		rv.cancel()
	}
}

// finish is called when the run's event stream ends.
func (rv *runView) finish() {
	rv.live = false
	if rv.cancel != nil {
		rv.cancel()
	}
	switch {
	case rv.cancelled && rv.run.Status != store.Success:
		rv.run.Status, rv.run.Error = store.Failed, "cancelled"
	case rv.run.Status == store.Running || rv.run.Status == store.Pending:
		rv.run.Status, rv.run.Error = store.Failed, "interrupted"
	}
}
