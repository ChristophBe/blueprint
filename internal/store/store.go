// Package store persists workflow runs as JSON files.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
)

// ErrNotFound is returned when a run does not exist.
var ErrNotFound = errors.New("run not found")

// StepResult is the stored outcome of one step. A loop step has no output of
// its own: Max is its iteration limit and Iterations holds one entry per pass.
type StepResult struct {
	ID          string      `json:"id"`
	Description string      `json:"description,omitempty"` // rendered step description
	Status      string      `json:"status"`
	Output      string      `json:"output"`
	Error       string      `json:"error,omitempty"`
	Max         int         `json:"max,omitempty"`
	Iterations  []Iteration `json:"iterations,omitempty"`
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
// with the iteration number after a loop id ("l/2/c") and "defer" after a
// defer id ("d/defer/c"). Ids alone are not unique across iterations.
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
	Status   string            `json:"status"`
	Error    string            `json:"error,omitempty"`
	Started  time.Time         `json:"started"`
	Steps    []StepResult      `json:"steps"`
	// Warnings are non-fatal problems, e.g. a run_name or description that
	// failed to render.
	Warnings []string `json:"warnings,omitempty"`
}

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
	}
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
		}
	}
	walk(r.Steps, 0, "")
	return rows
}

// Clone returns a copy that shares no step state with r.
func (r Run) Clone() Run {
	r.Steps = cloneSteps(r.Steps)
	r.Warnings = slices.Clone(r.Warnings)
	return r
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
	if err := os.WriteFile(filepath.Join(s.Dir(r.ID), "run.json"), data, 0o644); err != nil {
		return fmt.Errorf("save run: %w", err)
	}
	return nil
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
	var r Run
	if err := json.Unmarshal(data, &r); err != nil {
		return Run{}, fmt.Errorf("get run %s: %w", id, err)
	}
	return r.Normalize(), nil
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
