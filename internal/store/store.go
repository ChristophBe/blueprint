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
	"sort"
	"time"
)

// Status values for runs and steps.
const (
	Pending = "pending"
	Running = "running"
	Success = "success"
	Failed  = "failed"
	Skipped = "skipped"
)

// ErrNotFound is returned when a run does not exist.
var ErrNotFound = errors.New("run not found")

// StepResult is the stored outcome of one step. A loop step has no output of
// its own: Max is its iteration limit and Iterations holds one entry per pass.
type StepResult struct {
	ID         string      `json:"id"`
	Status     string      `json:"status"`
	Output     string      `json:"output"`
	Error      string      `json:"error,omitempty"`
	Max        int         `json:"max,omitempty"`
	Iterations []Iteration `json:"iterations,omitempty"`
}

// Iteration is the results of the inner steps of one loop pass.
type Iteration struct {
	Index int          `json:"index"`
	Steps []StepResult `json:"steps"`
}

// Row is a step in display order; Depth is 1 for steps inside a loop.
type Row struct {
	Step  StepResult
	Depth int
}

// Run is the stored state of one workflow execution.
type Run struct {
	ID       string            `json:"id"`
	Workflow string            `json:"workflow"`
	Params   map[string]string `json:"params"`
	Status   string            `json:"status"`
	Error    string            `json:"error,omitempty"`
	Started  time.Time         `json:"started"`
	Steps    []StepResult      `json:"steps"`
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
	}
}

// Step returns the latest result with the given id (inner loop steps included).
func (r Run) Step(id string) (StepResult, bool) {
	s, ok := r.Latest()[id]
	return s, ok
}

// Rows lists the steps in display order: a loop is followed by the steps of
// its current (last) iteration.
func (r Run) Rows() []Row {
	var rows []Row
	var walk func([]StepResult, int)
	walk = func(steps []StepResult, depth int) {
		for _, s := range steps {
			rows = append(rows, Row{Step: s, Depth: depth})
			if n := len(s.Iterations); n > 0 {
				walk(s.Iterations[n-1].Steps, depth+1)
			}
		}
	}
	walk(r.Steps, 0)
	return rows
}

// Clone returns a copy that shares no step state with r.
func (r Run) Clone() Run {
	r.Steps = cloneSteps(r.Steps)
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
	return r, nil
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
