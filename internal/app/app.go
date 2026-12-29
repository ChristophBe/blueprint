// Package app is the single entry point shared by the CLI, MCP server and TUI.
package app

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/ChristophBe/blueprint/internal/engine"
	"github.com/ChristophBe/blueprint/internal/executor"
	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

// App operates on one project directory.
type App struct {
	Dir  string          // project root
	Exec engine.Executor // nil = real shell in Dir
	Poll time.Duration   // how often waiting steps look for an answer (0 = default)
}

// Pending is a step waiting for a human answer.
type Pending struct {
	RunID    string `json:"run_id"`
	Workflow string `json:"workflow"`
	Name     string `json:"name,omitempty"`
	Step     string `json:"step"`
	Kind     string `json:"kind"` // "input" or "approve"
	Question string `json:"question"`
	Default  string `json:"default,omitempty"`
}

func (a App) workflowsDir() string { return filepath.Join(a.Dir, ".blueprint", "workflows") }
func (a App) store() store.Store {
	return store.Store{Root: filepath.Join(a.Dir, ".blueprint", "runs")}
}

// Workflows lists the project's workflow templates.
func (a App) Workflows() ([]workflow.Workflow, error) { return workflow.Load(a.workflowsDir()) }

// Option tunes one Run.
type Option func(*runOptions)

type runOptions struct{ name string }

// WithName names the run, replacing the workflow's run_name. The name is
// normalized to one line (store.OneLine). An empty name is a no-op: the
// workflow's run_name applies. A name that is blank after normalization is
// ignored with a run warning.
func WithName(name string) Option { return func(o *runOptions) { o.name = name } }

// Run executes the named workflow, see RunWith. It uses the workflow's run_name.
func (a App) Run(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run)) (store.Run, error) {
	return a.RunWith(ctx, name, params, onUpdate)
}

// RunWith executes the named workflow. onUpdate (optional) sees every state
// change and must not block. The run is returned even when it failed; a zero
// run (empty ID) means it never started (unknown workflow, bad params).
// Problems with the run's name or step descriptions never fail the run: they
// are recorded in the run's Warnings.
func (a App) RunWith(ctx context.Context, name string, params map[string]string, onUpdate func(store.Run), opts ...Option) (store.Run, error) {
	var o runOptions
	for _, f := range opts {
		f(&o)
	}
	wfs, err := a.Workflows()
	if err != nil {
		return store.Run{}, err
	}
	w, ok := findWorkflow(wfs, name)
	if !ok {
		return store.Run{}, fmt.Errorf("unknown workflow %q", name)
	}
	resolved, err := w.ResolveParams(params)
	if err != nil {
		return store.Run{}, err
	}
	return a.engine(wfs, o.name, onUpdate).Run(ctx, w, resolved)
}

// findWorkflow returns the workflow called name.
func findWorkflow(wfs []workflow.Workflow, name string) (workflow.Workflow, bool) {
	for _, w := range wfs {
		if w.Name == name {
			return w, true
		}
	}
	return workflow.Workflow{}, false
}

// Resume continues a stopped, failed or stale run from its saved steps, see
// engine.Engine.Resume. A zero run (empty ID) means it did not restart (not
// resumable, unknown or changed workflow).
func (a App) Resume(ctx context.Context, runID string, onUpdate func(store.Run)) (store.Run, error) {
	return a.resume(ctx, runID, false, onUpdate)
}

// ResumeFix is Resume for a workflow that was edited since the run: it may have
// changed from the first unfinished step on (see engine.Engine.Fix).
func (a App) ResumeFix(ctx context.Context, runID string, onUpdate func(store.Run)) (store.Run, error) {
	return a.resume(ctx, runID, true, onUpdate)
}

func (a App) resume(ctx context.Context, runID string, fix bool, onUpdate func(store.Run)) (store.Run, error) {
	prev, err := a.store().Get(runID)
	if err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	if prev.Parent != "" {
		// a child belongs to its caller's call step; run alone it has no caller
		return store.Run{}, fmt.Errorf("run %s was called by run %s and cannot be resumed on its own: resume run %s", runID, prev.Parent, prev.Parent)
	}
	wfs, err := a.Workflows()
	if err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: load workflows: %w", runID, err)
	}
	w, ok := findWorkflow(wfs, prev.Workflow)
	if !ok {
		return store.Run{}, fmt.Errorf("unknown workflow %q", prev.Workflow)
	}
	e := a.engine(wfs, "", onUpdate)
	e.Fix = fix
	return e.Resume(ctx, w, prev)
}

// engine builds the engine that runs the project's workflows wfs.
func (a App) engine(wfs []workflow.Workflow, runName string, onUpdate func(store.Run)) engine.Engine {
	var ex engine.Executor = executor.Shell{Dir: a.Dir}
	if a.Exec != nil {
		ex = a.Exec
	}
	st := a.store()
	resolve := func(n string) (workflow.Workflow, bool) { return findWorkflow(wfs, n) }
	return engine.Engine{Exec: ex, Store: st, Answers: st, Poll: a.Poll, RunName: runName, OnUpdate: onUpdate, Resolver: resolve}
}

// Get returns one stored run.
func (a App) Get(runID string) (store.Run, error) { return a.store().Get(runID) }

// Runs lists stored runs, newest first.
func (a App) Runs() ([]store.Run, error) { return a.store().List() }

// Stamp is a cheap fingerprint of the stored runs; Runs need only be reloaded
// when it changes.
func (a App) Stamp() (string, error) { return a.store().Stamp() }

// Result returns the stored output of a step. An empty step means the last one.
func (a App) Result(runID, step string) (string, error) {
	s, err := a.stepResult(runID, step)
	return s.Output, err
}

// ResultData returns the stored output of a step and, for a step with
// output_format, its parsed data (nil otherwise).
func (a App) ResultData(runID, step string) (string, any, error) {
	s, err := a.stepResult(runID, step)
	return s.Output, s.Data, err
}

// ResultStep returns the stored result of a step. An empty step means the last one.
func (a App) ResultStep(runID, step string) (store.StepResult, error) {
	return a.stepResult(runID, step)
}

func (a App) stepResult(runID, step string) (store.StepResult, error) {
	r, err := a.store().Get(runID)
	if err != nil {
		return store.StepResult{}, err
	}
	if step == "" {
		if len(r.Steps) == 0 {
			return store.StepResult{}, fmt.Errorf("run %s has no steps", runID)
		}
		return r.Steps[len(r.Steps)-1], nil
	}
	s, ok := r.Step(step)
	if !ok {
		return store.StepResult{}, fmt.Errorf("run %s has no step %q", runID, step)
	}
	return s, nil
}

// Pending lists the steps that wait for an answer, newest run first.
func (a App) Pending() ([]Pending, error) {
	runs, err := a.store().List()
	if err != nil {
		return nil, err
	}
	var out []Pending
	for _, r := range runs {
		if r.Status != store.Running {
			continue
		}
		for _, w := range r.WaitingSteps() {
			out = append(out, Pending{RunID: r.ID, Workflow: r.Workflow, Name: r.Name, Step: w.ID, Kind: w.Kind, Question: w.Question, Default: w.Default})
		}
	}
	return out, nil
}

// Answer responds to the waiting step of a run. For approve steps ans.Approved
// decides; input steps cannot be rejected. The run may live in another process.
func (a App) Answer(runID, stepID string, ans store.Answer) error {
	st := a.store()
	r, err := st.Get(runID)
	if err != nil {
		return err
	}
	// Parallel branches can wait at once: any waiting step may be answered.
	var w store.StepResult
	ok := false
	for _, row := range r.Rows() {
		if row.Step.Status == store.Waiting && row.Step.ID == stepID {
			w, ok = row.Step, true
			break
		}
	}
	if !ok {
		return fmt.Errorf("step %q of run %s is not waiting for an answer", stepID, runID)
	}
	if w.Kind == "input" && !ans.Approved {
		return fmt.Errorf("step %q is an input step and cannot be rejected", stepID)
	}
	return st.PutAnswer(runID, stepID, ans)
}
