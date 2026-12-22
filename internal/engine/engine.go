// Package engine runs a workflow's steps in order and records the results.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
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

// stepError reports which step failed; the run's error message is built from it.
type stepError struct {
	ID  string
	Err error
}

func (e *stepError) Error() string { return fmt.Sprintf("step %q failed: %v", e.ID, e.Err) }
func (e *stepError) Unwrap() error { return e.Err }

// fatalError wraps store errors: they abort the run without touching step state.
type fatalError struct{ err error }

func (e fatalError) Error() string { return e.err.Error() }
func (e fatalError) Unwrap() error { return e.err }

// loopInfo is the `.loop` template variable inside a loop block.
type loopInfo struct{ Index, Max int }

// runner holds the state of one run.
type runner struct {
	Engine
	run *store.Run
	env []string
}

// Run executes wf with already-resolved params. The returned run is always
// populated; the error is non-nil if a step or the store failed.
func (e Engine) Run(ctx context.Context, wf workflow.Workflow, params map[string]string) (store.Run, error) {
	run := store.Run{
		ID: store.NewID(), Workflow: wf.Name, Params: params,
		Status: store.Running, Started: time.Now().UTC(),
		Steps: pending(wf.Steps),
	}
	r := &runner{Engine: e, run: &run, env: []string{
		"DEV_FLOW_RUN_ID=" + run.ID, "DEV_FLOW_RUN_DIR=" + e.Store.Dir(run.ID),
	}}
	if err := r.save(); err != nil {
		return run, err
	}
	if err := r.steps(ctx, wf, wf.Steps, run.Steps, nil); err != nil {
		var fatal fatalError
		if errors.As(err, &fatal) {
			return run, fatal.err
		}
		run.Status, run.Error = store.Failed, err.Error()
		if serr := r.save(); serr != nil {
			return run, serr
		}
		return run, err
	}
	run.Status = store.Success
	return run, r.save()
}

func pending(steps []workflow.Step) []store.StepResult {
	out := make([]store.StepResult, len(steps))
	for i, s := range steps {
		out[i] = store.StepResult{ID: s.ID, Status: store.Pending}
		if s.Loop != nil {
			out[i].Max = s.Loop.Max
		}
	}
	return out
}

// save stores a snapshot of the run and notifies OnUpdate.
func (r *runner) save() error {
	snap := r.run.Clone()
	if err := r.Store.Save(snap); err != nil {
		return err
	}
	if r.OnUpdate != nil {
		r.OnUpdate(snap)
	}
	return nil
}

// update is save for use inside steps: a store failure aborts the whole run.
func (r *runner) update() error {
	if err := r.save(); err != nil {
		return fatalError{err}
	}
	return nil
}

// steps runs steps in order, writing into results (same length and order).
func (r *runner) steps(ctx context.Context, wf workflow.Workflow, steps []workflow.Step, results []store.StepResult, loop *loopInfo) error {
	for i, s := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.step(ctx, wf, s, &results[i], loop); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) step(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, loop *loopInfo) error {
	skipped, err := r.execute(ctx, wf, s, res, loop)
	var fatal fatalError
	if errors.As(err, &fatal) {
		return err
	}
	switch {
	case err != nil:
		res.Status, res.Error = store.Failed, err.Error()
	case skipped:
		res.Status = store.Skipped
	default:
		res.Status = store.Success
	}
	if uerr := r.update(); uerr != nil {
		return uerr
	}
	if err == nil || s.AllowFailure {
		return nil
	}
	var se *stepError
	if errors.As(err, &se) { // keep the innermost failing step
		return err
	}
	return &stepError{ID: s.ID, Err: err}
}

// execute evaluates the condition, then runs the step body.
func (r *runner) execute(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, loop *loopInfo) (skipped bool, err error) {
	if s.When != "" {
		ok, err := r.evalBool(s.When, loop)
		if err != nil {
			return false, fmt.Errorf("when: %w", err)
		}
		if !ok {
			return true, nil
		}
	}
	res.Status = store.Running
	if err := r.update(); err != nil {
		return false, err
	}
	if s.Loop != nil {
		return false, r.loop(ctx, wf, s, res)
	}
	res.Output, err = r.exec(ctx, wf, s, loop)
	return false, err
}

// loop is do-while: run the block, then stop when until is true or max is reached.
func (r *runner) loop(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult) error {
	l := s.Loop
	for n := 1; n <= l.Max; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		res.Iterations = append(res.Iterations, store.Iteration{Index: n, Steps: pending(l.Steps)})
		if err := r.update(); err != nil {
			return err
		}
		info := &loopInfo{Index: n, Max: l.Max}
		if err := r.steps(ctx, wf, l.Steps, res.Iterations[n-1].Steps, info); err != nil {
			return err
		}
		if l.Until == "" {
			continue
		}
		done, err := r.evalBool(l.Until, info)
		if err != nil {
			return fmt.Errorf("until: %w", err)
		}
		if done {
			return nil
		}
	}
	if l.Until != "" {
		return fmt.Errorf("max iterations reached (%d)", l.Max)
	}
	return nil
}

func (r *runner) exec(ctx context.Context, wf workflow.Workflow, s workflow.Step, loop *loopInfo) (string, error) {
	command, stdin := s.Run, ""
	if s.Prompt != "" {
		command, stdin = wf.Agent, s.Prompt
		if s.Agent != "" {
			command = s.Agent
		}
		prompt, err := r.render(stdin, loop)
		if err != nil {
			return "", err
		}
		stdin = prompt
	} else {
		cmd, err := r.render(command, loop)
		if err != nil {
			return "", err
		}
		command = cmd
	}
	if s.Dir != "" {
		dir, err := r.render(s.Dir, loop)
		if err != nil {
			return "", fmt.Errorf("dir: %w", err)
		}
		command = "cd " + shellQuote(dir) + " && " + command
	}
	return r.Exec.Exec(ctx, command, stdin, r.env)
}

// shellQuote quotes s as one word for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// evalBool renders a condition that must produce "true" or "false".
func (r *runner) evalBool(text string, loop *loopInfo) (bool, error) {
	out, err := r.render(text, loop)
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(out) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("condition must render true or false, got %q", strings.TrimSpace(out))
}

// render expands {{.params.x}}, {{.steps.id.output}}, {{.run.id}}, {{.run.dir}} and, in loops, {{.loop.index}}.
func (r *runner) render(text string, loop *loopInfo) (string, error) {
	steps := map[string]map[string]any{}
	for id, s := range r.run.Latest() {
		steps[id] = map[string]any{"output": s.Output, "status": s.Status, "iterations": len(s.Iterations)}
	}
	data := map[string]any{
		"params": r.run.Params,
		"steps":  steps,
		"run":    map[string]string{"id": r.run.ID, "dir": r.Store.Dir(r.run.ID)},
	}
	if loop != nil {
		data["loop"] = map[string]int{"index": loop.Index, "max": loop.Max}
	}
	t, err := template.New("step").Funcs(workflow.Funcs()).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	return buf.String(), nil
}
