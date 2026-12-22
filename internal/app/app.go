// Package app is the single entry point shared by the CLI, MCP server and TUI.
package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/ChristophBe/dev-flow/internal/engine"
	"github.com/ChristophBe/dev-flow/internal/executor"
	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// App operates on one project directory.
type App struct {
	Dir  string          // project root
	Exec engine.Executor // nil = real shell in Dir
}

func (a App) workflowsDir() string { return filepath.Join(a.Dir, ".dev-flow", "workflows") }
func (a App) store() store.Store   { return store.Store{Root: filepath.Join(a.Dir, ".dev-flow", "runs")} }

// Workflows lists the project's workflow templates.
func (a App) Workflows() ([]workflow.Workflow, error) { return workflow.Load(a.workflowsDir()) }

// Run executes the named workflow. onUpdate (optional) sees every state change.
// The run is returned even when it failed.
func (a App) Run(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run)) (store.Run, error) {
	wfs, err := a.Workflows()
	if err != nil {
		return store.Run{}, err
	}
	for _, w := range wfs {
		if w.Name != name {
			continue
		}
		resolved, err := w.ResolveParams(params)
		if err != nil {
			return store.Run{}, err
		}
		var ex engine.Executor = executor.Shell{Dir: a.Dir}
		if a.Exec != nil {
			ex = a.Exec
		}
		return engine.Engine{Exec: ex, Store: a.store(), OnUpdate: onUpdate}.Run(ctx, w, resolved)
	}
	return store.Run{}, fmt.Errorf("unknown workflow %q", name)
}

// Runs lists stored runs, newest first.
func (a App) Runs() ([]store.Run, error) { return a.store().List() }

// Result returns the stored output of a step. An empty step means the last one.
func (a App) Result(runID, step string) (string, error) {
	r, err := a.store().Get(runID)
	if err != nil {
		return "", err
	}
	if step == "" {
		if len(r.Steps) == 0 {
			return "", fmt.Errorf("run %s has no steps", runID)
		}
		return r.Steps[len(r.Steps)-1].Output, nil
	}
	s, ok := r.Step(step)
	if !ok {
		return "", fmt.Errorf("run %s has no step %q", runID, step)
	}
	return s.Output, nil
}
