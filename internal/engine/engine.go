// Package engine runs a workflow's steps in order and records the results.
package engine

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

// Executor runs one shell command.
type Executor interface {
	Exec(ctx context.Context, command, stdin string, env []string) (string, error)
}

// StreamExecutor is an Executor that can also report output while the command
// runs. The engine uses it when available to show live progress.
type StreamExecutor interface {
	Executor
	ExecStream(ctx context.Context, command, stdin string, env []string, w io.Writer) (string, error)
}

// streamInterval throttles the snapshots sent for streamed output. It is a
// variable so tests can turn the throttle off instead of sleeping.
var streamInterval = 100 * time.Millisecond

// Saver persists run state and tells where a run keeps its files. Get and Lock
// are what Resume needs to re-read a run under a claim (store.Store implements
// them all).
type Saver interface {
	Save(store.Run) error
	Dir(id string) string
	// Get returns the stored run.
	Get(id string) (store.Run, error)
	// Lock claims the run for a short critical section; the returned func
	// releases the claim. It fails while another claim is held.
	Lock(id string) (unlock func(), err error)
	// Touch records that the engine of the run is alive. A run that waits at a
	// gate or in a long step writes no state, so without the heartbeat other
	// processes would take it for dead (stale).
	Touch(id string) error
}

// HeartbeatEvery is how often a running engine touches its run; tests shorten it.
var HeartbeatEvery = store.HeartbeatEvery

// Answers delivers the human answers to input/approve steps. TakeAnswer
// returns and removes an answer once there is one.
type Answers interface {
	TakeAnswer(runID, stepID string) (store.Answer, bool, error)
	ClearAnswer(runID, stepID string) error
}

// maxLiveOutput caps the output of a running step that is published through
// OnUpdate. Beyond it only the head is kept, so the live output is always a
// prefix of the final output (which is never truncated).
const maxLiveOutput = 256 << 10

// Engine wires an Executor and a Saver. OnUpdate (optional) receives a
// snapshot of the run after every state change. Calls are serialized and in
// order, but may come from a goroutine that copies command output; OnUpdate
// must not block (a slow consumer stalls the running command), so a consumer
// that needs to wait should hand the snapshot off without blocking.
// Answers (optional) is needed for input/approve steps; Poll is how often it
// is asked (default 200ms).
type Engine struct {
	Exec     Executor
	Store    Saver
	Answers  Answers
	Poll     time.Duration
	RunName  string // overrides the workflow's run_name
	OnUpdate func(store.Run)
	// Sleep (optional) replaces the real sleep of wait steps; tests use it to
	// avoid waiting. It returns early with ctx.Err() when ctx is cancelled.
	Sleep func(ctx context.Context, d time.Duration) error
	// DeferTimeout bounds each deferred block that sets no timeout of its own
	// (default 10 minutes).
	DeferTimeout time.Duration
	// Resolver finds the workflow of a call step by name. Without it call
	// steps fail.
	Resolver func(name string) (workflow.Workflow, bool)
	// CallLimit (optional) replaces MaxCallsPerTree; tests use a small one.
	CallLimit int
	// Fix lets Resume continue with a changed workflow: the finished steps must
	// be unchanged, the first unfinished step and the rest may differ.
	Fix bool

	depth  int         // nesting of call steps above this run
	parent string      // run id of the calling run, if any
	budget *callBudget // calls of the whole call tree; created by the root run
}

// maxCallDepth caps nested calls; static validation already rejects cycles.
const maxCallDepth = 10

// errRejected is the error of an approve step the human rejected.
var errRejected = errors.New("rejected")

type abortKey struct{}

// WithAbort returns a ctx whose deferred blocks are cut short when abort is
// done. Without it, defers ignore cancellation of ctx entirely; the CLI uses
// this for "press ctrl+c again to abort the cleanup".
func WithAbort(ctx, abort context.Context) context.Context {
	return context.WithValue(ctx, abortKey{}, abort)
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
	// mu guards run against the goroutines that publish streamed command
	// output: every write to the run's steps and every Clone happens under it.
	mu  sync.Mutex
	run *store.Run
	env []string
	// notify serializes snapshot delivery. It is taken before mu, and a
	// snapshot is taken and delivered while holding it, so OnUpdate sees
	// snapshots in order and never concurrently.
	notify sync.Mutex
}

// mutate changes the run state under the lock.
func (r *runner) mutate(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

// maxWarnings caps run.Warnings: a description that fails inside a loop would
// otherwise add a warning per iteration and step.
const maxWarnings = 10

// warn records a non-fatal problem. Duplicates are dropped and the list is capped.
func (r *runner) warn(msg string) {
	msg = store.OneLine(msg, store.MaxDescriptionLen)
	r.mutate(func() {
		w := r.run.Warnings
		switch {
		case slices.Contains(w, msg):
		case len(w) < maxWarnings:
			r.run.Warnings = append(w, msg)
		case len(w) == maxWarnings:
			r.run.Warnings = append(w, "further warnings are not shown")
		}
	})
}

// defaultDeferTimeout bounds each deferred block, which runs detached from cancellation.
const defaultDeferTimeout = 10 * time.Minute

// maxRunErrorLen caps the run error exposed to defers (.run.error and
// BLUEPRINT_RUN_ERROR). An executor error can embed command output; a single
// environment string over ~128KB makes exec fail with E2BIG, and the cleanup
// would never run. The full text stays in the stored run.
const maxRunErrorLen = 32 << 10

// outcome is how the scope that ended turned out; defer bodies see it as
// .run.status, .run.error and the BLUEPRINT_RUN_* env vars.
type outcome struct{ status, err string }

// scope is the workflow, one loop iteration or one running defer body. It
// collects the defers registered while it runs. outcome is non-nil only inside
// a defer body (including loops within it), where it is shared, not copied.
type scope struct {
	defers  []deferred
	loop    *loopInfo
	outcome *outcome
}

type deferred struct {
	step workflow.Step
	res  *store.StepResult
}

// Run executes wf with already-resolved params. The returned run is always
// populated; the error is non-nil if a step or the store failed.
//
// When ctx is cancelled the run ends as stopped, not failed, and its defers do
// not run: they stay pending so the run can be resumed with Resume (a defer
// that removed the worktree would destroy what the resume needs).
func (e Engine) Run(ctx context.Context, wf workflow.Workflow, params map[string]string) (store.Run, error) {
	run := store.Run{
		ID: store.NewID(), Workflow: wf.Name, Params: params,
		Status: store.Running, Started: time.Now().UTC(),
		Steps: pending(wf.Steps), Parent: e.parent,
	}
	if len(wf.Vars) > 0 {
		run.Vars = make(map[string]string, len(wf.Vars))
		for k, v := range wf.Vars {
			run.Vars[k] = v
		}
	}
	def, err := definition(wf)
	if err != nil {
		return run, err
	}
	run.Def = def
	if run.StepDefs, err = stepDefs(wf.Steps); err != nil {
		return run, err
	}
	if run.Setup, err = setup(wf); err != nil {
		return run, err
	}
	return e.start(ctx, wf, run, false)
}

// Resume continues a stored run that is not finished (stopped, failed or
// stale) under its ID, keeping vars and the name. Steps that finished
// (see finished) are kept; the first unfinished step and everything after it
// run again from their start, a cut-off loop, parallel or call step included.
// Defers are always registered again (see restart) so cleanup still runs at the
// end. Re-run steps should be idempotent. A zero run (empty ID) means the run
// was refused: it is finished or alive, its defers already ran, or the
// workflow changed. Resume claims the run only while it checks it and marks it
// running; from then on the running state keeps a second resume out. A call
// step that was cut off runs again as a new child run; the stopped child it
// leaves behind is not cleaned up (see docs/ARCHITECTURE.md).
func (e Engine) Resume(ctx context.Context, wf workflow.Workflow, prev store.Run) (store.Run, error) {
	run, err := e.claim(wf, prev)
	if err != nil {
		return store.Run{}, err
	}
	return e.start(ctx, wf, run, true)
}

// claim checks that prev can be resumed with wf and saves it as running. The
// claim on the run is released right after that save, not when the run ends:
// it is a short critical section (see store.Store.Lock).
func (e Engine) claim(wf workflow.Workflow, prev store.Run) (store.Run, error) {
	id := prev.ID
	unlock, err := e.Store.Lock(id)
	if err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: %w", id, err)
	}
	defer unlock()
	// Re-read under the claim: another resume may have restarted the run.
	if prev, err = e.Store.Get(id); err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: %w", id, err)
	}
	run := prev.Clone()
	run.Status, run.Error, run.Stale = store.Running, "", false
	if e.Fix {
		if run, err = fixRun(wf, prev, run); err != nil {
			return store.Run{}, err
		}
	} else if err := checkResumable(wf, prev); err != nil {
		return store.Run{}, err
	}
	restart(wf.Steps, run.Steps)
	// The run now shows as alive, so a second resume is refused.
	if err := e.Store.Save(run); err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: %w", id, err)
	}
	return run, nil
}

// fixRun replaces the steps of run (a copy of prev) from the first unfinished
// step on with those of wf, and refreshes the fingerprints.
func fixRun(wf workflow.Workflow, prev, run store.Run) (store.Run, error) {
	k, err := checkFixable(wf, prev)
	if err != nil {
		return store.Run{}, err
	}
	run.Steps = append(run.Steps[:k], pending(wf.Steps[k:])...)
	if run.Def, err = definition(wf); err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: %w", prev.ID, err)
	}
	if run.StepDefs, err = stepDefs(wf.Steps); err != nil {
		return store.Run{}, fmt.Errorf("resume run %s: %w", prev.ID, err)
	}
	const warning = "resumed with a changed workflow"
	if run.Def != prev.Def && !slices.Contains(run.Warnings, warning) {
		run.Warnings = append(run.Warnings, warning)
	}
	return run, nil
}

// checkStatus reports why prev cannot be resumed by its state, or nil.
func checkStatus(prev store.Run) error {
	if !prev.Resumable() {
		return fmt.Errorf("run %s is %s and cannot be resumed", prev.ID, prev.Status)
	}
	return nil
}

// checkDefers reports a defer of prev that already ran, or nil: the defers
// undid what the finished steps made (e.g. removed a worktree). isDefer tells
// which stored steps are defers.
func checkDefers(prev store.Run, isDefer func(i int) bool) error {
	for i, res := range prev.Steps {
		if isDefer(i) && deferRan(res) {
			return fmt.Errorf("run %s cannot be resumed: its defer %q already ran", prev.ID, res.ID)
		}
	}
	return nil
}

// checkResumable reports why prev cannot be resumed with wf, or nil.
func checkResumable(wf workflow.Workflow, prev store.Run) error {
	if err := checkStatus(prev); err != nil {
		return err
	}
	if len(prev.Steps) != len(wf.Steps) {
		return fmt.Errorf("workflow %q changed since run %s: it had %d steps, now %d", wf.Name, prev.ID, len(prev.Steps), len(wf.Steps))
	}
	for i, s := range wf.Steps {
		if prev.Steps[i].ID != s.ID {
			return fmt.Errorf("workflow %q changed since run %s: step %d was %q, now %q", wf.Name, prev.ID, i+1, prev.Steps[i].ID, s.ID)
		}
	}
	if err := checkDefers(prev, func(i int) bool { return wf.Steps[i].Defer != nil }); err != nil {
		return err
	}
	if prev.Def != "" {
		def, err := definition(wf)
		if err != nil {
			return fmt.Errorf("resume run %s: %w", prev.ID, err)
		}
		if prev.Def != def {
			return fmt.Errorf("workflow %q changed since run %s", wf.Name, prev.ID)
		}
	}
	return nil
}

// checkFixable reports why prev cannot be resumed with the changed wf, or
// returns k: the number of leading steps that are kept. They are the steps
// before the first unfinished one, and they must be unchanged. The params,
// vars, run name and agent must be unchanged too: a resume keeps the stored
// params and vars, so an edit to them would not take effect.
func checkFixable(wf workflow.Workflow, prev store.Run) (int, error) {
	if err := checkStatus(prev); err != nil {
		return 0, err
	}
	// a defer that was registered holds the results of its body
	if err := checkDefers(prev, func(i int) bool { return len(prev.Steps[i].Deferred) > 0 }); err != nil {
		return 0, err
	}
	if len(prev.StepDefs) != len(prev.Steps) || prev.Setup == "" {
		return 0, fmt.Errorf("run %s has no step fingerprints and cannot be resumed with --fix", prev.ID)
	}
	cur, err := setup(wf)
	if err != nil {
		return 0, fmt.Errorf("resume run %s: %w", prev.ID, err)
	}
	if cur != prev.Setup {
		return 0, fmt.Errorf("workflow %q changed since run %s: its params, vars, run_name or agent changed, which --fix does not apply", wf.Name, prev.ID)
	}
	defs, err := stepDefs(wf.Steps)
	if err != nil {
		return 0, fmt.Errorf("resume run %s: %w", prev.ID, err)
	}
	// k is the first unfinished step of the stored run. A step is finished only
	// when it is unchanged (so its kind is the stored one, and an edit that adds
	// allow_failure to the failed step does not keep the failure); a defer step
	// never ends the prefix. A changed step that succeeded or was skipped also
	// counts, and the check below then refuses the change.
	k := 0
	for ; k < len(prev.Steps); k++ {
		res := prev.Steps[k]
		same := k < len(wf.Steps) && defs[k] == prev.StepDefs[k]
		if same && (wf.Steps[k].Defer != nil || finished(res, wf.Steps[k])) {
			continue
		}
		if res.Status != store.Success && res.Status != store.Skipped {
			break
		}
	}
	if k > len(wf.Steps) {
		return 0, fmt.Errorf("workflow %q changed since run %s: step %d (%q) already ran and was removed", wf.Name, prev.ID, len(wf.Steps)+1, prev.Steps[len(wf.Steps)].ID)
	}
	for i := range k {
		if prev.Steps[i].ID != wf.Steps[i].ID || prev.StepDefs[i] != defs[i] {
			return 0, fmt.Errorf("workflow %q changed since run %s: step %d (%q) already ran and must stay as it was", wf.Name, prev.ID, i+1, prev.Steps[i].ID)
		}
	}
	return k, nil
}

// stepDefs fingerprints every step on its own (nested steps included).
func stepDefs(steps []workflow.Step) ([]string, error) {
	out := make([]string, len(steps))
	for i, s := range steps {
		var err error
		if out[i], err = fingerprint(s); err != nil {
			return nil, fmt.Errorf("fingerprint step %q: %w", s.ID, err)
		}
	}
	return out, nil
}

// fingerprint hashes the JSON form of v.
func fingerprint(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

// setup fingerprints what a resume takes from the stored run instead of the
// workflow: the params and their defaults, the vars, the run name template and
// the agent.
func setup(wf workflow.Workflow) (string, error) {
	d, err := fingerprint(struct {
		Params  map[string]workflow.Param
		Agent   string
		RunName string
		Vars    map[string]string
	}{wf.Params, wf.Agent, wf.RunName, wf.Vars})
	if err != nil {
		return "", fmt.Errorf("fingerprint workflow %q: %w", wf.Name, err)
	}
	return d, nil
}

// deferRan reports whether a defer step has started its body, which only
// happens when the run unwound. A defer that was never registered or never got
// to run ends pending or skipped and did nothing.
func deferRan(res store.StepResult) bool {
	return res.Status == store.Running || res.Status == store.Success || res.Status == store.Failed
}

// definition fingerprints what a run's steps depend on: the steps (nested ones
// included), the params and their defaults, the vars, the run name template and
// the agent. A resume uses the stored params and vars, so it must notice an edit
// to any of them. The description is left out: it does not change what runs.
func definition(wf workflow.Workflow) (string, error) {
	d, err := fingerprint(struct {
		Params  map[string]workflow.Param
		Agent   string
		RunName string
		Vars    map[string]string
		Steps   []workflow.Step
	}{wf.Params, wf.Agent, wf.RunName, wf.Vars, wf.Steps})
	if err != nil {
		return "", fmt.Errorf("fingerprint workflow %q: %w", wf.Name, err)
	}
	return d, nil
}

// finished reports whether a resumed run keeps the result of step s: it
// succeeded, was skipped by `when`, or failed but was allowed to.
func finished(res store.StepResult, s workflow.Step) bool {
	return res.Status == store.Success || res.Status == store.Skipped || (res.Status == store.Failed && s.AllowFailure)
}

// restart resets the results a resumed run runs again: the first unfinished
// step and everything after it, and every defer step (it is registered again
// when reached, so cleanup still runs at the end).
func restart(steps []workflow.Step, results []store.StepResult) {
	again := false
	for i, s := range steps {
		if s.Defer == nil && !finished(results[i], s) {
			again = true
		}
		if again || s.Defer != nil {
			results[i] = pending([]workflow.Step{s})[0]
		}
	}
}

// start runs the steps of run (new or resumed) and stores the outcome.
func (e Engine) start(ctx context.Context, wf workflow.Workflow, run store.Run, resumed bool) (store.Run, error) {
	if resumed {
		e.RunName = ""
	}
	if e.budget == nil {
		e.budget = &callBudget{limit: cmp.Or(e.CallLimit, MaxCallsPerTree)}
	}
	r := &runner{Engine: e, run: &run, env: []string{
		"BLUEPRINT_RUN_ID=" + run.ID, "BLUEPRINT_RUN_DIR=" + e.Store.Dir(run.ID),
	}}
	if e.parent != "" {
		r.env = append(r.env, "BLUEPRINT_PARENT_RUN_ID="+e.parent)
	}
	// The name is rendered after run.ID is set (`.run.id` is available in run_name)
	// and before the first r.save(), so the stored run carries it from the start.
	// Keep it before r.save().
	// A resumed run keeps its saved name and ignores RunName, also for set_name.
	// A set_name step that finished is not run again; one that is run again
	// renames the run as usual.
	if e.RunName != "" {
		if run.Name = store.OneLine(e.RunName, store.MaxNameLen); run.Name == "" {
			// only whitespace or control characters: say so instead of silently
			// falling back to the workflow's run_name
			r.warn("name override is empty after removing whitespace and control characters; using run_name")
		}
	}
	if run.Name == "" && wf.RunName != "" {
		// a name that fails to render must not block the run, but is reported
		if n, err := r.render(wf.RunName, &scope{}); err == nil {
			run.Name = store.OneLine(n, store.MaxNameLen)
		} else {
			r.warn(fmt.Sprintf("run_name: %v", err))
		}
	}
	if err := r.save(); err != nil {
		return run, err
	}
	// The heartbeat is stopped before the terminal save: Save removes the alive
	// file of a finished run, and a later beat would bring it back.
	var stopOnce sync.Once
	stopBeat := heartbeat(e.Store, run.ID, func(err error) { r.warn(fmt.Sprintf("heartbeat: %v", err)) })
	stop := func() { stopOnce.Do(stopBeat) }
	defer stop()
	sc := &scope{}
	err := r.steps(ctx, wf, wf.Steps, run.Steps, sc, resumed)
	// A stopped run keeps its defers pending: they would remove what a resume needs.
	stopped := err != nil && ctx.Err() != nil && isKill(err)
	if stopped {
		var cut *stepError
		if errors.As(err, &cut) {
			r.mutate(func() { reopenCut(wf.Steps, run.Steps, cut.ID) })
		}
	} else {
		err = r.unwind(ctx, wf, sc, wf.Steps, run.Steps, err)
	}
	stop()
	if err != nil {
		var fatal fatalError
		if errors.As(err, &fatal) {
			// The run state cannot be saved. Return everything that went wrong,
			// including a step failure that preceded the store error.
			return run, err
		}
		status := store.Failed
		if stopped {
			status = store.Stopped
		}
		r.mutate(func() { run.Status, run.Error = status, err.Error() })
		if serr := r.save(); serr != nil {
			return run, serr
		}
		return run, err
	}
	r.mutate(func() { run.Status = store.Success })
	return run, r.save()
}

// reopenCut makes the top-level step id, which the cancellation cut off,
// unfinished again. An allow_failure step is stored as failed, which a resume
// would keep as finished. A step that failed on its own and finished before the
// cancellation arrived between steps is not named by the run's error: it stays.
func reopenCut(steps []workflow.Step, results []store.StepResult, id string) {
	for i, s := range steps {
		if s.ID == id && s.AllowFailure && results[i].Status == store.Failed {
			results[i] = pending(steps[i : i+1])[0]
		}
	}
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
	r.notify.Lock()
	defer r.notify.Unlock()
	r.mu.Lock()
	snap := r.run.Clone()
	r.mu.Unlock()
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
//
// resumed is true only for the top level of a resumed run, whose finished
// results are kept. Every other scope starts from pending results.
func (r *runner) steps(ctx context.Context, wf workflow.Workflow, steps []workflow.Step, results []store.StepResult, sc *scope, resumed bool) error {
	for i, s := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if resumed && finished(results[i], s) {
			continue
		}
		if err := r.step(ctx, wf, s, &results[i], sc); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) step(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, sc *scope) error {
	// Rendered when the step is reached, so it can use earlier outputs and the loop
	// index; pending steps show no description until they start. A description that
	// fails to render stays empty, is reported in the run's Warnings and never fails
	// the step. It is rendered before `when`, so a skipped step still gets one.
	if s.Description != "" {
		if d, err := r.render(s.Description, sc); err != nil {
			r.warn(fmt.Sprintf("step %q description: %v", s.ID, err))
		} else {
			r.mutate(func() { res.Description = store.OneLine(d, store.MaxDescriptionLen) })
		}
	}
	if s.Defer != nil { // register; runs when the scope ends
		sc.defers = append(sc.defers, deferred{step: s, res: res})
		r.mutate(func() { res.Deferred = pending(s.Defer.Steps) })
		return r.update()
	}
	skipped, err := r.execute(ctx, wf, s, res, sc)
	var fatal fatalError
	if errors.As(err, &fatal) {
		return err
	}
	fail, err := r.settle(s, res, sc, skipped, err)
	if !fail && err != nil && ctx.Err() != nil && isKill(err) {
		// An allow_failure step cut off by the cancellation did not finish: the
		// cancellation must stop the run, not be swallowed as an allowed failure.
		fail = true
	}
	if uerr := r.update(); uerr != nil {
		return uerr
	}
	if fail {
		return wrapStep(s.ID, err)
	}
	return nil
}

// settle records the outcome of a finished step and applies its set. It
// returns whether the error fails the run, and the step's error. Nothing is
// persisted here: the caller saves once, so run.json never shows a successful
// step whose set failed.
func (r *runner) settle(s workflow.Step, res *store.StepResult, sc *scope, skipped bool, err error) (fail bool, out error) {
	// Record the outcome in memory first: set templates read this step's
	// output and status.
	r.mutate(func() { setResult(res, err, skipped) })
	var perr parseError
	if !skipped && (err == nil || s.AllowFailure) && !errors.As(err, &perr) {
		if serr := r.applySet(s, sc); serr != nil {
			// A failed set is always fatal, even with allow_failure, and keeps
			// the step's own error.
			err = errors.Join(err, serr)
			r.mutate(func() { res.Status, res.Error = store.Failed, err.Error() })
			return true, err
		}
	}
	return err != nil && !s.AllowFailure, err
}

// applySet renders every set and set_json value against the current vars,
// then assigns them all at once: the two kinds see the same snapshot, so a
// value never reads another assignment of the same step. A set_json var also
// keeps its JSON text in Vars, so readers of Vars alone (stored run,
// snapshots) never see a stale string; VarData shadows it in templates.
func (r *runner) applySet(s workflow.Step, sc *scope) error {
	r.setName(s, sc)
	if len(s.Set)+len(s.SetJSON) == 0 {
		return nil
	}
	vals := make(map[string]string, len(s.Set))
	for _, k := range s.SetKeys() {
		v, err := r.render(s.Set[k], sc)
		if err != nil {
			return fmt.Errorf("set %s: %w", k, err)
		}
		vals[k] = v
	}
	data := make(map[string]any, len(s.SetJSON))
	texts := make(map[string]string, len(s.SetJSON))
	for _, k := range s.SetJSONKeys() {
		text, err := r.render(s.SetJSON[k], sc)
		if err != nil {
			return fmt.Errorf("set_json %s: %w", k, err)
		}
		v, err := workflow.ParseStructured(text)
		if err != nil {
			return fmt.Errorf("set_json %s: %w", k, err)
		}
		// The text in Vars is JSON with object keys sorted and no HTML
		// escaping; templates see the structured value, not this text.
		var enc strings.Builder
		e := json.NewEncoder(&enc)
		e.SetEscapeHTML(false)
		if err := e.Encode(v); err != nil {
			return fmt.Errorf("set_json %s: %w", k, err)
		}
		data[k], texts[k] = v, strings.TrimSuffix(enc.String(), "\n")
	}
	r.mutate(func() {
		if r.run.Vars == nil {
			r.run.Vars = map[string]string{}
		}
		for k, v := range vals {
			r.run.Vars[k] = v
			delete(r.run.VarData, k)
		}
		if len(data) > 0 && r.run.VarData == nil {
			r.run.VarData = map[string]any{}
		}
		for k, v := range data {
			r.run.VarData[k] = v
			r.run.Vars[k] = texts[k]
		}
	})
	return nil
}

// setName renames the run from the step's set_name. A name override of the run
// wins; a name that fails to render or is empty keeps the old name and is
// reported as a warning, it never fails the step.
func (r *runner) setName(s workflow.Step, sc *scope) {
	if s.SetName == "" || r.RunName != "" {
		return
	}
	text, err := r.render(s.SetName, sc)
	if err != nil {
		r.warn(fmt.Sprintf("step %q set_name: %v", s.ID, err))
		return
	}
	name := store.OneLine(text, store.MaxNameLen)
	if name == "" {
		r.warn(fmt.Sprintf("step %q set_name is empty; the run keeps its name", s.ID))
		return
	}
	r.mutate(func() { r.run.Name = name })
}

// joinedError is the interface of errors.Join's result.
type joinedError interface{ Unwrap() []error }

// wrapStep attributes err to step id unless it already names a failing step.
// A joined error (a scope's failure plus failed defers) is wrapped per line, so
// the message stays a flat list in which every line names its step.
func wrapStep(id string, err error) error {
	if multi, ok := err.(joinedError); ok {
		errs := multi.Unwrap()
		wrapped := make([]error, len(errs))
		for i, e := range errs {
			wrapped[i] = wrapStep(id, e)
		}
		return errors.Join(wrapped...)
	}
	var se *stepError
	if errors.As(err, &se) { // keep the innermost failing step
		return err
	}
	return &stepError{ID: id, Err: err}
}

// setResult records the outcome of a step on its result. The caller holds r.mu.
func setResult(res *store.StepResult, err error, skipped bool) {
	if !res.Started.IsZero() && res.Ended.IsZero() {
		res.Ended = time.Now().UTC()
	}
	switch {
	case err != nil:
		res.Status, res.Error = store.Failed, err.Error()
	case skipped:
		res.Status = store.Skipped
	default:
		res.Status = store.Success
	}
}

// execute evaluates the condition, then runs the step body.
func (r *runner) execute(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, sc *scope) (skipped bool, err error) {
	if s.When != "" {
		ok, err := r.evalBool(s.When, sc)
		if err != nil {
			return false, fmt.Errorf("when: %w", err)
		}
		if !ok {
			return true, nil
		}
	}
	if s.Input != "" || s.Approve != "" {
		return false, r.gate(ctx, s, res, sc)
	}
	// a fresh start: a result that is run again must not keep the old Ended
	r.mutate(func() {
		res.Status, res.Started, res.Ended, res.Data, res.Attempt = store.Running, time.Now().UTC(), time.Time{}, nil, 0
	})
	if err := r.update(); err != nil {
		return false, err
	}
	return false, r.attempts(ctx, wf, s, res, sc)
}

// attempts runs the step body, again after a failure while the step's retry
// allows it, each attempt under the step's timeout. A cancelled ctx, a parse
// error and a store error are never retried. Between attempts it waits the
// retry delay (through Sleep, so tests need not wait).
func (r *runner) attempts(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, sc *scope) error {
	var timeout time.Duration
	if s.Timeout != "" {
		d, err := workflow.ParseTimeout(s.Timeout)
		if err != nil {
			return err
		}
		timeout = d
	}
	total := 1
	if s.Retry != nil {
		total += s.Retry.Max
	}
	var err error
	for n := 1; n <= total; n++ {
		if n > 1 {
			if err := r.sleeper()(ctx, s.Retry.DelayFor(n-1)); err != nil {
				return err
			}
		}
		if s.Retry != nil {
			r.mutate(func() { res.Attempt, res.Output = n, "" })
			if err := r.update(); err != nil {
				return err
			}
		}
		actx, cancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			actx, cancel = context.WithTimeout(ctx, timeout)
		}
		err = r.runBody(actx, wf, s, res, sc)
		expired := actx.Err() != nil && ctx.Err() == nil
		cancel()
		var fatal fatalError
		var perr parseError
		if err == nil || ctx.Err() != nil || errors.As(err, &fatal) || errors.As(err, &perr) {
			return err
		}
		if expired {
			err = fmt.Errorf("timeout after %s", timeout)
		}
	}
	return err
}

// runBody runs one attempt of the step.
func (r *runner) runBody(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, sc *scope) error {
	switch {
	case s.Loop != nil:
		return r.loop(ctx, wf, s, res, sc)
	case s.Parallel != nil:
		return r.parallel(ctx, wf, s, res, sc)
	case s.Wait != "":
		return r.wait(ctx, s, res, sc)
	case s.Call != "":
		if err := r.call(ctx, s, res, sc); err != nil {
			return err
		}
		return r.parseOutput(s, res)
	}
	out, err := r.exec(ctx, wf, s, sc, res)
	r.mutate(func() { res.Output = out })
	if err != nil {
		return err
	}
	return r.parseOutput(s, res)
}

// parseOutput stores the parsed output of a step with output_format as its
// data. Call it only for a step that succeeded: unparsable output fails the
// step (or, with allow_failure, is recorded and the run continues).
func (r *runner) parseOutput(s workflow.Step, res *store.StepResult) error {
	if s.OutputFormat != "json" {
		return nil
	}
	var out string
	r.mutate(func() { out = res.Output })
	v, perr := workflow.ParseStructured(out)
	if perr != nil {
		return parseError{err: perr}
	}
	if s.OutputSchema != nil {
		if verr := workflow.ValidateStructured(*s.OutputSchema, v); verr != nil {
			return parseError{label: "output_schema", err: verr}
		}
	}
	r.mutate(func() { res.Data = v })
	return nil
}

// parseError is the failure of a step's output_format parsing. A step that
// failed this way has no data, so its set and set_json are not applied (they
// would read data that does not exist), even with allow_failure.
type parseError struct {
	label string // "output_format" when empty
	err   error
}

func (e parseError) Error() string {
	if e.label == "" {
		return "output_format: " + e.err.Error()
	}
	return e.label + ": " + e.err.Error()
}
func (e parseError) Unwrap() error { return e.err }

// wait sleeps for the rendered duration of a wait step and records it as the
// step's output.
func (r *runner) wait(ctx context.Context, s workflow.Step, res *store.StepResult, sc *scope) error {
	text, err := r.render(s.Wait, sc)
	if err != nil {
		return fmt.Errorf("wait: %w", err)
	}
	d, err := workflow.ParseWait(text)
	if err != nil {
		return err
	}
	// While sleeping the output is a live status line for the front ends; it
	// becomes "waited <d>" only once the sleep completed.
	r.mutate(func() { res.Output = "waiting " + d.String() })
	if err := r.update(); err != nil {
		return err
	}
	if err := r.sleeper()(ctx, d); err != nil {
		r.mutate(func() { res.Output = "interrupted" })
		return err
	}
	r.mutate(func() { res.Output = "waited " + d.String() })
	return nil
}

// sleeper returns the configured Sleep, or defaultSleep.
func (r *runner) sleeper() func(context.Context, time.Duration) error {
	if r.Sleep == nil {
		return defaultSleep
	}
	return r.Sleep
}

// defaultSleep waits for d or until ctx is cancelled (then it returns ctx.Err()).
func defaultSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// call runs another workflow as a separate run. The child's run id is
// published on the step as soon as it exists; the step's output is the output
// of the child's last executed step. The child gets no OnUpdate of the
// caller: its snapshots belong to another run and would confuse a consumer
// watching this one.
func (r *runner) call(ctx context.Context, s workflow.Step, res *store.StepResult, sc *scope) error {
	if r.depth >= maxCallDepth {
		return fmt.Errorf("calls nested deeper than %d", maxCallDepth)
	}
	if r.Resolver == nil {
		return errors.New("no way to resolve called workflows")
	}
	target, ok := r.Resolver(s.Call)
	if !ok {
		return fmt.Errorf("unknown workflow %q", s.Call)
	}
	in := map[string]string{}
	for k, v := range s.With {
		out, err := r.render(v, sc)
		if err != nil {
			return fmt.Errorf("with %s: %w", k, err)
		}
		in[k] = out
	}
	params, err := target.ResolveParams(in)
	if err != nil {
		return fmt.Errorf("call %q: %w", s.Call, err)
	}
	if err := r.countCall(); err != nil {
		return err
	}
	// The child runs under a derived context so a store error while publishing
	// its state can stop it instead of leaving it at a gate nobody watches.
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pub := &publisher{r: r, res: res, workflow: target.Name, cancel: cancel}
	child := r.Engine
	child.depth, child.parent = r.depth+1, r.run.ID
	child.OnUpdate = pub.publish
	cr, err := child.Run(cctx, target, params)
	r.mutate(func() { res.CallWaiting, res.CallGate = "", nil; res.Output = lastOutput(cr) })
	return callError(s.ID, target.Name, cr.ID, err, pub.failure())
}

// MaxCallsPerTree is the default cap (see Engine.CallLimit) on the call steps
// executed by a run and everything it calls (loops included): every call
// writes a full run directory. One counter is shared by the whole call tree,
// so nesting cannot multiply the cap. It is sized for orchestrators that call
// a workflow per work item and still stops runaway recursion (the worked
// example is in docs/TEMPLATES.md).
const MaxCallsPerTree = 2500

// callBudget counts the calls of one call tree against a limit.
type callBudget struct {
	mu    sync.Mutex
	n     int
	limit int
}

// countCall counts a call against the limit of the call tree.
func (r *runner) countCall() error {
	b := r.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	if b.n > b.limit {
		return fmt.Errorf("more than %d calls in one call tree", b.limit)
	}
	return nil
}

// publisher shows the state of a called child run on the calling step. publish
// may be called from the goroutines that publish streamed command output, not
// only from the run goroutine, so err is guarded.
type publisher struct {
	r        *runner
	res      *store.StepResult
	workflow string
	cancel   context.CancelFunc // stops the child after a store error

	mu  sync.Mutex
	err error // first store error while publishing
}

func (p *publisher) publish(snap store.Run) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return
	}
	// A gate in the child, or in a run the child calls, is shown on this step
	// too; the step stays running because the answer goes to that run, not to
	// this one.
	var gate *store.Gate
	waiting := ""
	if g, ok := snap.Gate(); ok {
		gate = &g
		waiting = g.Step + ": " + g.Question
	}
	changed := false
	p.r.mutate(func() {
		// The first snapshot carries the child's id.
		if p.res.Call != snap.ID || !sameGate(p.res.CallGate, gate) {
			p.res.Call, p.res.CallWorkflow, p.res.CallWaiting, p.res.CallGate = snap.ID, p.workflow, waiting, gate
			changed = true
		}
	})
	if changed {
		if p.err = p.r.update(); p.err != nil {
			p.cancel()
		}
	}
}

func sameGate(a, b *store.Gate) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// failure is the store error that stopped publishing, if any.
func (p *publisher) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// callError maps the outcome of a child run to the error of the calling step.
// childErr is the child's own failure, storeErr a store error while publishing
// it; both are kept when both occurred.
func callError(stepID, name, runID string, childErr, storeErr error) error {
	if childErr != nil {
		childErr = fmt.Errorf("called workflow %q (run %s) failed: %w", name, runID, childErr)
	}
	if storeErr != nil {
		// storeErr is a fatalError, so the run aborts without touching step state.
		return errors.Join(childErr, storeErr)
	}
	if childErr == nil {
		return nil
	}
	var fatal fatalError
	if errors.As(childErr, &fatal) {
		return fatalError{childErr}
	}
	// %w keeps the chain (errors.Is on context errors); the outer stepError
	// keeps wrapStep from reporting only the child's innermost step.
	return &stepError{ID: stepID, Err: childErr}
}

// lastOutput is the output of the last step of run that was executed. A step
// that failed under allow_failure counts: its (partial) output is returned.
func lastOutput(run store.Run) string {
	for i := len(run.Steps) - 1; i >= 0; i-- {
		if st := run.Steps[i].Status; st != store.Pending && st != store.Skipped {
			return run.Steps[i].Output
		}
	}
	return ""
}

// gate asks a human (input or approve) and waits for the answer. A rejected
// approve step fails with the comment as its output.
func (r *runner) gate(ctx context.Context, s workflow.Step, res *store.StepResult, sc *scope) error {
	kind, text := "input", s.Input
	if s.Approve != "" {
		kind, text = "approve", s.Approve
	}
	question, err := r.render(text, sc)
	if err != nil {
		return err
	}
	if r.Answers == nil {
		return errors.New("no way to receive answers")
	}
	if err := r.Answers.ClearAnswer(r.run.ID, s.ID); err != nil { // an answer from before the question is stale
		return err
	}
	// Started is when the question is asked, so the duration is the wait.
	r.mutate(func() {
		res.Kind, res.Question, res.Default, res.Status = kind, question, s.Default, store.Waiting
		res.Started, res.Ended = time.Now().UTC(), time.Time{}
	})
	if err := r.update(); err != nil {
		return err
	}
	ans, err := r.await(ctx, s.ID)
	if err != nil {
		return err
	}
	out := ans.Text
	if kind == "input" && out == "" {
		out = s.Default
	}
	r.mutate(func() { res.Output = out })
	if kind == "input" {
		return nil
	}
	if !ans.Approved {
		return errRejected
	}
	return nil
}

// heartbeat marks the run alive until the returned stop is called, so other
// processes can tell a running run from one whose process died. A failing
// Touch is reported through onErr: the run would otherwise silently turn stale
// for everyone else.
func heartbeat(t interface{ Touch(id string) error }, id string, onErr func(error)) (stop func()) {
	// Only the first failure of a streak is reported; a success re-arms it.
	// touch runs first on the caller's goroutine, then only on the ticker's.
	failing := false
	touch := func() {
		err := t.Touch(id)
		if err == nil {
			failing = false
			return
		}
		if !failing {
			failing = true
			onErr(err)
		}
	}
	touch()
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		tick := time.NewTicker(HeartbeatEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				touch()
			}
		}
	}()
	return func() { close(done); <-finished }
}

// await polls for the answer until it arrives or ctx is cancelled.
func (r *runner) await(ctx context.Context, stepID string) (store.Answer, error) {
	poll := r.Poll
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		a, ok, err := r.Answers.TakeAnswer(r.run.ID, stepID)
		if err != nil || ok {
			return a, err
		}
		select {
		case <-ctx.Done():
			return store.Answer{}, ctx.Err()
		case <-tick.C:
		}
	}
}

// loop is do-while: run the block, then stop when until is true or max is reached.
// parent is the scope the loop step runs in; it only matters inside a defer body,
// where iterations keep seeing the outcome of the scope that ended.
func (r *runner) loop(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, parent *scope) error {
	l := s.Loop
	for n := 1; n <= l.Max; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var inner []store.StepResult
		r.mutate(func() {
			inner = pending(l.Steps)
			res.Iterations = append(res.Iterations, store.Iteration{Index: n, Steps: inner})
		})
		if err := r.update(); err != nil {
			return err
		}
		sc := &scope{loop: &loopInfo{Index: n, Max: l.Max}, outcome: parent.outcome}
		err := r.steps(ctx, wf, l.Steps, inner, sc, false)
		err = r.unwind(ctx, wf, sc, l.Steps, inner, err)
		if err != nil {
			return err
		}
		if l.Until == "" {
			continue
		}
		done, err := r.evalBool(l.Until, sc)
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

// parallel runs the branches of a parallel step concurrently, at most Max at a
// time (0 = all). The first failing branch cancels the others (fail-fast); a
// branch with allow_failure does not count as failing. All goroutines are
// joined before it returns. Branches that never started end up skipped.
func (r *runner) parallel(ctx context.Context, wf workflow.Workflow, s workflow.Step, res *store.StepResult, sc *scope) error {
	p := s.Parallel
	var branches []store.StepResult
	r.mutate(func() {
		branches = pending(p.Steps)
		res.Branches = branches
	})
	if err := r.update(); err != nil {
		return err
	}
	// The limit is per block: nested blocks multiply it (max 3 around max 3 can
	// run 9 steps), and 0 means unlimited. Deliberately not capped globally; the
	// docs tell authors to set max on blocks with many prompt steps.
	// A limit above the number of branches changes nothing; clamping makes
	// "0 = all" and "too large" the same case and keeps the semaphore small.
	limit := p.Max
	if limit <= 0 || limit > len(p.Steps) {
		limit = len(p.Steps)
	}
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, limit)
	errs := make([]error, len(p.Steps))
	// cascade[i] is set when branch i stopped because the block was cancelled
	// (see isKill): its error is fallout, not a cause. A branch that fails for
	// its own reason is always a cause, even right after a sibling failed.
	cascade := make([]bool, len(p.Steps))
	var failMu sync.Mutex // guards errs and cascade
	var wg sync.WaitGroup
	aborted := false // the launch loop stopped early: some branches never started
launch:
	for i, bs := range p.Steps {
		// Acquire in declaration order, so max: 1 runs the branches in order.
		select {
		case sem <- struct{}{}:
		case <-gctx.Done():
			aborted = true
			break launch
		}
		// With both cases ready select picks at random, so check again.
		if gctx.Err() != nil {
			<-sem
			aborted = true
			break launch
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			// Each branch has its own scope: loops and defers inside it unwind per
			// branch. The outcome pointer is shared, which is safe: an outcome is
			// built once in runDefers before any defer body runs and is only read
			// afterwards (render, env), never written. The output writer of a step
			// (liveOutput) is per step and locks r.mu, so branches never share one.
			bsc := &scope{loop: sc.loop, outcome: sc.outcome}
			// A panic in a branch (executor or template bug) would kill the process
			// from this goroutine and leave the run stuck as running; make it a
			// one-line branch error instead. The stack goes to the warnings. The
			// step was abandoned before settle, so the branch is marked failed here
			// and its defers are unwound.
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				r.warn(fmt.Sprintf("panic in step %q: %v\n%s", bs.ID, v, debug.Stack()))
				err := fmt.Errorf("step %q: panic: %v", bs.ID, v)
				r.mutate(func() { branches[i].Status = store.Failed })
				if uerr := r.unwind(ctx, wf, bsc, nil, nil, err); uerr != nil {
					err = uerr
				}
				failMu.Lock()
				errs[i] = err
				failMu.Unlock()
				cancel()
			}()
			if err := r.step(gctx, wf, bs, &branches[i], bsc); err != nil {
				failMu.Lock()
				errs[i] = err
				cascade[i] = gctx.Err() != nil && isKill(err)
				failMu.Unlock()
				cancel()
			}
		}()
	}
	wg.Wait()
	r.mutate(func() { skipPending(p.Steps, branches, false) })
	err := joinBranchErrors(errs, cascade)
	if err != nil && ctx.Err() != nil && !hasCause(errs, cascade) {
		// Cancelled from outside: every branch reports the same cancellation, so
		// report it once.
		return ctx.Err()
	}
	if err == nil && aborted {
		// gctx is cancelled either by a failing branch (then errs is not empty) or
		// from outside. With errs all nil it can only be the latter: branches were
		// left unstarted, so the block did not run to completion and must not
		// report success.
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return gctx.Err()
	}
	return err
}

// isKill reports whether err is what a step reports when cancellation stops
// it: a context error, or a process killed by a signal. For a joined error
// every member must be a kill, so a real failure next to a cancelled sibling
// is not taken for a stop.
func isKill(err error) bool {
	if err == nil {
		return false
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs := j.Unwrap()
		for _, e := range errs {
			if !isKill(e) {
				return false
			}
		}
		return len(errs) > 0
	}
	// The error itself first, without looking into what it wraps (a wrapped
	// join must still be judged member by member): a wrapper may match through
	// its own Is method. Then whatever it wraps.
	if err == context.Canceled {
		return true
	}
	if is, ok := err.(interface{ Is(error) bool }); ok && is.Is(context.Canceled) {
		return true
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return true
		}
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return isKill(u.Unwrap())
	}
	return false
}

// hasCause reports whether some error is not cascade fallout.
func hasCause(errs []error, cascade []bool) bool {
	for i, err := range errs {
		if err != nil && !cascade[i] {
			return true
		}
	}
	return false
}

// joinBranchErrors aggregates the errors of the branches of a parallel block
// (nil entries are branches that succeeded). A store failure outranks every
// step error. Otherwise the errors are joined, but those flagged in cascade
// (branches that stopped because a sibling had failed, whatever error their
// executor reported for the kill) are dropped as noise, unless only cascade
// errors remain.
func joinBranchErrors(errs []error, cascade []bool) error {
	var fatal fatalError
	var causes, fallout []error
	for i, err := range errs {
		switch {
		case err == nil:
		case errors.As(err, &fatal):
			return err
		case cascade[i]:
			fallout = append(fallout, err)
		default:
			causes = append(causes, err)
		}
	}
	if len(causes) > 0 {
		return errors.Join(causes...)
	}
	return errors.Join(fallout...)
}

// skipPending marks steps that never ran (never reached, or abandoned after a
// failure or store error) as skipped. With onlyDefers, other steps are left alone.
func skipPending(steps []workflow.Step, results []store.StepResult, onlyDefers bool) {
	for i := range results {
		if results[i].Status != store.Pending || (onlyDefers && steps[i].Defer == nil) {
			continue
		}
		results[i].Status = store.Skipped
	}
}

// unwind runs the defers registered in sc in reverse order, detached from
// ctx's cancellation, each with its own timeout. A failing defer does not stop
// the others; its error is joined with runErr unless the defer allows failure.
// After a store failure (in runErr or while unwinding) no further defers run.
// Defers that never ran end up skipped.
func (r *runner) unwind(ctx context.Context, wf workflow.Workflow, sc *scope, steps []workflow.Step, results []store.StepResult, runErr error) error {
	err := r.runDefers(ctx, wf, sc, runErr)
	r.mutate(func() { skipPending(steps, results, true) })
	return err
}

func (r *runner) runDefers(ctx context.Context, wf workflow.Workflow, sc *scope, runErr error) error {
	var fatal fatalError
	if errors.As(runErr, &fatal) {
		// Store failure: nothing can be saved, so no defer runs. They stay pending
		// here and unwind marks them skipped; that is intended, not a lost defer.
		return runErr
	}
	if len(sc.defers) == 0 {
		return runErr
	}
	// the defer bodies run in their own scope, which carries the outcome
	body := &scope{loop: sc.loop, outcome: &outcome{status: store.Success}}
	if runErr != nil {
		body.outcome.status, body.outcome.err = store.Failed, truncate(runErr.Error(), maxRunErrorLen)
	}
	err := runErr
	for i := len(sc.defers) - 1; i >= 0; i-- {
		d := sc.defers[i]
		r.mutate(func() { d.res.Status, d.res.Started, d.res.Ended = store.Running, time.Now().UTC(), time.Time{} })
		if uerr := r.update(); uerr != nil {
			r.mutate(func() { abandon(d, uerr) })
			return errors.Join(err, uerr)
		}
		derr := r.deferBody(ctx, wf, d, body)
		if errors.As(derr, &fatal) {
			r.mutate(func() { abandon(d, derr) })
			return errors.Join(err, derr)
		}
		r.mutate(func() { setResult(d.res, derr, false) })
		if derr != nil && !d.step.AllowFailure {
			err = errors.Join(err, &stepError{ID: d.step.ID, Err: derr})
		}
		if uerr := r.update(); uerr != nil {
			return errors.Join(err, uerr)
		}
	}
	return err
}

// truncate cuts s to at most max bytes (on a rune boundary), marking the cut.
func truncate(s string, max int) string {
	const mark = "... [truncated]"
	if len(s) <= max {
		return s
	}
	s = s[:max-len(mark)]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + mark
}

// abandon marks a defer whose body was cut short by a store error as failed,
// so it does not stay "running" in the run state. The caller holds r.mu.
func abandon(d deferred, err error) {
	d.res.Status, d.res.Error = store.Failed, err.Error()
	skipPending(d.step.Defer.Steps, d.res.Deferred, false)
}

// deferBody runs one defer's steps with its own timeout, detached from ctx's
// cancellation (but not from an abort set with WithAbort; once aborted, this
// and every later defer is cut short at once). Inner steps after a failed one
// do not run and are marked skipped.
func (r *runner) deferBody(ctx context.Context, wf workflow.Workflow, d deferred, body *scope) error {
	timeout := r.DeferTimeout
	if timeout <= 0 {
		timeout = defaultDeferTimeout
	}
	if d.step.Defer.Timeout != "" {
		t, err := time.ParseDuration(d.step.Defer.Timeout)
		if err != nil || t <= 0 { // Parse rejects these; this guards hand-built workflows
			return fmt.Errorf("defer timeout %q must be a positive duration", d.step.Defer.Timeout)
		}
		timeout = t
	}
	base, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	if abort, ok := ctx.Value(abortKey{}).(context.Context); ok {
		if abort.Err() != nil { // already aborted: do not race the goroutine below
			stop()
		} else {
			go func() {
				select {
				case <-abort.Done():
					stop()
				case <-base.Done():
				}
			}()
		}
	}
	dctx, cancel := context.WithTimeout(base, timeout)
	defer cancel()
	err := r.steps(dctx, wf, d.step.Defer.Steps, d.res.Deferred, body, false)
	r.mutate(func() { skipPending(d.step.Defer.Steps, d.res.Deferred, false) })
	return err
}

func (r *runner) exec(ctx context.Context, wf workflow.Workflow, s workflow.Step, sc *scope, res *store.StepResult) (string, error) {
	command, stdin := s.Run, ""
	if s.Prompt != "" {
		command, stdin = wf.Agent, s.Prompt
		if s.Agent != "" {
			command = s.Agent
		}
		prompt, err := r.render(stdin, sc)
		if err != nil {
			return "", err
		}
		stdin = prompt
	} else {
		cmd, err := r.render(command, sc)
		if err != nil {
			return "", err
		}
		command = cmd
	}
	if s.Dir != "" {
		dir, err := r.render(s.Dir, sc)
		if err != nil {
			return "", fmt.Errorf("dir: %w", err)
		}
		command = "cd " + shellQuote(dir) + " && " + command
	}
	env := r.env
	if o := sc.outcome; o != nil { // the outcome as env vars, which are safe to use in a shell
		env = append(env[:len(env):len(env)], "BLUEPRINT_RUN_STATUS="+o.status, "BLUEPRINT_RUN_ERROR="+o.err)
	}
	if se, ok := r.Exec.(StreamExecutor); ok {
		lo := &liveOutput{r: r, res: res}
		defer lo.close() // before the caller sets the final output
		return se.ExecStream(ctx, command, stdin, env, lo)
	}
	return r.Exec.Exec(ctx, command, stdin, env)
}

// liveOutput publishes the output of a running step as it arrives. Output is
// collected in buf (at most maxLiveOutput bytes, the head) and copied into the
// step's result only when a snapshot is sent, at most once per streamInterval;
// a write that falls inside the interval schedules a trailing flush, so the
// last chunk is not held back until the step ends. Nothing is stored; the final
// output is set by the engine when the step ends, after close.
type liveOutput struct {
	r   *runner
	res *store.StepResult

	// guarded by r.mu
	buf    []byte
	last   time.Time
	dirty  bool // buf has bytes that are not in res.Output yet
	timer  *time.Timer
	closed bool
}

func (l *liveOutput) Write(p []byte) (int, error) {
	if l.r.OnUpdate == nil {
		return len(p), nil
	}
	l.r.mu.Lock()
	if l.closed { // a late write from an orphaned process
		l.r.mu.Unlock()
		return len(p), nil
	}
	if room := maxLiveOutput - len(l.buf); room > 0 {
		l.buf = append(l.buf, p[:min(len(p), room)]...)
		l.dirty = true
	}
	wait := streamInterval - time.Since(l.last)
	if wait > 0 && l.dirty && l.timer == nil {
		l.timer = time.AfterFunc(wait, l.flush)
	}
	l.r.mu.Unlock()
	if wait <= 0 {
		l.flush()
	}
	return len(p), nil
}

// flush publishes the output collected so far as one snapshot.
func (l *liveOutput) flush() {
	r := l.r
	r.notify.Lock() // before mu, see runner.notify
	defer r.notify.Unlock()
	r.mu.Lock()
	// Whatever the reason for this flush (the timer, or a write that is past
	// the interval), a pending timer is obsolete: stop it and forget it, also
	// on the early return, so a later write can schedule a new one.
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.closed || !l.dirty {
		r.mu.Unlock()
		return
	}
	l.res.Output = string(validUTF8Prefix(l.buf))
	l.dirty, l.last = false, time.Now()
	snap := r.run.Clone()
	r.mu.Unlock()
	r.OnUpdate(snap)
}

// validUTF8Prefix drops an incomplete rune at the end of b (the cap or a chunk
// boundary may have cut one), so the live output never ends in a broken
// character. The result is still a prefix of the final output. Once the cap is
// hit the live output stops growing; the final output replaces it at step end.
func validUTF8Prefix(b []byte) []byte {
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if c := b[len(b)-i]; utf8.RuneStart(c) {
			if c >= utf8.RuneSelf && !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			break
		}
	}
	return b
}

// close ends publishing: later writes and pending flushes do nothing.
func (l *liveOutput) close() {
	l.r.mu.Lock()
	defer l.r.mu.Unlock()
	l.closed = true
	if l.timer != nil {
		l.timer.Stop()
	}
}

// shellQuote quotes s as one word for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// evalBool renders a condition that must produce "true" or "false".
func (r *runner) evalBool(text string, sc *scope) (bool, error) {
	out, err := r.render(text, sc)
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
func (r *runner) render(text string, sc *scope) (string, error) {
	t, err := template.New("step").Funcs(workflow.Funcs()).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	refs := templateRefs(t)
	steps := map[string]map[string]any{}
	r.mu.Lock()
	latest := r.run.Latest()
	// Cloned because the template runs after the unlock: a parallel step's set
	// may replace entries of r.run.Vars meanwhile, and a map read concurrent
	// with a write is a data race. Structured values are replaced, never
	// mutated, and are deep-copied below.
	var vars any
	if len(r.run.VarData) == 0 {
		// no set_json ran: plain strings, so a missing key renders as the
		// empty string, as it always did
		m := make(map[string]string, len(r.run.Vars))
		for k, v := range r.run.Vars {
			m[k] = v
		}
		vars = m
	} else {
		m := make(map[string]any, len(r.run.Vars)+len(r.run.VarData))
		for _, k := range r.run.VarNames() {
			m[k], _ = r.run.Var(k)
		}
		vars = m
	}
	r.mu.Unlock()
	// Sprig's set, unset, append and merge modify maps and slices in place, so
	// a template gets copies and can never change the stored values. Copying
	// is O(size of the data), so only what the template can reach is copied
	// (see templateRefs and BenchmarkRenderLargeData).
	if m, ok := vars.(map[string]any); ok {
		for k, v := range m {
			if refs.allVars || refs.vars[k] {
				m[k] = store.TemplateData(v)
			}
		}
	}
	for id, s := range latest {
		var j any
		if refs.allJSON || refs.jsonStep[id] {
			j = store.TemplateData(s.Data)
		}
		steps[id] = map[string]any{"output": s.Output, "status": s.Status, "iterations": len(s.Iterations), "json": j,
			// valid: the step succeeded and its output was checked, i.e. it
			// declares output_format (a parse or schema failure fails the step
			// and leaves no data). Always false without output_format.
			"valid": s.Status == store.Success && s.Data != nil}
	}
	runInfo := map[string]string{"id": r.run.ID, "dir": r.Store.Dir(r.run.ID), "status": store.Running, "error": ""}
	if o := sc.outcome; o != nil {
		runInfo["status"], runInfo["error"] = o.status, o.err
	}
	data := map[string]any{
		"params": r.run.Params,
		"vars":   vars,
		"steps":  steps,
		"run":    runInfo,
	}
	if sc.loop != nil {
		data["loop"] = map[string]int{"index": sc.loop.Index, "max": sc.loop.Max}
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	return buf.String(), nil
}
