// Package workflow defines workflow templates and loads them from YAML.
package workflow

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"
	"gopkg.in/yaml.v3"
)

// DefaultAgent is used for prompt steps when a workflow sets no agent.
const DefaultAgent = "claude -p"

// Param describes a run-time input of a workflow.
type Param struct {
	Required bool   `yaml:"required" json:"required"`
	Default  string `yaml:"default" json:"default"`
	// Multiline is a hint for the TUI: edit the value in a multi-line box.
	Multiline bool `yaml:"multiline" json:"multiline,omitempty"`
}

// ParamError is the error of ResolveParams; Param is the offending param.
type ParamError struct {
	Param   string
	Unknown bool // the param is not declared (otherwise: required but empty)
}

func (e *ParamError) Error() string {
	if e.Unknown {
		return fmt.Sprintf("unknown param %q", e.Param)
	}
	return fmt.Sprintf("missing required param %q", e.Param)
}

// Step is a shell command (Run), a prompt for the agent (Prompt), a Loop, or a
// question for a human: Input (free text, Default if left empty) or Approve
// (approve, or reject with a comment). When is an optional condition;
// AllowFailure lets the run continue after a failure.
// Wait sleeps for a duration such as "30s" (templated), to pace polling loops.
// Dir runs the step in another directory, Agent overrides the workflow's agent.
// Call runs another project workflow as a separate run, passing With as its
// params (templated); the step's output is the output of the child's last
// executed step.
type Step struct {
	ID           string `yaml:"id" json:"id"`
	Description  string `yaml:"description" json:"description,omitempty"` // templated summary shown next to the id and in the output pane title
	Run          string `yaml:"run" json:"run,omitempty"`
	Prompt       string `yaml:"prompt" json:"prompt,omitempty"`
	When         string `yaml:"when" json:"when,omitempty"`
	Dir          string `yaml:"dir" json:"dir,omitempty"`     // working directory (templated)
	Agent        string `yaml:"agent" json:"agent,omitempty"` // overrides the workflow agent (prompt steps)
	AllowFailure bool   `yaml:"allow_failure" json:"allow_failure,omitempty"`
	Loop         *Loop  `yaml:"loop" json:"loop,omitempty"`
	Input        string `yaml:"input" json:"input,omitempty"`     // question; the answer is the output
	Approve      string `yaml:"approve" json:"approve,omitempty"` // question; reject = failed step
	Default      string `yaml:"default" json:"default,omitempty"` // answer used when an input is left empty
	Defer        *Defer `yaml:"defer" json:"defer,omitempty"`
	Wait         string `yaml:"wait" json:"wait,omitempty"` // duration to sleep (templated)
	// Timeout (a Go duration) limits one attempt of a run, prompt, call or
	// parallel step; Retry runs a failed run, prompt or call step again.
	Timeout string `yaml:"timeout" json:"timeout,omitempty"`
	Retry   *Retry `yaml:"retry" json:"retry,omitempty"`
	// Parallel runs its steps concurrently; see Parallel.
	Parallel *Parallel `yaml:"parallel" json:"parallel,omitempty"`

	Call string            `yaml:"call" json:"call,omitempty"` // name of the workflow to run
	With map[string]string `yaml:"with" json:"with,omitempty"` // params of the called workflow (templated)

	// Set assigns workflow vars from templates once the step has finished.
	Set map[string]string `yaml:"set" json:"set,omitempty"`
	// SetJSON is like Set, but the rendered value is parsed as JSON and the var
	// holds the structured value (object, list, number, ...) instead of a string.
	SetJSON map[string]string `yaml:"set_json" json:"set_json,omitempty"`
	// SetName renames the run from a template once the step has finished (a
	// --name override of the run wins). The name is stored and shown unmasked.
	SetName string `yaml:"set_name" json:"set_name,omitempty"`

	// OutputFormat "json" parses the step's output; the result is stored as
	// the step's data and readable as .steps.<id>.json.
	OutputFormat string `yaml:"output_format" json:"output_format,omitempty"`
	// OutputSchema validates the parsed output (requires output_format: json).
	OutputSchema *Schema `yaml:"output_schema" json:"output_schema,omitempty"`
}

// SetKeys returns the names in Set in sorted order.
func (s Step) SetKeys() []string { return slices.Sorted(maps.Keys(s.Set)) }

// SetJSONKeys returns the names in SetJSON in sorted order.
func (s Step) SetJSONKeys() []string { return slices.Sorted(maps.Keys(s.SetJSON)) }

// Retry runs a failed step again, up to Max extra attempts. Delay (default 1s)
// is the base wait between attempts, Backoff (fixed, linear or exponential;
// default fixed) how it grows and MaxDelay an optional cap.
type Retry struct {
	Max      int    `yaml:"max" json:"max"`
	Delay    string `yaml:"delay" json:"delay,omitempty"`
	Backoff  string `yaml:"backoff" json:"backoff,omitempty"`
	MaxDelay string `yaml:"max_delay" json:"max_delay,omitempty"`
}

// Retry limits and defaults.
const (
	MaxRetries        = 20
	DefaultRetryDelay = time.Second
)

// DelayFor returns the wait before retry number attempt (1 is the first retry).
// Durations are checked at load time, so a bad value falls back to the default
// here. The result never exceeds MaxDelay (or MaxWait).
func (r Retry) DelayFor(attempt int) time.Duration {
	base := DefaultRetryDelay
	if d, err := parseDuration("retry delay", r.Delay); err == nil {
		base = d
	}
	limit := MaxWait
	if d, err := parseDuration("retry max_delay", r.MaxDelay); err == nil {
		limit = d
	}
	d := base
	switch r.Backoff {
	case "linear":
		for i := 1; i < attempt && d < limit; i++ {
			d += base
		}
	case "exponential":
		for i := 1; i < attempt && d < limit; i++ {
			d *= 2
		}
	}
	return min(d, limit)
}

// Defer holds steps that run when the enclosing scope (the workflow or one loop
// iteration) ends, in reverse order, whether or not the scope succeeded. A defer
// only registers once execution reaches it.
// Timeout (a Go duration such as "30m") overrides the default of 10 minutes.
type Defer struct {
	Steps   []Step `yaml:"steps" json:"steps"`
	Timeout string `yaml:"timeout" json:"timeout,omitempty"`
}

// Loop repeats Steps up to Max times, stopping early when Until renders "true".
type Loop struct {
	Max   int    `yaml:"max" json:"max"`
	Until string `yaml:"until" json:"until,omitempty"`
	Steps []Step `yaml:"steps" json:"steps"`
}

// Parallel runs Steps concurrently, each step as one branch (use a loop with
// max 1 for a sequence per branch). Max caps the branches running at once
// (0 = all). The block succeeds when every branch succeeds; the first failing
// branch cancels the others. Branches cannot read each other's outputs and
// cannot use set (it would race); the parallel step itself may use set, which
// is applied after all branches have finished.
type Parallel struct {
	Max   int    `yaml:"max" json:"max,omitempty"`
	Steps []Step `yaml:"steps" json:"steps"`
}

// Workflow is a project-defined template.
type Workflow struct {
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description" json:"description"`
	Params      map[string]Param  `yaml:"params" json:"params,omitempty"`
	Agent       string            `yaml:"agent" json:"agent,omitempty"`
	RunName     string            `yaml:"run_name" json:"run_name,omitempty"` // templated name of each run (.params.*, .run.id)
	Vars        map[string]string `yaml:"vars" json:"vars,omitempty"`         // run-scoped variables with literal defaults
	Steps       []Step            `yaml:"steps" json:"steps"`
}

var (
	idRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	stepRef  = regexp.MustCompile(`\.steps\.([A-Za-z0-9_]+)`)
	jsonRef  = regexp.MustCompile(`\.steps\.([A-Za-z0-9_]+)\.json\b`)
	paramRef = regexp.MustCompile(`\.params\.([A-Za-z0-9_]+)`)
	// any use of .run; group 1 is set for the shell-safe .run.id/.dir/.status.
	// This also catches {{.run | toJson}}, {{index .run "error"}} and {{with .run}}.
	// The leading class skips .steps.run.x and .params.run.
	runRef = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])\.run\b(\.(?:id|dir|status)\b)?`)
	// The leading class skips .steps.vars.x and .params.vars. Dynamic access
	// ({{index .vars "x"}}, {{.vars | toJson}}) is not checked. The match also
	// fires inside string literals ({{ "a.vars.b" }}); that false positive is
	// accepted and documented.
	varRef = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])\.vars\.([A-Za-z0-9_]+)`)
	// actionRe matches template actions. varRef and runRef are applied only to
	// their bodies, so literal shell text such as "cat ./.vars.yaml" is not a reference.
	actionRe = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	loopRef  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])\.loop\.`) // not .steps.loop.x
)

// Funcs are the template functions available in steps: the Sprig library
// (default, quote, trim, upper, toJson, ...) as in Helm, plus Helm's required.
func Funcs() template.FuncMap {
	f := sprig.TxtFuncMap()
	f["required"] = func(msg string, v any) (any, error) {
		if v == nil || v == "" {
			return nil, errors.New(msg)
		}
		return v, nil
	}
	// Boolean helpers for when, loop.until and if: they never fail on bad
	// input, so a condition can ask about structured output without erroring.
	isJSON := func(v any) bool {
		text, ok := v.(string)
		if !ok {
			return false
		}
		_, err := ParseStructured(text)
		return err == nil
	}
	f["isJSON"] = isJSON
	f["jsonValid"] = isJSON
	f["hasKey"] = func(m, k any) bool {
		key, kok := k.(string)
		if !kok {
			return false
		}
		switch mm := m.(type) {
		case map[string]any:
			_, ok := mm[key]
			return ok
		case map[string]string:
			_, ok := mm[key]
			return ok
		}
		return false
	}
	f["jsonType"] = JSONType
	return f
}

// Parse decodes and validates one workflow.
func Parse(data []byte) (Workflow, error) {
	var w Workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		return Workflow{}, fmt.Errorf("parse workflow: %w", err)
	}
	if w.Agent == "" {
		w.Agent = DefaultAgent
	}
	if err := w.validate(); err != nil {
		return Workflow{}, fmt.Errorf("workflow %q: %w", w.Name, err)
	}
	return w, nil
}

func (w Workflow) validate() error {
	if w.Name == "" {
		return errors.New("name is required")
	}
	if len(w.Steps) == 0 {
		return errors.New("at least one step is required")
	}
	for name := range w.Vars {
		if !idRe.MatchString(name) {
			return fmt.Errorf("invalid var name %q (use letters, digits, underscore)", name)
		}
	}
	v := validator{params: w.Params, vars: w.Vars, declared: map[string]bool{}, structured: map[string]bool{}}
	if err := v.text("run_name", w.RunName, map[string]bool{}, false); err != nil {
		return err
	}
	return v.steps(w.Steps, map[string]bool{}, false)
}

// validator checks steps recursively. visible holds the step ids a template
// may reference at the current position; declared holds every id seen so far.
type validator struct {
	params   map[string]Param
	vars     map[string]string
	declared map[string]bool
	// structured holds the ids of the steps with output_format: json seen so
	// far; only these have .steps.<id>.json.
	structured map[string]bool
	inDefer    bool
	// inParallel is set inside a parallel block, where set is not allowed.
	inParallel bool
}

func (v *validator) steps(steps []Step, visible map[string]bool, inLoop bool) error {
	for i, s := range steps {
		if !idRe.MatchString(s.ID) {
			return fmt.Errorf("step %d: invalid id %q (use letters, digits, underscore)", i+1, s.ID)
		}
		if v.declared[s.ID] {
			return fmt.Errorf("duplicate step id %q", s.ID)
		}
		v.declared[s.ID] = true
		if err := v.step(s, visible, inLoop); err != nil {
			return err
		}
		visible[s.ID] = true
	}
	return nil
}

// MaxWait is the longest duration a wait step accepts (a typo like 3000h
// would otherwise block the run).
const MaxWait = 24 * time.Hour

// ParseWait parses the duration of a wait step (surrounding space is ignored).
// It is used for static values at load time and for rendered templates at run
// time, so both follow the same rules: positive and at most MaxWait.
func ParseWait(text string) (time.Duration, error) { return parseDuration("wait", text) }

// ParseTimeout parses a step's timeout with the rules of ParseWait.
func ParseTimeout(text string) (time.Duration, error) { return parseDuration("timeout", text) }

func parseDuration(what, text string) (time.Duration, error) {
	text = strings.TrimSpace(text)
	d, err := time.ParseDuration(text)
	switch {
	case err != nil:
		return 0, fmt.Errorf("invalid %s duration %q (use a duration like 30s): %w", what, text, err)
	case d <= 0:
		return 0, fmt.Errorf("invalid %s duration %q: must be positive", what, text)
	case d > MaxWait:
		return 0, fmt.Errorf("invalid %s duration %q: must be at most %s", what, text, MaxWait)
	}
	return d, nil
}

// retryStep checks the timeout and retry of a step.
func retryStep(s Step) error {
	if s.Timeout == "" && s.Retry == nil {
		return nil
	}
	if s.Run == "" && s.Prompt == "" && s.Call == "" && (s.Parallel == nil || s.Retry != nil) {
		return fmt.Errorf("step %q: timeout and retry only apply to run, prompt and call steps (parallel takes only timeout)", s.ID)
	}
	if s.Timeout != "" {
		if _, err := ParseTimeout(s.Timeout); err != nil {
			return fmt.Errorf("step %q: %w", s.ID, err)
		}
	}
	r := s.Retry
	if r == nil {
		return nil
	}
	if r.Max < 1 || r.Max > MaxRetries {
		return fmt.Errorf("step %q: retry max must be between 1 and %d", s.ID, MaxRetries)
	}
	switch r.Backoff {
	case "", "fixed", "linear", "exponential":
	default:
		return fmt.Errorf("step %q: unknown retry backoff %q (fixed, linear or exponential)", s.ID, r.Backoff)
	}
	delay := DefaultRetryDelay
	var err error
	if r.Delay != "" {
		if delay, err = parseDuration("retry delay", r.Delay); err != nil {
			return fmt.Errorf("step %q: %w", s.ID, err)
		}
	}
	if r.MaxDelay != "" {
		maxDelay, err := parseDuration("retry max_delay", r.MaxDelay)
		if err != nil {
			return fmt.Errorf("step %q: %w", s.ID, err)
		}
		if maxDelay < delay {
			return fmt.Errorf("step %q: retry max_delay %s is below the delay %s", s.ID, maxDelay, delay)
		}
	}
	return nil
}

func (v *validator) step(s Step, visible map[string]bool, inLoop bool) error {
	kinds := 0
	for _, set := range []bool{s.Run != "", s.Prompt != "", s.Loop != nil, s.Defer != nil, s.Input != "", s.Approve != "", s.Wait != "", s.Call != "", s.Parallel != nil} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return fmt.Errorf("step %q: set exactly one of run, prompt, loop, defer, parallel, input, approve, wait or call", s.ID)
	}
	if err := retryStep(s); err != nil {
		return err
	}
	if s.With != nil && s.Call == "" {
		return fmt.Errorf("step %q: with only applies to call steps", s.ID)
	}
	if strings.Contains(s.Call, "{{") {
		return fmt.Errorf("step %q: call names a workflow and cannot be templated", s.ID)
	}
	if s.Call != "" && (s.Dir != "" || s.Agent != "") {
		return fmt.Errorf("step %q: dir and agent do not apply to call steps", s.ID)
	}
	if s.Default != "" && s.Input == "" {
		return fmt.Errorf("step %q: default only applies to input steps", s.ID)
	}
	if s.Dir != "" && (s.Input != "" || s.Approve != "") {
		return fmt.Errorf("step %q: dir does not apply to input/approve steps", s.ID)
	}
	if s.Dir != "" && s.Wait != "" {
		return fmt.Errorf("step %q: dir does not apply to wait steps", s.ID)
	}
	if s.Wait != "" && !strings.Contains(s.Wait, "{{") { // templated values are checked at run time
		if _, err := ParseWait(s.Wait); err != nil {
			return fmt.Errorf("step %q: %w", s.ID, err)
		}
	}
	if s.Agent != "" && s.Prompt == "" {
		return fmt.Errorf("step %q: agent only applies to prompt steps", s.ID)
	}
	if s.Dir != "" && s.Loop != nil {
		return fmt.Errorf("step %q: dir does not apply to loops (set it on the inner steps)", s.ID)
	}
	if s.Dir != "" && s.Parallel != nil {
		return fmt.Errorf("step %q: dir does not apply to parallel blocks (set it on the branches)", s.ID)
	}
	switch s.OutputFormat {
	case "":
	case "json":
		// exactly one kind is set, so this leaves run, prompt and call
		if s.Loop != nil || s.Defer != nil || s.Parallel != nil || s.Wait != "" || s.Input != "" || s.Approve != "" {
			return fmt.Errorf("step %q: output_format only applies to run, prompt and call steps", s.ID)
		}
	default:
		return fmt.Errorf("step %q: unknown output_format %q (only \"json\")", s.ID, s.OutputFormat)
	}
	if s.OutputSchema != nil {
		if s.OutputFormat != "json" {
			return fmt.Errorf("step %q: output_schema requires output_format: json", s.ID)
		}
		if err := s.OutputSchema.Check(); err != nil {
			return fmt.Errorf("step %q: output_schema: %w", s.ID, err)
		}
	}
	if s.OutputFormat == "json" {
		v.structured[s.ID] = true // before the set check: set_json may read the step's own data
	}
	if len(s.Set)+len(s.SetJSON) > 0 || s.SetName != "" {
		if s.Loop != nil || s.Defer != nil {
			return fmt.Errorf("step %q: set does not apply to loops or defers, nor do set_json and set_name (use them on the inner steps)", s.ID)
		}
		if v.inParallel {
			return fmt.Errorf("step %q: set cannot be used inside a parallel block (branches run concurrently, nor can set_json or set_name); set it on the parallel step itself", s.ID)
		}
		own := map[string]bool{s.ID: true}
		for id := range visible {
			own[id] = true
		}
		if s.Parallel != nil { // applied after the join, so the branches' results are readable
			for _, id := range stepIDs(s.Parallel.Steps) {
				own[id] = true
			}
		}
		for _, k := range s.SetKeys() {
			if _, dup := s.SetJSON[k]; dup {
				return fmt.Errorf("step %q: var %q is in both set and set_json", s.ID, k)
			}
		}
		for _, f := range []struct {
			field string
			m     map[string]string
		}{{"set", s.Set}, {"set_json", s.SetJSON}} {
			for _, k := range sortedKeys(f.m) {
				if !idRe.MatchString(k) {
					return fmt.Errorf("step %q: invalid var name %q in %s (use letters, digits, underscore)", s.ID, k, f.field)
				}
				if _, ok := v.vars[k]; !ok {
					return fmt.Errorf("step %q: %s sets undeclared var %q", s.ID, f.field, k)
				}
				if err := v.text(s.ID, f.m[k], own, inLoop); err != nil {
					return err
				}
			}
		}
	}
	if s.SetName != "" {
		own := map[string]bool{s.ID: true}
		for id := range visible {
			own[id] = true
		}
		if s.Parallel != nil {
			for _, id := range stepIDs(s.Parallel.Steps) {
				own[id] = true
			}
		}
		if err := v.text(s.ID, s.SetName, own, inLoop); err != nil {
			return err
		}
	}
	for _, text := range []string{s.When, s.Dir, s.Run, s.Prompt, s.Input, s.Approve, s.Wait, s.Description} {
		if err := v.text(s.ID, text, visible, inLoop); err != nil {
			return err
		}
	}
	// A description is stored and shown unmasked, so it must not embed a step's
	// output (which may hold secrets); status and iterations are fine.
	if usesStepOutput(s.Description) {
		return fmt.Errorf("step %q: description may only use .steps.<id>.status and .steps.<id>.iterations, not step outputs (descriptions are stored and shown unmasked)", s.ID)
	}
	for _, k := range sortedKeys(s.With) {
		if err := v.text(s.ID, s.With[k], visible, inLoop); err != nil {
			return err
		}
	}
	if v.inDefer && (unsafeRunRef(s.Run) || unsafeRunRef(s.Dir)) {
		return fmt.Errorf("step %q: do not use {{.run.error}} (or .run as a whole) in a shell command (it is not quoted and can inject code); use \"$BLUEPRINT_RUN_ERROR\"", s.ID)
	}
	if s.Defer != nil {
		return v.deferStep(s, visible, inLoop)
	}
	if s.Parallel != nil {
		return v.parallel(s, visible, inLoop)
	}
	if s.Loop == nil {
		return nil
	}
	return v.loop(s, visible, inLoop)
}

// stepIDs lists the ids of steps and of every step nested in them.
func stepIDs(steps []Step) []string {
	var ids []string
	for _, s := range steps {
		ids = append(ids, s.ID)
		if s.Loop != nil {
			ids = append(ids, stepIDs(s.Loop.Steps)...)
		}
		if s.Defer != nil {
			ids = append(ids, stepIDs(s.Defer.Steps)...)
		}
		if s.Parallel != nil {
			ids = append(ids, stepIDs(s.Parallel.Steps)...)
		}
	}
	return ids
}

// parallel validates a parallel block. Like the other steps it adds to the
// caller's visible map: once all branches are checked, their ids become
// visible. Each branch is validated against its own copy of visible, so
// siblings cannot see each other.
func (v *validator) parallel(s Step, visible map[string]bool, inLoop bool) error {
	p := s.Parallel
	switch {
	case p.Max < 0:
		return fmt.Errorf("step %q: parallel max must not be negative", s.ID)
	case len(p.Steps) < 2:
		return fmt.Errorf("step %q: parallel needs at least two steps (with a single step, drop the parallel block and use the step directly)", s.ID)
	}
	for _, b := range p.Steps {
		if b.Defer != nil {
			return fmt.Errorf("step %q: a defer cannot be a branch of a parallel block (put it in a loop with max 1, or before the block)", b.ID)
		}
	}
	prev := v.inParallel
	v.inParallel = true
	defer func() { v.inParallel = prev }()
	// every branch sees what finished before the block, not its siblings
	for _, b := range p.Steps {
		inner := map[string]bool{}
		for id := range visible {
			inner[id] = true
		}
		if err := v.steps([]Step{b}, inner, inLoop); err != nil {
			return err
		}
	}
	for _, id := range stepIDs(p.Steps) { // results stay readable after the block
		visible[id] = true
	}
	return nil
}

// safeStepRef matches the .steps references a description may use.
var safeStepRef = regexp.MustCompile(`\.steps\.[A-Za-z0-9_]+\.(?:status|iterations)\b`)

// usesStepOutput reports whether text reads .steps other than status/iterations.
func usesStepOutput(text string) bool {
	return strings.Contains(safeStepRef.ReplaceAllString(text, ""), ".steps")
}

// unsafeRunRef reports whether text uses .run other than .run.id/.dir/.status.
func unsafeRunRef(text string) bool {
	for _, a := range actionRe.FindAllString(text, -1) {
		for _, m := range runRef.FindAllStringSubmatch(a, -1) {
			if m[1] == "" {
				return true
			}
		}
	}
	return false
}

func (v *validator) deferStep(s Step, visible map[string]bool, inLoop bool) error {
	switch {
	case v.inDefer:
		return fmt.Errorf("step %q: defers cannot be nested", s.ID)
	case s.Dir != "" || s.Agent != "":
		return fmt.Errorf("step %q: dir and agent do not apply to defers (set them on the inner steps)", s.ID)
	case s.When != "":
		return fmt.Errorf("step %q: when does not apply to a defer as a whole; put the condition on the inner steps (a registered defer always runs)", s.ID)
	case len(s.Defer.Steps) == 0:
		return fmt.Errorf("step %q: defer needs at least one step", s.ID)
	}
	if t := s.Defer.Timeout; t != "" {
		if d, err := time.ParseDuration(t); err != nil || d <= 0 {
			return fmt.Errorf("step %q: defer timeout %q must be a positive duration like 30m", s.ID, t)
		}
	}
	inner := map[string]bool{}
	for id := range visible {
		inner[id] = true
	}
	v.inDefer = true
	defer func() { v.inDefer = false }()
	return v.steps(s.Defer.Steps, inner, inLoop)
}

func (v *validator) loop(s Step, visible map[string]bool, inLoop bool) error {
	l := s.Loop
	if inLoop {
		return fmt.Errorf("step %q: loops cannot be nested", s.ID)
	}
	if l.Max < 1 {
		return fmt.Errorf("step %q: loop max must be at least 1", s.ID)
	}
	if len(l.Steps) == 0 {
		return fmt.Errorf("step %q: loop needs at least one step", s.ID)
	}
	// inside the block every inner step is referencable (previous iteration's result)
	inner := map[string]bool{}
	for id := range visible {
		inner[id] = true
	}
	for _, in := range l.Steps {
		inner[in.ID] = true
	}
	if err := v.steps(l.Steps, inner, true); err != nil {
		return err
	}
	if err := v.text(s.ID, l.Until, inner, true); err != nil {
		return err
	}
	for _, in := range l.Steps { // inner results stay readable after the loop
		visible[in.ID] = true
	}
	return nil
}

func (v *validator) text(stepID, text string, visible map[string]bool, inLoop bool) error {
	if text == "" {
		return nil
	}
	if _, err := template.New(stepID).Funcs(Funcs()).Parse(text); err != nil {
		return fmt.Errorf("step %q: invalid template: %w", stepID, err)
	}
	for _, m := range stepRef.FindAllStringSubmatch(text, -1) {
		if !visible[m[1]] {
			if v.inParallel {
				return fmt.Errorf("step %q: references %q which is not an earlier step (branches of a parallel block run concurrently and cannot read each other's results; read it after the block)", stepID, m[1])
			}
			return fmt.Errorf("step %q: references %q which is not an earlier step", stepID, m[1])
		}
	}
	for _, m := range jsonRef.FindAllStringSubmatch(text, -1) {
		if !v.structured[m[1]] {
			return fmt.Errorf("step %q: reads .steps.%s.json but step %q has no output_format: json", stepID, m[1], m[1])
		}
	}
	for _, m := range paramRef.FindAllStringSubmatch(text, -1) {
		if _, ok := v.params[m[1]]; !ok {
			return fmt.Errorf("step %q: references undeclared param %q", stepID, m[1])
		}
	}
	for _, a := range actionRe.FindAllString(text, -1) {
		for _, m := range varRef.FindAllStringSubmatch(a, -1) {
			if _, ok := v.vars[m[1]]; !ok {
				return fmt.Errorf("step %q: references undeclared var %q", stepID, m[1])
			}
		}
	}
	if !inLoop && loopRef.MatchString(text) {
		return fmt.Errorf("step %q: .loop is only available inside a loop", stepID)
	}
	return nil
}

// ResolveParams applies defaults and checks required params and unknown keys.
func (w Workflow) ResolveParams(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k := range in {
		if _, ok := w.Params[k]; !ok {
			return nil, &ParamError{Param: k, Unknown: true}
		}
	}
	for name, p := range w.Params {
		v := in[name]
		if v == "" {
			v = p.Default
		}
		if v == "" && p.Required {
			return nil, &ParamError{Param: name}
		}
		out[name] = v
	}
	return out, nil
}

// ParamNames returns the declared param names in stable order.
func (w Workflow) ParamNames() []string {
	names := make([]string, 0, len(w.Params))
	for n := range w.Params {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Load reads all *.yaml workflows in dir, sorted by name.
// A missing dir yields no workflows.
func Load(dir string) ([]Workflow, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	var all []Workflow
	fileOf := map[string]string{} // workflow name -> file
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		w, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		if other, dup := fileOf[w.Name]; dup {
			return nil, fmt.Errorf("%s: workflow name %q is already used by %s", filepath.Base(f), w.Name, other)
		}
		fileOf[w.Name] = filepath.Base(f)
		all = append(all, w)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	if err := ValidateCalls(all); err != nil {
		return nil, err
	}
	return all, nil
}
