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
)

// ErrNotFound is returned when a run does not exist.
var ErrNotFound = errors.New("run not found")

// StepResult is the stored outcome of one step.
type StepResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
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

// Step returns the result with the given id.
func (r Run) Step(id string) (StepResult, bool) {
	for _, s := range r.Steps {
		if s.ID == id {
			return s, true
		}
	}
	return StepResult{}, false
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

// List returns all runs, newest first.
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
	sort.Slice(runs, func(i, j int) bool { return runs[i].ID > runs[j].ID })
	return runs, nil
}
