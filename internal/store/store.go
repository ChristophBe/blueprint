// Package store persists workflow runs as JSON files.
package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Status values for runs and steps.
const (
	Pending = "pending"
	Running = "running"
	Success = "success"
	Failed  = "failed"
	Skipped = "skipped"
	Waiting = "waiting" // a step asks a human and waits for the answer
	// Stopped is a run the user stopped; its state is kept so it can be resumed.
	Stopped = "stopped"
)

// ErrNotFound is returned when a run does not exist.
var ErrNotFound = errors.New("run not found")

// ErrTakenOver is returned by SaveOwned when the stored run has another Owner:
// a resume took the run over from an engine that was only paused.
var ErrTakenOver = errors.New("run was resumed by another process")

// StepResult is the stored outcome of one step. A loop step has no output of
// its own: Max is its iteration limit and Iterations holds one entry per pass.
type StepResult struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"` // rendered step description
	Status      string `json:"status"`
	Output      string `json:"output"`
	// Data is the parsed output of a step with output_format (json). Numbers
	// are json.Number, also after a reload from disk. Output keeps the raw
	// text. Never mutate it in place; replace it.
	Data       any         `json:"data,omitempty"`
	Error      string      `json:"error,omitempty"`
	Max        int         `json:"max,omitempty"`
	Iterations []Iteration `json:"iterations,omitempty"`
	// Started and Ended bound the step's execution. Both are zero for steps that
	// never ran, and for runs stored before these fields existed; readers must
	// treat a zero value as "unknown" (no duration is shown) and never fail on it.
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	// set on input/approve steps: what is asked, and of which kind ("input" or "approve")
	Kind     string `json:"kind,omitempty"`
	Question string `json:"question,omitempty"`
	Default  string `json:"default,omitempty"`
	// Deferred holds the results of a defer step's body. The defer itself stays
	// pending while registered, runs at scope exit and is skipped if it never
	// registered or never got to run (e.g. after a store error).
	Deferred []StepResult `json:"deferred,omitempty"`
	// Attempt is the number of the current (or last) attempt of a step with
	// retry; 0 for steps without one.
	Attempt int `json:"attempt,omitempty"`
	// Branches holds the results of a parallel step's branches, one per step of
	// the block, in declaration order.
	Branches []StepResult `json:"branches,omitempty"`
	// Call is the ID of the child run of a call step, and CallWorkflow its
	// workflow name. Gates inside the child are answered on that run.
	Call         string `json:"call,omitempty"`
	CallWorkflow string `json:"call_workflow,omitempty"`
	// CallWaiting is set while the child run waits for a human: "<step>: <question>".
	// The step itself stays running; the answer goes to the child run (Call).
	CallWaiting string `json:"call_waiting,omitempty"`
	// CallGate is the gate the child run (or, through nested calls, a run
	// further down) waits on, so a UI can answer it without opening the child.
	CallGate *Gate `json:"call_gate,omitempty"`
}

// Gate is an input/approve step that waits for a human. The answer goes to
// the step Step of the run Run, which may be a called run.
type Gate struct {
	Run      string `json:"run"`
	Step     string `json:"step"`
	Kind     string `json:"kind"`
	Question string `json:"question"`
	Default  string `json:"default,omitempty"`
}

// Answer is a human's response to a waiting input/approve step.
type Answer struct {
	Text     string `json:"text"`
	Approved bool   `json:"approved"` // approve steps only
}

// Iteration is the results of the inner steps of one loop pass.
type Iteration struct {
	Index int          `json:"index"`
	Steps []StepResult `json:"steps"`
}

// Row is a step in display order; Depth is 1 for steps inside a loop.
// Path identifies the step stably across snapshots: step ids joined by "/",
// with the iteration number after a loop id ("l/2/c"), "defer" after a defer
// id ("d/defer/c") and "parallel" after a parallel id ("p/parallel/c").
// Ids alone are not unique across iterations.
type Row struct {
	Step  StepResult
	Depth int
	Path  string
}

// Run is the stored state of one workflow execution.
type Run struct {
	ID       string            `json:"id"`
	Workflow string            `json:"workflow"`
	Name     string            `json:"name,omitempty"` // per-run name: the workflow's run_name or the user's override
	Params   map[string]string `json:"params"`
	Vars     map[string]string `json:"vars,omitempty"`
	// VarData holds vars assigned by set_json; it shadows Vars of the same name.
	VarData map[string]any `json:"var_data,omitempty"`
	Status  string         `json:"status"`
	Error   string         `json:"error,omitempty"`
	Started time.Time      `json:"started"`
	Steps   []StepResult   `json:"steps"`
	// Parent is the id of the run that called this one. A run with a parent
	// that is still "running" while the parent is not was orphaned (the
	// parent's process died); nothing stops or cleans it up.
	Parent string `json:"parent,omitempty"`
	// Warnings are non-fatal problems, e.g. a run_name or description that
	// failed to render.
	Warnings []string `json:"warnings,omitempty"`
	// Stale is set by Get and List (never stored) for a run that is stored as
	// running or pending but whose owner stopped sending heartbeats: its
	// process was killed or crashed, so it will never move on.
	Stale bool `json:"-"`
	// Def fingerprints the workflow steps the run started with; a resume is
	// refused when the workflow changed since.
	Def string `json:"def,omitempty"`
	// Owner is a token of the engine that runs it: set when a run starts and
	// renewed by every resume. An engine that finds another owner in the stored
	// run has been taken over (it was paused, not dead) and must stop writing.
	Owner string `json:"owner,omitempty"`
}

// Heartbeat timing: a running engine touches the run's alive file every
// HeartbeatEvery; a run nothing has written to for StaleAfter is stale.
//
// StaleAfter is generous (12 beats) so clock skew between machines sharing a
// run dir, or a short suspend of the owner, does not make live runs look dead.
const (
	HeartbeatEvery = 5 * time.Second
	StaleAfter     = 60 * time.Second
	aliveFile      = "alive"
)

// now is the clock of the stale detection; tests replace it.
var now = time.Now

// Limits for the one-line texts stored on a run: its name and step descriptions.
const (
	MaxNameLen        = 120
	MaxDescriptionLen = 200
)

// NoLimit as the max of OneLine means "do not cut". Any max <= 0 means the
// same, so never pass a computed width without checking it first.
const NoLimit = 0

// OneLine normalizes user-controlled text into one safe line. It is the single
// implementation used by the engine, the CLI and the UI. ANSI escape sequences
// are removed as a whole, whitespace (tab, newline ...) collapses to one space,
// other control characters vanish, the result is trimmed and cut to max runes
// ("…" marks a cut; max <= NoLimit, i.e. 0 or less, means no limit). A cut is
// trimmed again, so the result may be shorter than max.
func OneLine(s string, max int) string {
	s = ansi.Strip(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r) || r == '\u2028' || r == '\u2029':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if rs := []rune(s); max > 0 && len(rs) > max {
		s = strings.TrimSpace(string(rs[:max-1])) + "…"
	}
	return s
}

// Latest returns the most recent executed result of every step by id,
// including steps inside loops (the last iteration in which they ran).
func (r Run) Latest() map[string]StepResult {
	m := map[string]StepResult{}
	collect(m, r.Steps)
	return m
}

func collect(m map[string]StepResult, steps []StepResult) {
	for _, s := range steps {
		if _, seen := m[s.ID]; !seen || s.Status != Pending {
			m[s.ID] = s
		}
		for _, it := range s.Iterations {
			collect(m, it.Steps)
		}
		collect(m, s.Deferred)
		collect(m, s.Branches)
	}
}

// Resumable reports whether the run can be continued from its saved steps: it
// was stopped, failed, or its process died (stale). A finished run and a run
// that is still alive are not resumable.
func (r Run) Resumable() bool {
	return r.Status == Stopped || r.Status == Failed || r.Stale
}

// Step returns the latest result with the given id (inner loop steps included).
func (r Run) Step(id string) (StepResult, bool) {
	s, ok := r.Latest()[id]
	return s, ok
}

// Waiting returns the step that currently waits for a human answer, if any.
func (r Run) Waiting() (StepResult, bool) {
	for _, row := range r.Rows() {
		if row.Step.Status == Waiting {
			return row.Step, true
		}
	}
	return StepResult{}, false
}

// WaitingSteps returns every step that waits for a human answer, in display
// order. Parallel branches can wait at once.
func (r Run) WaitingSteps() []StepResult {
	var out []StepResult
	for _, row := range r.Rows() {
		if row.Step.Status == Waiting {
			out = append(out, row.Step)
		}
	}
	return out
}

// Gates returns every gate the run is blocked on, in display order: its own
// waiting steps and one gate per call step whose child waits (a child with
// several waiting branches reports only its first one on the call step).
func (r Run) Gates() []Gate {
	var out []Gate
	for _, row := range r.Rows() {
		s := row.Step
		if s.Status == Waiting {
			out = append(out, Gate{Run: r.ID, Step: s.ID, Kind: s.Kind, Question: s.Question, Default: s.Default})
		} else if s.Status == Running && s.CallGate != nil {
			out = append(out, *s.CallGate)
		}
	}
	return out
}

// Gate returns the first gate the run is blocked on (see Gates): its own
// waiting step, or one of a called run, however deeply nested.
func (r Run) Gate() (Gate, bool) {
	if gs := r.Gates(); len(gs) > 0 {
		return gs[0], true
	}
	return Gate{}, false
}

// Rows lists the steps in display order: a loop is followed by the steps of
// its current (last) iteration.
func (r Run) Rows() []Row {
	var rows []Row
	var walk func([]StepResult, int, string)
	walk = func(steps []StepResult, depth int, prefix string) {
		for _, s := range steps {
			path := prefix + s.ID
			rows = append(rows, Row{Step: s, Depth: depth, Path: path})
			if n := len(s.Iterations); n > 0 {
				walk(s.Iterations[n-1].Steps, depth+1, fmt.Sprintf("%s/%d/", path, s.Iterations[n-1].Index))
			}
			walk(s.Deferred, depth+1, path+"/defer/")
			walk(s.Branches, depth+1, path+"/parallel/")
		}
	}
	walk(r.Steps, 0, "")
	return rows
}

// Clone returns a copy that shares no step state with r.
func (r Run) Clone() Run {
	r.Steps = cloneSteps(r.Steps)
	r.Warnings = slices.Clone(r.Warnings)
	if r.Vars != nil {
		vars := make(map[string]string, len(r.Vars))
		for k, v := range r.Vars {
			vars[k] = v
		}
		r.Vars = vars
	}
	// The map is copied because set_json adds to it while a snapshot is
	// written. The values are not: they are never mutated once stored (the
	// engine hands templates a CopyData).
	r.VarData = maps.Clone(r.VarData)
	return r
}

// Var returns the value of a workflow var as templates see it: the structured
// value of a set_json var, otherwise its string. Readers of a run's vars
// should use this (and VarNames) instead of reading Vars and VarData
// themselves, so the shadowing rule (VarData wins over Vars) lives in one place.
func (r Run) Var(name string) (any, bool) {
	if v, ok := r.VarData[name]; ok {
		return v, true
	}
	v, ok := r.Vars[name]
	return v, ok
}

// VarNames returns the names of all vars of the run, sorted.
func (r Run) VarNames() []string {
	names := make([]string, 0, len(r.Vars)+len(r.VarData))
	for k := range r.Vars {
		names = append(names, k)
	}
	for k := range r.VarData {
		if _, dup := r.Vars[k]; !dup {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

// TemplateData returns a deep copy of a parsed value for use in a template.
// Like CopyData, but numbers become int64 (integers that fit) or float64, so
// that comparisons such as {{gt .n 0}} and arithmetic work. An integer too big
// for int64 stays a json.Number, which keeps all its digits.
func TemplateData(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = TemplateData(e)
		}
		return m
	case []any:
		l := make([]any, len(x))
		for i, e := range x {
			l[i] = TemplateData(e)
		}
		return l
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		if !strings.ContainsAny(string(x), ".eE") {
			return x // integer beyond int64
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
	}
	return v
}

// CopyData returns a deep copy of a parsed value (objects, lists and scalars
// as produced by encoding/json). Templates get copies, because functions such
// as Sprig's set, unset, append and merge modify maps and slices in place.
func CopyData(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = CopyData(e)
		}
		return m
	case []any:
		l := make([]any, len(x))
		for i, e := range x {
			l[i] = CopyData(e)
		}
		return l
	}
	return v
}

func cloneSteps(steps []StepResult) []StepResult {
	if steps == nil {
		return nil
	}
	out := make([]StepResult, len(steps))
	for i, s := range steps {
		if s.Iterations != nil {
			its := make([]Iteration, len(s.Iterations))
			for j, it := range s.Iterations {
				its[j] = Iteration{Index: it.Index, Steps: cloneSteps(it.Steps)}
			}
			s.Iterations = its
		}
		s.Deferred = cloneSteps(s.Deferred)
		s.Branches = cloneSteps(s.Branches)
		out[i] = s
	}
	return out
}

// Store keeps runs under Root/<run-id>/run.json.
type Store struct{ Root string }

// NewID returns a sortable, unique run id.
func NewID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Dir returns the directory of a run.
func (s Store) Dir(id string) string { return filepath.Join(s.Root, id) }

// Save writes the run, replacing any previous state.
func (s Store) Save(r Run) error {
	if err := os.MkdirAll(s.Dir(r.ID), 0o755); err != nil {
		return fmt.Errorf("save run: %w", err)
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("save run: %w", err)
	}
	// Write to a temp file and rename it over run.json, so a concurrent Get (the
	// TUI, `blueprint answer`, MCP tools read runs of other goroutines/processes)
	// never sees a half-written file.
	tmp, err := os.CreateTemp(s.Dir(r.ID), "run-*.json.tmp")
	if err != nil {
		return fmt.Errorf("save run: %w", err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save run: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save run: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.Dir(r.ID), "run.json")); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save run: %w", err)
	}
	if r.Status != Running && r.Status != Pending {
		_ = os.Remove(filepath.Join(s.Dir(r.ID), aliveFile)) // best effort: the heartbeat is over
	}
	return nil
}

// SaveOwned is a compare-and-swap on the run's Owner: it writes r like Save
// unless the stored run has an Owner other than owner; then it writes nothing
// and returns ErrTakenOver. A run not stored yet (the first save) is written.
//
// A stored run.json that cannot be read or parsed is an error, never
// overwritten: the owner is unknown, so a write could destroy a run that another
// process owns. Save replaces the file atomically (temp file and rename), so such
// a file does not come from an interrupted save. A run stored without an owner
// (older versions) is only written by a caller that passes "", as a resume does.
//
// The caller must hold the run's Lock: the check and the write are only atomic
// with respect to others who take it. An engine saves under it, and so does a
// resume while it sets the new owner, so a paused engine's save lands either
// before the claim (the resume reads it) or after (it sees the new owner).
func (s Store) SaveOwned(r Run, owner string) error {
	stored, err := s.storedOwner(r.ID)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("save run %s: %w", r.ID, err)
	case stored != owner:
		return fmt.Errorf("run %s: %w", r.ID, ErrTakenOver)
	}
	return s.Save(r)
}

// storedOwner reads the Owner of the stored run. A missing run.json is
// reported as os.ErrNotExist.
func (s Store) storedOwner(id string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.Dir(id), "run.json"))
	if err != nil {
		return "", err
	}
	var stored struct {
		Owner string `json:"owner"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return "", fmt.Errorf("read owner: %w", err)
	}
	return stored.Owner, nil
}

// Touch records that the engine of the run is alive. It keeps an "alive" file
// in the run dir; Save removes it once the run is finished. Nothing else reads
// it, so it is no artifact of the run.
func (s Store) Touch(id string) error {
	path := filepath.Join(s.Dir(id), aliveFile)
	t := now()
	err := os.Chtimes(path, t, t)
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("touch run: %w", err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return fmt.Errorf("touch run: %w", err)
	}
	return nil
}

// LockExpiry is how long a claim from Lock holds before it counts as
// abandoned (its owner died between Lock and unlock). A claim is held for
// milliseconds, so this only has to outlast a slow disk. It is exported so that
// a caller that waits for a claim can outlast a leftover one.
const LockExpiry = 30 * time.Second

// Beat is Touch for the engine that owns the run: it fails with ErrTakenOver,
// and touches nothing, once the stored run has another Owner. The check is not
// under the claim, so it only narrows the window in which a paused engine that
// woke up keeps the alive file of a resumed run fresh; SaveOwned is the guard.
func (s Store) Beat(id, owner string) error {
	stored, err := s.storedOwner(id)
	if err != nil {
		return fmt.Errorf("touch run %s: %w", id, err)
	}
	if stored != owner {
		return fmt.Errorf("run %s: %w", id, ErrTakenOver)
	}
	return s.Touch(id)
}

// Lock claims the run for a short critical section, e.g. a resume that checks
// the run and marks it running; hold it no longer than that. It fails when
// another claim is held, or with ErrNotFound when the run has no directory (it
// is not stored yet): Lock creates nothing. The returned func releases the
// claim. A claim older than LockExpiry is taken over.
func (s Store) Lock(id string) (unlock func(), err error) {
	if id == "" || id == "." || id == ".." || id != filepath.Base(id) {
		return nil, fmt.Errorf("lock run: invalid id %q", id)
	}
	if fi, err := os.Stat(s.Dir(id)); err != nil || !fi.IsDir() {
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("lock run: %w: %s", ErrNotFound, id)
		}
		return nil, fmt.Errorf("lock run: %w", err)
	}
	path := filepath.Join(s.Dir(id), "lock")
	for range 2 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			// A unique token identifies the claim: file systems reuse inode
			// numbers, so os.SameFile could mistake a later claim for this one.
			token := NewID()
			_, werr := f.WriteString(token)
			cerr := f.Close()
			if err := errors.Join(werr, cerr); err != nil {
				_ = os.Remove(path)
				return nil, fmt.Errorf("lock run: %w", err)
			}
			return func() {
				// Only our own claim: after an expiry the file may be someone else's.
				if cur, err := os.ReadFile(path); err == nil && string(cur) == token {
					_ = os.Remove(path)
				}
			}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("lock run: %w", err)
		}
		if err := removeExpired(path); err != nil {
			return nil, fmt.Errorf("lock run: %w", err)
		}
	}
	return nil, fmt.Errorf("run %s is being resumed by another process", id)
}

// removeExpired removes the claim at path if it is older than LockExpiry. The
// file is moved to a unique name first and checked to be the file that was
// judged expired: removing by path could delete a fresh claim that another
// process created after taking over the same expired one. A fresh claim moved
// by mistake is put back; the window in which a third process could claim
// meanwhile is tiny and only exists after a crash.
func removeExpired(path string) error {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if now().Sub(fi.ModTime()) <= LockExpiry {
		return nil
	}
	aside := path + "." + NewID()
	if err := os.Rename(path, aside); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // someone else removed it
		}
		return err
	}
	if moved, err := os.Stat(aside); err == nil && !os.SameFile(fi, moved) {
		_ = os.Link(aside, path) // fails if a claim exists again: then the moved one stays gone
	}
	return os.Remove(aside)
}

// markStale sets r.Stale for an unfinished run without a recent sign of life:
// neither its state nor its heartbeat was written lately.
func (s Store) markStale(r *Run) {
	r.Stale = false
	if r.Status != Running && r.Status != Pending {
		return
	}
	var last time.Time
	for _, name := range []string{"run.json", aliveFile} {
		if fi, err := os.Stat(filepath.Join(s.Dir(r.ID), name)); err == nil && fi.ModTime().After(last) {
			last = fi.ModTime()
		}
	}
	r.Stale = !last.IsZero() && now().Sub(last) > StaleAfter
}

// Stamp is a cheap fingerprint of the stored runs (it only stats files). It
// changes when a run is added or written, and every StaleAfter so that a run
// whose owner vanished is noticed (the time bucket is StaleAfter/2 long, so a
// dead run is noticed at most StaleAfter/2 after it turned stale). Reload with
// List when it changes. The cost is two stats per run, so O(runs) per call.
// Unreadable run files are skipped: they just do not contribute to the stamp.
func (s Store) Stamp() (string, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("stamp runs: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d;", now().UnixNano()/int64(StaleAfter/2))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b.WriteString(e.Name())
		for _, name := range []string{"run.json", aliveFile} {
			if fi, err := os.Stat(filepath.Join(s.Dir(e.Name()), name)); err == nil {
				fmt.Fprintf(&b, ":%d", fi.ModTime().UnixNano())
			}
		}
		b.WriteByte(';')
	}
	return b.String(), nil
}

// Get loads a run by id.
func (s Store) Get(id string) (Run, error) {
	data, err := os.ReadFile(filepath.Join(s.Dir(id), "run.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Run{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return Run{}, fmt.Errorf("get run: %w", err)
	}
	// UseNumber keeps numbers in Data and VarData exact (json.Number), as they
	// are right after parsing; a float64 would lose big integers.
	var r Run
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&r); err != nil {
		return Run{}, fmt.Errorf("get run %s: %w", id, err)
	}
	r = r.Normalize()
	s.markStale(&r)
	return r, nil
}

// Normalize sanitizes the user-controlled texts of a run (name, step
// descriptions, warnings). The engine already stores them sanitized; this
// covers runs written by older versions or edited by hand, so everything that
// reads a run from disk can show these texts without sanitizing them again.
func (r Run) Normalize() Run {
	r = r.Clone()
	r.Name = OneLine(r.Name, MaxNameLen)
	for i, w := range r.Warnings {
		r.Warnings[i] = OneLine(w, MaxDescriptionLen)
	}
	var norm func([]StepResult)
	norm = func(steps []StepResult) {
		for i := range steps {
			steps[i].Description = OneLine(steps[i].Description, MaxDescriptionLen)
			for j := range steps[i].Iterations {
				norm(steps[i].Iterations[j].Steps)
			}
			norm(steps[i].Deferred)
		}
	}
	norm(r.Steps)
	return r
}

// List returns all runs, newest (by start time) first.
func (s Store) List() ([]Run, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	var runs []Run
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		r, err := s.Get(e.Name())
		if errors.Is(err, ErrNotFound) {
			continue // the run directory exists, its first Save has not landed yet
		}
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	sort.Slice(runs, func(i, j int) bool { // ids only have second resolution
		if !runs[i].Started.Equal(runs[j].Started) {
			return runs[i].Started.After(runs[j].Started)
		}
		return runs[i].ID > runs[j].ID
	})
	return runs, nil
}

// Answers travel as files so any process can answer a run: Root/<run>/answers/<step>.json.

func (s Store) answerPath(runID, stepID string) (string, error) {
	for _, id := range []string{runID, stepID} {
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
			return "", fmt.Errorf("invalid id %q", id)
		}
	}
	return filepath.Join(s.Dir(runID), "answers", stepID+".json"), nil
}

// PutAnswer stores the answer for a step atomically.
func (s Store) PutAnswer(runID, stepID string, a Answer) error {
	path, err := s.answerPath(runID, stepID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("put answer: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("put answer: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("put answer: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("put answer: %w", err)
	}
	return nil
}

// TakeAnswer returns and removes the answer for a step; ok is false when there is none yet.
func (s Store) TakeAnswer(runID, stepID string) (a Answer, ok bool, err error) {
	path, err := s.answerPath(runID, stepID)
	if err != nil {
		return Answer{}, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Answer{}, false, nil
	}
	if err != nil {
		return Answer{}, false, fmt.Errorf("take answer: %w", err)
	}
	_ = os.Remove(path) // consumed, even if unreadable, so it cannot be taken twice
	if err := json.Unmarshal(data, &a); err != nil {
		return Answer{}, false, fmt.Errorf("take answer %s/%s: %w", runID, stepID, err)
	}
	return a, true, nil
}

// ClearAnswer drops a stale answer for a step.
func (s Store) ClearAnswer(runID, stepID string) error {
	path, err := s.answerPath(runID, stepID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear answer: %w", err)
	}
	return nil
}
