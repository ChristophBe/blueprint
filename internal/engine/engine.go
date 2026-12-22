// Package engine runs a workflow's steps in order and records the results.
package engine

import (
	"bytes"
	"context"
	"fmt"
	"text/template"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// Executor runs one shell command.
type Executor interface {
	Exec(ctx context.Context, command, stdin string, env []string) (string, error)
}

// Saver persists run state and tells where a run keeps its files.
type Saver interface {
	Save(store.Run) error
	Dir(id string) string
}

// Engine wires an Executor and a Saver. OnUpdate (optional) receives a
// snapshot of the run after every state change.
type Engine struct {
	Exec     Executor
	Store    Saver
	OnUpdate func(store.Run)
}

// Run executes wf with already-resolved params. The returned run is always
// populated; the error is non-nil if a step or the store failed.
func (e Engine) Run(ctx context.Context, wf workflow.Workflow, params map[string]string) (store.Run, error) {
	run := store.Run{
		ID: store.NewID(), Workflow: wf.Name, Params: params,
		Status: store.Running, Started: time.Now().UTC(),
	}
	for _, s := range wf.Steps {
		run.Steps = append(run.Steps, store.StepResult{ID: s.ID, Status: store.Pending})
	}
	if err := e.update(run); err != nil {
		return run, err
	}

	env := []string{"DEV_FLOW_RUN_ID=" + run.ID, "DEV_FLOW_RUN_DIR=" + e.Store.Dir(run.ID)}
	for i, s := range wf.Steps {
		run.Steps[i].Status = store.Running
		if err := e.update(run); err != nil {
			return run, err
		}

		out, err := e.runStep(ctx, wf, s, run, env)
		run.Steps[i].Output = out
		if err != nil {
			run.Steps[i].Status, run.Steps[i].Error = store.Failed, err.Error()
			run.Status, run.Error = store.Failed, fmt.Sprintf("step %q failed: %v", s.ID, err)
			if serr := e.update(run); serr != nil {
				return run, serr
			}
			return run, fmt.Errorf("step %q: %w", s.ID, err)
		}
		run.Steps[i].Status = store.Success
		if err := e.update(run); err != nil {
			return run, err
		}
	}
	run.Status = store.Success
	return run, e.update(run)
}

func (e Engine) runStep(ctx context.Context, wf workflow.Workflow, s workflow.Step, run store.Run, env []string) (string, error) {
	if s.Run != "" {
		cmd, err := render(s.Run, run)
		if err != nil {
			return "", err
		}
		return e.Exec.Exec(ctx, cmd, "", env)
	}
	prompt, err := render(s.Prompt, run)
	if err != nil {
		return "", err
	}
	return e.Exec.Exec(ctx, wf.Agent, prompt, env)
}

func (e Engine) update(r store.Run) error {
	if err := e.Store.Save(r); err != nil {
		return err
	}
	if e.OnUpdate != nil {
		snap := r
		snap.Steps = append([]store.StepResult(nil), r.Steps...)
		e.OnUpdate(snap)
	}
	return nil
}

// render expands {{.params.x}} and {{.steps.id.output}} in text.
func render(text string, run store.Run) (string, error) {
	steps := map[string]map[string]string{}
	for _, s := range run.Steps {
		steps[s.ID] = map[string]string{"output": s.Output, "status": s.Status}
	}
	t, err := template.New("step").Funcs(workflow.Funcs()).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, map[string]any{"params": run.Params, "steps": steps}); err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	return buf.String(), nil
}
