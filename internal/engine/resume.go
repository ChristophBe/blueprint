package engine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

// fixRun replaces the steps of run (a copy of prev) from the first unfinished
// step on with those of wf, and refreshes the fingerprints. It is used instead
// of checkResumable when Engine.Fix is set; checkFixable does the checks.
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
// before the first unfinished one, and they must be unchanged.
func checkFixable(wf workflow.Workflow, prev store.Run) (int, error) {
	if err := checkStatus(prev); err != nil {
		return 0, err
	}
	// a defer that was registered holds the results of its body
	if err := checkDefers(prev, func(i int) bool { return len(prev.Steps[i].Deferred) > 0 }); err != nil {
		return 0, err
	}
	if err := checkSetup(wf, prev); err != nil {
		return 0, err
	}
	defs, err := stepDefs(wf.Steps)
	if err != nil {
		return 0, fmt.Errorf("resume run %s: %w", prev.ID, err)
	}
	k := keptPrefix(wf, prev, defs)
	if err := verifyPrefix(wf, prev, defs, k); err != nil {
		return 0, err
	}
	return k, nil
}

// checkSetup reports a missing fingerprint or an edit to what a resume takes
// from the stored run: the params, vars, run name and agent. A resume keeps the
// stored values, so such an edit would not take effect.
func checkSetup(wf workflow.Workflow, prev store.Run) error {
	if len(prev.StepDefs) != len(prev.Steps) || prev.Setup == "" {
		return fmt.Errorf("run %s has no step fingerprints and cannot be resumed with --fix", prev.ID)
	}
	cur, err := setup(wf)
	if err != nil {
		return fmt.Errorf("resume run %s: %w", prev.ID, err)
	}
	if cur != prev.Setup {
		return fmt.Errorf("workflow %q changed since run %s: its params, vars, run_name or agent changed, which --fix does not apply", wf.Name, prev.ID)
	}
	return nil
}

// keptPrefix returns the number of leading steps of prev that are done. A step
// is done when it is unchanged and finished (so an edit that adds allow_failure
// to the failed step does not keep the failure) or is an unchanged defer, which
// never ends the prefix. A changed step that succeeded or was skipped is done
// too; verifyPrefix then refuses the change.
func keptPrefix(wf workflow.Workflow, prev store.Run, defs []string) int {
	for k, res := range prev.Steps {
		same := k < len(wf.Steps) && defs[k] == prev.StepDefs[k]
		switch {
		case same && (wf.Steps[k].Defer != nil || finished(res, wf.Steps[k])):
		case res.Status == store.Success || res.Status == store.Skipped:
		default:
			return k
		}
	}
	return len(prev.Steps)
}

// verifyPrefix reports a kept step (one of the first k) that was removed or
// changed.
func verifyPrefix(wf workflow.Workflow, prev store.Run, defs []string, k int) error {
	if k > len(wf.Steps) {
		return fmt.Errorf("workflow %q changed since run %s: step %d (%q) already ran and was removed", wf.Name, prev.ID, len(wf.Steps)+1, prev.Steps[len(wf.Steps)].ID)
	}
	for i := range k {
		if prev.Steps[i].ID != wf.Steps[i].ID || prev.StepDefs[i] != defs[i] {
			return fmt.Errorf("workflow %q changed since run %s: step %d (%q) already ran and must stay as it was", wf.Name, prev.ID, i+1, prev.Steps[i].ID)
		}
	}
	return nil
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

// setupFields is what a resume takes from the stored run instead of the
// workflow: the params and their defaults, the vars, the run name template and
// the agent.
type setupFields struct {
	Params  map[string]workflow.Param
	Agent   string
	RunName string
	Vars    map[string]string
}

func setupOf(wf workflow.Workflow) setupFields {
	return setupFields{wf.Params, wf.Agent, wf.RunName, wf.Vars}
}

// setup fingerprints setupOf(wf).
func setup(wf workflow.Workflow) (string, error) {
	d, err := fingerprint(setupOf(wf))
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
// The embedded setupFields keep the JSON form (and so stored hashes) unchanged.
func definition(wf workflow.Workflow) (string, error) {
	d, err := fingerprint(struct {
		setupFields
		Steps []workflow.Step
	}{setupOf(wf), wf.Steps})
	if err != nil {
		return "", fmt.Errorf("fingerprint workflow %q: %w", wf.Name, err)
	}
	return d, nil
}
