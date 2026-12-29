// Package ui is the Bubble Tea front end: one interactive session in which
// workflows are started and several runs (live or past) can be followed.
//
// The screen has three focusable panes (runs, steps, output) and modal
// overlays (palette, param form, gate, help, confirm). Keys go to the open
// overlay, otherwise to the focused pane; see docs/TUI.md.
package ui

import (
	"context"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

// Backend is what the UI needs from the application (implemented by app.App).
type Backend interface {
	Workflows() ([]workflow.Workflow, error)
	Runs() ([]store.Run, error)
	Run(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run)) (store.Run, error)
	Answer(runID, stepID string, a store.Answer) error
	Resume(ctx context.Context, runID string, fix bool, onUpdate func(store.Run)) (store.Run, error)
}

type (
	runMsg struct {
		key int
		run store.Run
	}
	// doneMsg ends a run's event stream. It carries how the engine call ended.
	doneMsg struct {
		key int
		end ended
	}
	// tickMsg advances the spinner and the elapsed times while a run is live.
	tickMsg time.Time
	// refreshMsg carries the stored runs, reloaded to pick up runs that other
	// processes (CLI, MCP, another TUI) started or advanced.
	refreshMsg struct {
		runs      []store.Run
		err       error
		stamp     string // fingerprint of the store the runs were loaded at
		unchanged bool   // the store did not change since the last load: runs is empty
	}
)

const (
	tickInterval = 100 * time.Millisecond
	baseTitle    = "blueprint"
	// failedRefreshes is how many reloads in a row must fail before the user
	// is told; a single failure is usually a run being written.
	failedRefreshes = 3
	refreshPrefix   = "refresh failed: "
)

// refreshInterval is how often the stored runs are looked at; tests shorten it.
var refreshInterval = time.Second

// SetRefreshInterval changes how often the stored runs are looked at and
// returns a func that restores the previous value. It is a hook for tests of
// other packages; call it before the model starts.
func SetRefreshInterval(d time.Duration) (restore func()) {
	old := refreshInterval
	refreshInterval = d
	return func() { refreshInterval = old }
}

// startWindow bounds how long after a session run began a stored run of the
// same workflow can still be taken for it while it has no id.
const startWindow = 10 * time.Second

// stamper is implemented by a Backend that can tell cheaply whether the stored
// runs changed, so that an idle session does not parse every run each second.
type stamper interface {
	Stamp() (string, error)
}

// loadRuns reloads the stored runs, or reports them unchanged when the backend
// can tell that they are (prev is the stamp of the last load).
func loadRuns(b Backend, prev string) refreshMsg {
	stamp := ""
	if st, ok := b.(stamper); ok {
		if cur, err := st.Stamp(); err == nil {
			if cur == prev && prev != "" {
				return refreshMsg{stamp: cur, unchanged: true}
			}
			stamp = cur
		}
	}
	runs, err := b.Runs()
	if err != nil {
		stamp = ""
	}
	return refreshMsg{runs: runs, err: err, stamp: stamp}
}

// now is the clock of elapsed times; tests replace it.
var now = time.Now

func tick() tea.Cmd {
	return tea.Tick(tickInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// refresh reloads the stored runs after refreshInterval, off the UI goroutine.
func (m Model) refresh() tea.Cmd {
	b, prev := m.backend, m.stamp
	return tea.Tick(refreshInterval, func(time.Time) tea.Msg { return loadRuns(b, prev) })
}

// startReq is returned once a workflow and all its inputs are chosen.
type startReq struct {
	workflow string
	params   map[string]string
}

// focus is the pane that gets the keys when no overlay is open.
type focus int

const (
	focusRuns focus = iota
	focusSteps
	focusOutput
	numFocus
)

// ended is what the engine call of a run returned: the final run as the engine
// stored it (the last snapshot is dropped when the run was cancelled), or why a
// resume was refused (then run has no id).
type ended struct {
	run     store.Run
	refusal string
}

// runView is one entry of the sidebar: a live run of this session or a stored one.
type runView struct {
	key       int
	run       store.Run
	cursor    int // selected (visible) step row
	events    <-chan store.Run
	cancel    context.CancelFunc
	live      bool
	cancelled bool
	answered  string          // identity (gateID) of the last question answered here
	dismissed string          // identity (gateID) of the question whose dock was closed with esc
	follow    bool            // the cursor tracks the step that is running
	collapsed map[string]bool // step paths whose children are hidden
	result    <-chan ended    // receives how the engine call ended, before events is closed
}

// watching is true for a run another process is executing: it comes from the
// store (this session has no event stream for it), is not finished and its
// owner still sends heartbeats. Such a run keeps refreshing and can be
// answered, but not cancelled.
func (rv *runView) watching() bool {
	return rv.events == nil && !rv.run.Stale && (rv.run.Status == store.Running || rv.run.Status == store.Pending)
}

// abandoned is true for a stored run that claims to run but whose process is gone.
func (rv *runView) abandoned() bool {
	return rv.events == nil && rv.run.Stale && (rv.run.Status == store.Running || rv.run.Status == store.Pending)
}

// active is true while the run is going, here or elsewhere.
func (rv *runView) active() bool { return rv.live || rv.watching() }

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

// activeVisible is the index in rows() of the active step; if collapsing hides
// it, the nearest shown row above it (its collapsed parent). -1 if none.
func (rv *runView) activeVisible() int {
	all := rv.run.Rows()
	i := activeRow(all)
	if i < 0 {
		return -1
	}
	rows := rv.rows()
	for ; i >= 0; i-- {
		for j, r := range rows {
			if r.Path == all[i].Path {
				return j
			}
		}
	}
	return -1
}

// clampCursor keeps the cursor on a shown row.
func (rv *runView) clampCursor() {
	rv.cursor = max(min(rv.cursor, len(rv.rows())-1), 0)
}

// rows are the step rows shown: all, minus the children of collapsed steps.
func (rv *runView) rows() []store.Row {
	all := rv.run.Rows()
	if len(rv.collapsed) == 0 {
		return all
	}
	out := make([]store.Row, 0, len(all))
	skip := -1 // depth of the collapsed row whose children are skipped
	for _, r := range all {
		if skip >= 0 && r.Depth > skip {
			continue
		}
		skip = -1
		out = append(out, r)
		if rv.collapsed[r.Path] {
			skip = r.Depth
		}
	}
	return out
}

// hasChildren reports whether the row at path has nested rows (loop
// iterations, branches, deferred steps).
func (rv *runView) hasChildren(path string) bool {
	all := rv.run.Rows()
	for i, r := range all {
		if r.Path == path {
			return i+1 < len(all) && all[i+1].Depth > r.Depth
		}
	}
	return false
}

// gateID identifies the question a run currently waits on: step path (which
// includes loop iterations) plus question text. Whether the current question
// is already answered is derived from it, so it does not depend on seeing the
// snapshots in between (they may be dropped when the UI is behind).
func (rv *runView) gateID() (string, bool) {
	if !rv.active() {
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
	if !rv.active() {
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

// needsAnswer is true for a live run with a question that is not answered yet.
func (rv *runView) needsAnswer() bool {
	_, ok := rv.waiting()
	return ok && !rv.sent()
}

// Model is the session state.
type Model struct {
	backend   Backend
	workflows []workflow.Workflow
	runs      []*runView // newest first
	sel       int        // selected run (index into runs)
	nextKey   int
	width     int
	height    int
	frame     int    // spinner frame
	ticking   bool   // a tick is scheduled
	title     string // the window title last set

	focus    focus
	full     bool      // the output fills the screen
	overlays []overlay // modal stack; the last one gets the keys
	notice   string    // one-line message in the status bar

	vp     viewport.Model // the selected step's output
	vpKey  string         // run and step shown in vp
	vpText string         // wrapped content of vp

	fq           textinput.Model // run filter text
	filtering    bool            // the filter text is being edited
	statusFilter int             // index into statusFilters
	stamp        string          // fingerprint of the stored runs at the last reload
	failedLoads  int             // reloads in a row that failed
}

// anyLive reports whether a run is still going, here or in another process.
func (m Model) anyLive() bool {
	for _, rv := range m.runs {
		if rv.active() {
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
	m := Model{backend: b, workflows: ws, width: 100, height: 30, title: baseTitle, focus: focusRuns}
	m.vp = viewport.New(10, 5)
	m.vp.MouseWheelEnabled = true
	m.fq = textinput.New()
	m.fq.Prompt = ""
	m.fq.Placeholder = "name or status"
	for _, r := range past {
		m.runs = append(m.runs, &runView{key: m.nextKey, run: r})
		m.nextKey++
	}
	return m, nil
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return tea.Batch(tea.SetWindowTitle(baseTitle), m.refresh()) }

// Update implements tea.Model. After every message the window title follows
// the selected run; it is only sent when it changes.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	nm, cmd := m.update(msg)
	nm.sync()
	if t := nm.windowTitle(); t != nm.title {
		nm.title = t
		cmd = tea.Batch(cmd, tea.SetWindowTitle(t))
	}
	return nm, cmd
}

// sync brings the gate dock and the output pane in step with the selection.
func (m *Model) sync() {
	m.fixSel() // a new run or a new status may have hidden the selected run
	m.syncGate()
	m.syncOutput()
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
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
	case refreshMsg:
		if msg.err != nil {
			// A reload can fail for a moment (a run is being replaced); only a
			// lasting problem is shown.
			if m.failedLoads++; m.failedLoads >= failedRefreshes {
				m.notice = refreshPrefix + msg.err.Error()
			}
		} else {
			m.failedLoads = 0
			if strings.HasPrefix(m.notice, refreshPrefix) {
				m.notice = ""
			}
			m.stamp = msg.stamp
			if !msg.unchanged {
				m.mergeRuns(msg.runs)
			}
		}
		cmds := []tea.Cmd{m.refresh()}
		if !m.ticking && m.anyLive() {
			m.ticking = true
			cmds = append(cmds, tick())
		}
		return m, tea.Batch(cmds...)
	case runMsg:
		if rv := m.find(msg.key); rv != nil {
			rv.run = msg.run
			if i := rv.activeVisible(); rv.follow && i >= 0 {
				rv.cursor = i
			}
			rv.clampCursor()
			m.fixSel() // the new status may hide the run
			return m, waitRun(rv.key, rv.events, rv.result)
		}
	case doneMsg:
		if rv := m.find(msg.key); rv != nil {
			if msg.end.refusal != "" {
				// refused: the run is as stored, show why
				m.notice = "resume refused: " + msg.end.refusal
				if strings.Contains(msg.end.refusal, "changed since") {
					m.notice += " (use `blueprint resume --fix` to continue with the changed workflow)"
				}
				rv.live = false
				rv.cancel()
			} else {
				rv.finish(msg.end.run)
			}
			rv.result = nil
			m.fixSel()
		}
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tea.MouseMsg:
		m.wheel(msg)
	}
	return m, nil
}

// mergeRuns folds reloaded stored runs into the list. Runs this session owns
// (they have an event stream) are left alone: the engine's snapshots are
// authoritative. Other runs are replaced, unknown ones are added (newest first)
// and the selection stays on the same run.
func (m *Model) mergeRuns(fresh []store.Run) {
	byID := map[string]*runView{}
	owned := map[string]bool{} // ids of runs this session executes
	var starting []*runView    // session runs that have no id yet
	for _, rv := range m.runs {
		if rv.run.ID != "" {
			byID[rv.run.ID] = rv
			if rv.events != nil {
				owned[rv.run.ID] = true
			}
		} else if rv.live {
			starting = append(starting, rv)
		}
	}
	var selected *runView
	if m.sel < len(m.runs) {
		selected = m.runs[m.sel]
	}
	var added []*runView
	for _, r := range fresh {
		rv := byID[r.ID]
		switch {
		case rv == nil && (owned[r.Parent] || startedHere(starting, r)):
			// a run of this session, or a call made by one: the engine's
			// snapshots show it as soon as the first one arrives
		case rv == nil:
			added = append(added, &runView{key: m.nextKey, run: r})
			m.nextKey++
		case rv.events == nil:
			rv.run = r
			rv.clampCursor()
		}
	}
	// Runs deleted elsewhere vanish from the store; mark the ones this session
	// does not run as stale, so they cannot be watched or answered as ghosts.
	inStore := make(map[string]bool, len(fresh))
	for _, r := range fresh {
		inStore[r.ID] = true
	}
	for _, rv := range m.runs {
		if rv.run.ID != "" && rv.events == nil && !rv.live && !inStore[rv.run.ID] {
			rv.run.Stale = true // stays visible, but is no longer watched or answerable
		}
	}
	if len(added) > 0 {
		m.runs = append(added, m.runs...)
		if selected != nil {
			for i, rv := range m.runs {
				if rv == selected {
					m.sel = i
				}
			}
		}
	}
	m.fixSel()
}

// startedHere reports whether a stored run may be one of the session runs that
// did not get their id yet: a top-level run of the same workflow that started
// shortly after them. Runs that fail before they get an id are not live any
// more, so they stop hiding anything.
func startedHere(starting []*runView, r store.Run) bool {
	if r.Parent != "" {
		return false
	}
	for _, rv := range starting {
		if rv.run.Workflow == r.Workflow && !r.Started.Before(rv.run.Started) && r.Started.Sub(rv.run.Started) <= startWindow {
			return true
		}
	}
	return false
}

func (m Model) find(key int) *runView {
	for _, rv := range m.runs {
		if rv.key == key {
			return rv
		}
	}
	return nil
}

// selected is the selected run; nil if there is none or the filter hides it.
func (m Model) selected() *runView {
	if m.sel < len(m.runs) && m.matches(m.runs[m.sel]) {
		return m.runs[m.sel]
	}
	return nil
}

// top is the overlay that gets the keys, nil if there is none.
func (m Model) top() overlay {
	if n := len(m.overlays); n > 0 {
		return m.overlays[n-1]
	}
	return nil
}

func (m *Model) push(o overlay) { m.overlays = append(m.overlays, o) }

func (m *Model) pop() {
	if n := len(m.overlays); n > 0 {
		m.overlays = m.overlays[:n-1]
	}
}

// move selects the next (d=1) or previous run that the filter shows.
func (m *Model) move(d int) {
	vis := m.visible()
	if len(vis) == 0 {
		return
	}
	pos := 0
	for i, idx := range vis {
		if idx == m.sel {
			pos = i
		}
	}
	m.sel = vis[(pos+d+len(vis))%len(vis)]
}

func (m *Model) moveFocus(d int) {
	m.focus = focus((int(m.focus) + d + int(numFocus)) % int(numFocus))
}

func (m Model) handleKey(k tea.KeyMsg) (Model, tea.Cmd) {
	m.notice = ""
	if k.String() == "ctrl+c" {
		if c, ok := m.top().(*confirm); !ok || !c.quit {
			return m.quitRequest()
		}
	}
	if o := m.top(); o != nil {
		cmd := o.update(&m, k)
		return m, cmd
	}
	if m.filtering {
		m.filterKey(k)
		return m, nil
	}
	if m.full {
		m.fullKey(k)
		return m, nil
	}
	switch {
	case key.Matches(k, keys.Quit):
		return m.quitRequest()
	case key.Matches(k, keys.Help):
		m.push(&helpOverlay{})
		return m, nil
	case key.Matches(k, keys.New):
		m.openPalette()
		return m, nil
	case k.String() == "/":
		if m.focus == focusRuns {
			m.filtering = true
			m.fq.Focus()
		} else {
			m.openPalette()
		}
		return m, nil
	case key.Matches(k, keys.Cancel):
		m.askCancel()
		return m, nil
	case key.Matches(k, keys.Rerun):
		return m.rerun()
	case key.Matches(k, keys.Resume):
		return m.resume()
	case key.Matches(k, keys.Reopen):
		if rv := m.selected(); rv != nil {
			rv.dismissed = ""
		}
		return m, nil
	case key.Matches(k, keys.NextWait):
		m.jumpWait(1)
		return m, nil
	case key.Matches(k, keys.PrevWait):
		m.jumpWait(-1)
		return m, nil
	case key.Matches(k, keys.Status):
		m.statusFilter = (m.statusFilter + 1) % len(statusFilters)
		m.fixSel()
		return m, nil
	case key.Matches(k, keys.FocusNext):
		m.moveFocus(1)
		return m, nil
	case key.Matches(k, keys.FocusPrev):
		m.moveFocus(-1)
		return m, nil
	case key.Matches(k, keys.FocusLeft):
		m.focus = max(m.focus-1, focusRuns)
		return m, nil
	case key.Matches(k, keys.FocusRight):
		m.focus = min(m.focus+1, focusOutput)
		return m, nil
	}
	m.paneKey(k)
	return m, nil
}

// paneKey handles the keys of the focused pane.
func (m *Model) paneKey(k tea.KeyMsg) {
	up, down := key.Matches(k, keys.Up), key.Matches(k, keys.Down)
	switch m.focus {
	case focusRuns:
		switch {
		case up:
			m.move(-1)
		case down:
			m.move(1)
		case key.Matches(k, keys.Top), key.Matches(k, keys.Bottom):
			if vis := m.visible(); len(vis) > 0 {
				m.sel = vis[0]
				if key.Matches(k, keys.Bottom) {
					m.sel = vis[len(vis)-1]
				}
			}
		case key.Matches(k, keys.Full):
			m.focus = focusSteps
		}
	case focusSteps:
		rv := m.selected()
		switch {
		case up:
			m.moveCursor(-1)
		case down:
			m.moveCursor(1)
		case key.Matches(k, keys.Top):
			m.moveCursor(-1 << 20)
		case key.Matches(k, keys.Bottom):
			m.moveCursor(1 << 20)
		case key.Matches(k, keys.Full):
			m.full = rv != nil
		case key.Matches(k, keys.Toggle):
			m.toggleCollapse()
		case key.Matches(k, keys.Follow):
			m.followAgain()
		case key.Matches(k, keys.PageUp), key.Matches(k, keys.PageDown):
			m.scrollKey(k)
		}
	default:
		switch {
		case key.Matches(k, keys.Full):
			m.full = m.selected() != nil
		case key.Matches(k, keys.Follow):
			m.followAgain()
		default:
			m.scrollKey(k)
		}
	}
}

// scrollKey scrolls the output viewport.
func (m *Model) scrollKey(k tea.KeyMsg) {
	m.syncOutput()
	switch {
	case key.Matches(k, keys.Up):
		m.vp.ScrollUp(1)
	case key.Matches(k, keys.Down):
		m.vp.ScrollDown(1)
	case key.Matches(k, keys.PageUp):
		m.vp.PageUp()
	case key.Matches(k, keys.PageDown):
		m.vp.PageDown()
	case key.Matches(k, keys.Top):
		m.vp.GotoTop()
	case key.Matches(k, keys.Bottom):
		m.vp.GotoBottom()
	}
}

// fullKey handles the keys of the full-screen output.
func (m *Model) fullKey(k tea.KeyMsg) {
	switch {
	case key.Matches(k, keys.Back), key.Matches(k, keys.Full), key.Matches(k, keys.Quit):
		m.full = false
	case key.Matches(k, keys.Help):
		m.push(&helpOverlay{})
	case key.Matches(k, keys.Follow):
		m.followAgain()
	default:
		m.scrollKey(k)
	}
}

// wheel scrolls the output with the mouse wheel; nothing else uses the mouse.
func (m *Model) wheel(ev tea.MouseMsg) {
	if ev.Action != tea.MouseActionPress {
		return
	}
	d := 0
	switch ev.Button {
	case tea.MouseButtonWheelUp:
		d = -3
	case tea.MouseButtonWheelDown:
		d = 3
	default:
		return
	}
	if g, ok := m.top().(*gateOverlay); ok {
		g.scroll(d)
		return
	}
	if m.top() != nil {
		return
	}
	m.syncOutput()
	if d < 0 {
		m.vp.ScrollUp(-d)
	} else {
		m.vp.ScrollDown(d)
	}
}

func (m *Model) moveCursor(d int) {
	if rv := m.selected(); rv != nil {
		rows := rv.rows()
		rv.cursor = max(min(rv.cursor+d, len(rows)-1), 0)
		// Follow the running step again once the cursor is back on it.
		rv.follow = rv.live && rv.cursor == rv.activeVisible()
	}
}

// followAgain puts the cursor on the running step and tails its output.
func (m *Model) followAgain() {
	rv := m.selected()
	if rv == nil || !rv.live {
		return
	}
	rv.follow = true
	if i := rv.activeVisible(); i >= 0 {
		rv.cursor = i
	}
	m.syncOutput()
	m.vp.GotoBottom()
}

// toggleCollapse collapses or expands the loop or parallel step under the cursor.
func (m *Model) toggleCollapse() {
	rv := m.selected()
	if rv == nil {
		return
	}
	rows := rv.rows()
	if rv.cursor >= len(rows) {
		return
	}
	p := rows[rv.cursor].Path
	if !rv.hasChildren(p) {
		return
	}
	if rv.collapsed == nil {
		rv.collapsed = map[string]bool{}
	}
	rv.collapsed[p] = !rv.collapsed[p]
	rv.clampCursor()
	if rv.follow {
		if i := rv.activeVisible(); i >= 0 {
			rv.cursor = i
		}
	}
}

// quitRequest quits, after a confirmation if runs are still live.
func (m Model) quitRequest() (Model, tea.Cmd) {
	n := 0
	for _, rv := range m.runs {
		if rv.live {
			n++
		}
	}
	if n == 0 {
		return m, tea.Quit
	}
	m.overlays = nil
	m.push(&confirm{
		title: "Quit blueprint?",
		text:  plural(n, "run", "runs") + " still live. Quitting cancels them.",
		quit:  true,
		yes:   func(m *Model) tea.Cmd { return m.quitNow() },
	})
	return m, nil
}

// quitNow cancels every live run and quits. The title is restored by
// RestoreTitle, which the caller of the program runs on every way out.
func (m *Model) quitNow() tea.Cmd {
	for _, rv := range m.runs {
		rv.stop()
	}
	return tea.Quit
}

// askCancel asks before cancelling the selected live run.
func (m *Model) askCancel() {
	rv := m.selected()
	if rv != nil && rv.watching() {
		m.notice = "started elsewhere, can't cancel"
		return
	}
	if rv == nil || !rv.live {
		m.notice = "no live run selected"
		return
	}
	m.push(&confirm{
		title: "Cancel run?",
		text:  runLabel(rv.run, nil) + " is still running. Cancelling stops it; you can resume it later with R.",
		yes:   func(*Model) tea.Cmd { rv.stop(); return nil },
	})
}

// rerun starts the selected run's workflow again, with its params prefilled in the form.
func (m Model) rerun() (Model, tea.Cmd) {
	rv := m.selected()
	if rv == nil {
		return m, nil
	}
	for _, wf := range m.workflows {
		if wf.Name != rv.run.Workflow {
			continue
		}
		if len(wf.ParamNames()) == 0 {
			return m, m.startRun(startReq{workflow: wf.Name, params: map[string]string{}})
		}
		m.push(newForm(wf, rv.run.Params))
		return m, nil
	}
	m.notice = "workflow " + rv.run.Workflow + " not found"
	return m, nil
}

func (m *Model) openPalette() {
	if len(m.workflows) == 0 {
		m.notice = "no workflows found in .blueprint/workflows/"
		return
	}
	m.push(newPalette(m.workflows))
}

// waitingRuns are the indexes of the runs that need an answer, newest first.
func (m Model) waitingRuns() []int {
	var out []int
	for i, rv := range m.runs {
		if rv.needsAnswer() {
			out = append(out, i)
		}
	}
	return out
}

// jumpWait selects the next (d=1) or previous run that needs an answer and opens its gate.
func (m *Model) jumpWait(d int) {
	ws := m.waitingRuns()
	if len(ws) == 0 {
		m.notice = "no run is waiting for an answer"
		return
	}
	pos := -1
	for i, idx := range ws {
		if idx == m.sel {
			pos = i
		}
	}
	next := ws[(max(pos, 0)+d+len(ws))%len(ws)]
	if pos < 0 && d > 0 {
		next = ws[0]
	}
	m.statusFilter, m.filtering = 0, false
	m.fq.SetValue("")
	m.sel = next
	m.runs[next].dismissed = ""
}

// syncGate keeps the gate dock in step with the selected run: a dock whose
// question is gone (answered, run switched) is closed, and a dock opens for a
// waiting run unless the user dismissed this very question or another overlay is open.
func (m *Model) syncGate() {
	if g, ok := m.top().(*gateOverlay); ok {
		rv := m.selected()
		if rv == nil || rv.key != g.runKey || rv.sent() {
			m.pop()
		} else if id, ok := rv.gateID(); !ok || id != g.id {
			m.pop()
		}
	}
	if m.top() != nil {
		return
	}
	rv := m.selected()
	if rv == nil {
		return
	}
	id, ok := rv.gateID()
	if !ok || rv.sent() || rv.dismissed == id {
		return
	}
	if step, ok := rv.waiting(); ok {
		m.push(newGate(rv, id, step))
	}
}

// start runs the workflow in the background and selects the new run.
func (m *Model) startRun(req startReq) tea.Cmd {
	backend := m.backend
	ch, result, cancel := spawn(func(ctx context.Context, send func(store.Run)) ended {
		run, err := backend.Run(ctx, req.workflow, req.params, send)
		if run.ID == "" && err != nil {
			send(store.Run{Workflow: req.workflow, Status: store.Failed, Error: err.Error()})
		}
		return ended{run: run}
	})
	rv := &runView{
		key: m.nextKey, events: ch, result: result, cancel: cancel, live: true, follow: true,
		run: store.Run{Workflow: req.workflow, Params: req.params, Status: store.Pending, Started: time.Now()},
	}
	m.nextKey++
	m.runs = append([]*runView{rv}, m.runs...)
	m.sel = 0
	m.overlays = nil
	m.statusFilter, m.filtering, m.full = 0, false, false
	m.fq.SetValue("")
	m.focus = focusSteps
	if !m.ticking {
		m.ticking = true
		return tea.Batch(waitRun(rv.key, ch, result), tick())
	}
	return waitRun(rv.key, ch, result)
}

// resume continues the selected stopped, failed or stale run in this session,
// in the same sidebar entry.
func (m Model) resume() (Model, tea.Cmd) {
	rv := m.selected()
	if rv == nil || rv.live || !rv.run.Resumable() {
		m.notice = "no resumable run selected"
		return m, nil
	}
	backend, id := m.backend, rv.run.ID
	ch, result, cancel := spawn(func(ctx context.Context, send func(store.Run)) ended {
		run, err := backend.Resume(ctx, id, false, send)
		end := ended{run: run}
		if run.ID == "" && err != nil {
			end.refusal = err.Error()
		}
		return end
	})
	// rv.run stays as stored until the engine's first snapshot arrives; a
	// refusal is shown as a notice (see doneMsg) and changes nothing.
	rv.events, rv.result, rv.cancel, rv.live, rv.cancelled, rv.follow = ch, result, cancel, true, false, true
	m.statusFilter, m.filtering, m.full = 0, false, false
	m.fq.SetValue("")
	m.focus = focusSteps
	if !m.ticking {
		m.ticking = true
		return m, tea.Batch(waitRun(rv.key, ch, result), tick())
	}
	return m, waitRun(rv.key, ch, result)
}

// spawn runs call in the background with a send function for run snapshots. It
// returns the snapshot stream, the channel that receives how call ended (filled
// before the stream is closed) and the func that cancels call.
func spawn(call func(ctx context.Context, send func(store.Run)) ended) (<-chan store.Run, <-chan ended, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan store.Run, 64)
	result := make(chan ended, 1)
	go func() {
		defer close(ch)
		result <- call(ctx, dropOldestSender(ctx, ch))
	}()
	return ch, result, cancel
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

// waitRun waits for the next snapshot of a run. When the stream ends it reports
// how the engine call ended, as sent on result (nil: no report).
func waitRun(key int, ch <-chan store.Run, result <-chan ended) tea.Cmd {
	return func() tea.Msg {
		if r, ok := <-ch; ok {
			return runMsg{key, r}
		}
		select {
		case end := <-result:
			return doneMsg{key, end}
		default:
			return doneMsg{key: key}
		}
	}
}

// stop cancels a live run; stored runs are unaffected.
func (rv *runView) stop() {
	if rv.live && rv.cancel != nil {
		rv.cancelled = true
		rv.cancel()
	}
}

// finish is called when the run's event stream ends; final is the run the
// engine returned. A cancelled run's final snapshot is dropped, so the returned
// run tells how it really ended: stopped, or failed after its defers ran.
func (rv *runView) finish(final store.Run) {
	rv.live = false
	if rv.cancel != nil {
		rv.cancel()
	}
	unfinished := func() bool { return rv.run.Status == store.Running || rv.run.Status == store.Pending }
	if rv.cancelled && unfinished() && final.ID == rv.run.ID && final.ID != "" {
		rv.run = final
	}
	switch {
	case rv.cancelled && unfinished():
		// nothing better is stored: the run is stopped and can be resumed
		rv.run.Status, rv.run.Error = store.Stopped, "cancelled"
	case unfinished():
		rv.run.Status, rv.run.Error = store.Failed, "interrupted"
	}
}
