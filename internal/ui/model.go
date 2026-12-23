// Package ui is the Bubble Tea front end: one interactive session in which
// workflows are started and several runs (live or past) can be followed.
package ui

import (
	"context"
	"io"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// Backend is what the UI needs from the application (implemented by app.App).
type Backend interface {
	Workflows() ([]workflow.Workflow, error)
	Runs() ([]store.Run, error)
	Run(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run)) (store.Run, error)
	Answer(runID, stepID string, a store.Answer) error
}

type (
	runMsg struct {
		key int
		run store.Run
	}
	doneMsg struct{ key int }
	// tickMsg advances the spinner and the elapsed times while a run is live.
	tickMsg time.Time
)

const (
	tickInterval = 100 * time.Millisecond
	baseTitle    = "dev-flow"
)

// now is the clock of elapsed times; tests replace it.
var now = time.Now

func tick() tea.Cmd {
	return tea.Tick(tickInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// runView is one entry of the sidebar: a live run of this session or a stored one.
type runView struct {
	key       int
	run       store.Run
	cursor    int // selected step row
	events    <-chan store.Run
	cancel    context.CancelFunc
	live      bool
	cancelled bool
	answer    string // text typed for the waiting step
	answered  string // identity (gateID) of the last question answered here
	follow    bool   // the cursor tracks the step that is running
}

// activeRow is the index of the row of the step the run is working on: the
// deepest running (or waiting) one. It is -1 if there is none.
func activeRow(rows []store.Row) int {
	for i := len(rows) - 1; i >= 0; i-- {
		if st := rows[i].Step.Status; st == store.Running || st == store.Waiting {
			return i
		}
	}
	return -1
}

// gateID identifies the question a run currently waits on: step path (which
// includes loop iterations) plus question text. Whether the current question
// is already answered is derived from it, so it does not depend on seeing the
// snapshots in between (they may be dropped when the UI is behind).
func (rv *runView) gateID() (string, bool) {
	if !rv.live {
		return "", false
	}
	for _, row := range rv.run.Rows() {
		if row.Step.Status == store.Waiting {
			return row.Path + "\x00" + row.Step.Question, true
		}
		if g := row.Step.CallGate; g != nil && row.Step.Status == store.Running {
			// a gate of a called run: its run id is part of the identity
			return row.Path + "\x00" + g.Run + "\x00" + g.Step + "\x00" + g.Question, true
		}
	}
	return "", false
}

// gate returns the gate of a live run, which may be in a called run.
func (rv *runView) gate() (store.Gate, bool) {
	if !rv.live {
		return store.Gate{}, false
	}
	return rv.run.Gate()
}

// sent reports whether the question the run waits on is already answered and
// the engine has not moved on yet.
func (rv *runView) sent() bool {
	id, ok := rv.gateID()
	return ok && id == rv.answered
}

// waiting returns the step of a live run that asks for an answer. For a gate
// in a called run it is a step describing that gate (see gate for its run).
func (rv *runView) waiting() (store.StepResult, bool) {
	g, ok := rv.gate()
	if !ok {
		return store.StepResult{}, false
	}
	return store.StepResult{ID: g.Step, Status: store.Waiting, Kind: g.Kind, Question: g.Question, Default: g.Default}, true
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
	frame     int    // spinner frame
	ticking   bool   // a tick is scheduled
	title     string // the window title last set
}

// anyLive reports whether a run of this session is still going.
func (m Model) anyLive() bool {
	for _, rv := range m.runs {
		if rv.live {
			return true
		}
	}
	return false
}

// PushTitle saves the terminal's current title on its title stack (xterm
// CSI 22;0t), RestoreTitle brings it back (CSI 23;0t). Leaving the alt screen
// does not restore the title, so whoever runs the program calls PushTitle
// before it and RestoreTitle after Run returns, whatever the reason. A terminal
// without a title stack ignores both and keeps the last title we set.
func PushTitle(w io.Writer)    { _, _ = io.WriteString(w, "\x1b[22;0t") }
func RestoreTitle(w io.Writer) { _, _ = io.WriteString(w, "\x1b[23;0t") }

// maxTitlePart caps the workflow name and step id used in the title.
const maxTitlePart = 40

// titlePart makes text from a workflow file safe for the title: control
// characters (including ESC and BEL, which would end or inject escape
// sequences) are dropped and the length is capped.
func titlePart(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, s)
	if rs := []rune(s); len(rs) > maxTitlePart {
		s = string(rs[:maxTitlePart-1]) + "…"
	}
	return s
}

// windowTitle describes the selected run for the terminal's title bar.
func (m Model) windowTitle() string {
	rv := m.selected()
	selectedWaits := false
	if rv != nil {
		_, selectedWaits = rv.waiting()
	}
	if !selectedWaits {
		// A background run that needs an answer matters most, whatever is selected.
		for _, o := range m.runs {
			if step, ok := o.waiting(); ok {
				return "? " + baseTitle + " · " + runLabel(o.run, titlePart) + " · waiting for answer (" + titlePart(step.ID) + ")"
			}
		}
	}
	if rv == nil || rv.events == nil { // nothing selected, or a stored run
		return baseTitle
	}
	r := rv.run
	head := baseTitle + " · " + runLabel(r, titlePart)
	switch {
	case rv.live:
		if step, ok := rv.waiting(); ok {
			return "? " + head + " · waiting for answer (" + titlePart(step.ID) + ")"
		}
		if i := activeRow(r.Rows()); i >= 0 {
			return "● " + head + " · " + titlePart(r.Rows()[i].Step.ID)
		}
		return "● " + head
	case r.Status == store.Success:
		return "✓ " + head
	case r.Status == store.Failed:
		return "✗ " + head
	}
	return baseTitle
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
	m := Model{backend: b, workflows: ws, width: 100, height: 30, title: baseTitle}
	for _, r := range past {
		m.runs = append(m.runs, &runView{key: m.nextKey, run: r})
		m.nextKey++
	}
	return m, nil
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return tea.SetWindowTitle(baseTitle) }

// Update implements tea.Model. After every message the window title follows
// the selected run; it is only sent when it changes.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	nm, ok := next.(Model)
	if !ok {
		return next, cmd
	}
	if t := nm.windowTitle(); t != nm.title {
		nm.title = t
		cmd = tea.Batch(cmd, tea.SetWindowTitle(t))
	}
	return nm, cmd
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		if !m.anyLive() {
			m.ticking = false
			return m, nil
		}
		m.frame++
		return m, tick()
	case runMsg:
		if rv := m.find(msg.key); rv != nil {
			rv.run = msg.run
			if i := activeRow(rv.run.Rows()); rv.follow && i >= 0 {
				rv.cursor = i
			}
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
		// the title is restored by RestoreTitle, which the caller of the program
		// runs on every way out, not only this one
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
	if rv := m.selected(); rv != nil && m.in.mode == modeIdle {
		if step, ok := rv.waiting(); ok {
			return m.answerKey(rv, step, k)
		}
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

// answerKey edits the answer to the waiting step of the selected run; enter sends it.
// Approve steps: empty, "y" or "yes" approves, any other text rejects with that text as comment.
func (m Model) answerKey(rv *runView, step store.StepResult, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.in.err = ""
	switch k.Type {
	case tea.KeyTab:
		m.move(1)
	case tea.KeyShiftTab:
		m.move(-1)
	case tea.KeyUp:
		m.moveCursor(-1)
	case tea.KeyDown:
		m.moveCursor(1)
	case tea.KeyEsc:
		rv.answer = ""
	case tea.KeyBackspace:
		rv.answer = dropLast(rv.answer)
	case tea.KeyRunes:
		rv.answer += string(k.Runes)
	case tea.KeySpace:
		rv.answer += " "
	case tea.KeyEnter:
		if rv.sent() {
			return m, nil
		}
		ans := store.Answer{Text: rv.answer, Approved: true}
		if step.Kind == "approve" {
			switch strings.ToLower(strings.TrimSpace(rv.answer)) {
			case "", "y", "yes":
				ans.Text = ""
			default:
				ans.Approved = false
			}
		}
		g, _ := rv.gate() // the run that holds the gate: the child for a call step
		if err := m.backend.Answer(g.Run, g.Step, ans); err != nil {
			m.in.err = err.Error()
			return m, nil
		}
		rv.answer = ""
		rv.answered, _ = rv.gateID()
	}
	return m, nil
}

func (m Model) moveCursor(d int) {
	if rv := m.selected(); rv != nil {
		rows := rv.run.Rows()
		rv.cursor = max(min(rv.cursor+d, len(rows)-1), 0)
		// Follow the running step again once the cursor is back on it.
		rv.follow = rv.live && rv.cursor == activeRow(rows)
	}
}

// start runs the workflow in the background and selects the new run.
func (m Model) start(req startReq) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan store.Run, 64)
	go func() {
		defer close(ch)
		send := dropOldestSender(ctx, ch)
		if run, err := m.backend.Run(ctx, req.workflow, req.params, send); run.ID == "" && err != nil {
			send(store.Run{Workflow: req.workflow, Status: store.Failed, Error: err.Error()})
		}
	}()
	rv := &runView{
		key: m.nextKey, events: ch, cancel: cancel, live: true, follow: true,
		run: store.Run{Workflow: req.workflow, Params: req.params, Status: store.Pending, Started: time.Now()},
	}
	m.nextKey++
	m.runs = append([]*runView{rv}, m.runs...)
	m.sel = 0
	if !m.ticking {
		m.ticking = true
		return m, tea.Batch(waitRun(rv.key, ch), tick())
	}
	return m, waitRun(rv.key, ch)
}

// dropOldestSender returns a send function that never blocks the engine (and
// with it the command's output pipe): snapshots are complete states, so when
// the UI is behind, the oldest queued one is dropped to make room for the
// newest. It gives up when ctx is cancelled.
func dropOldestSender(ctx context.Context, ch chan store.Run) func(store.Run) {
	return func(r store.Run) {
		for {
			select {
			case ch <- r:
				return
			case <-ctx.Done():
				return
			default:
				select {
				case <-ch:
				default:
				}
			}
		}
	}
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
