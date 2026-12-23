// Package workflow defines workflow templates and loads them from YAML.
package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
}

// Step is a shell command (Run), a prompt for the agent (Prompt), a Loop, or a
// question for a human: Input (free text, Default if left empty) or Approve
// (approve, or reject with a comment). When is an optional condition;
// AllowFailure lets the run continue after a failure.
// Dir runs the step in another directory, Agent overrides the workflow's agent.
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

// Workflow is a project-defined template.
type Workflow struct {
	Name        string           `yaml:"name" json:"name"`
	Description string           `yaml:"description" json:"description"`
	Params      map[string]Param `yaml:"params" json:"params,omitempty"`
	Agent       string           `yaml:"agent" json:"agent,omitempty"`
	RunName     string           `yaml:"run_name" json:"run_name,omitempty"` // templated name of each run (.params.*, .run.id)
	Steps       []Step           `yaml:"steps" json:"steps"`
}

var (
	idRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	stepRef  = regexp.MustCompile(`\.steps\.([A-Za-z0-9_]+)`)
	paramRef = regexp.MustCompile(`\.params\.([A-Za-z0-9_]+)`)
	// any use of .run; group 1 is set for the shell-safe .run.id/.dir/.status.
	// This also catches {{.run | toJson}}, {{index .run "error"}} and {{with .run}}.
	// The leading class skips .steps.run.x and .params.run.
	runRef  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])\.run\b(\.(?:id|dir|status)\b)?`)
	loopRef = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])\.loop\.`) // not .steps.loop.x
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
	v := validator{params: w.Params, declared: map[string]bool{}}
	if err := v.text("run_name", w.RunName, map[string]bool{}, false); err != nil {
		return err
	}
	return v.steps(w.Steps, map[string]bool{}, false)
}

// validator checks steps recursively. visible holds the step ids a template
// may reference at the current position; declared holds every id seen so far.
type validator struct {
	params   map[string]Param
	declared map[string]bool
	inDefer  bool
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

func (v *validator) step(s Step, visible map[string]bool, inLoop bool) error {
	kinds := 0
	for _, set := range []bool{s.Run != "", s.Prompt != "", s.Loop != nil, s.Defer != nil, s.Input != "", s.Approve != ""} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return fmt.Errorf("step %q: set exactly one of run, prompt, loop, defer, input or approve", s.ID)
	}
	if s.Default != "" && s.Input == "" {
		return fmt.Errorf("step %q: default only applies to input steps", s.ID)
	}
	if s.Dir != "" && (s.Input != "" || s.Approve != "") {
		return fmt.Errorf("step %q: dir does not apply to input/approve steps", s.ID)
	}
	if s.Agent != "" && s.Prompt == "" {
		return fmt.Errorf("step %q: agent only applies to prompt steps", s.ID)
	}
	if s.Dir != "" && s.Loop != nil {
		return fmt.Errorf("step %q: dir does not apply to loops (set it on the inner steps)", s.ID)
	}
	for _, text := range []string{s.When, s.Dir, s.Run, s.Prompt, s.Input, s.Approve, s.Description} {
		if err := v.text(s.ID, text, visible, inLoop); err != nil {
			return err
		}
	}
	// A description is stored and shown unmasked, so it must not embed a step's
	// output (which may hold secrets); status and iterations are fine.
	if usesStepOutput(s.Description) {
		return fmt.Errorf("step %q: description may only use .steps.<id>.status and .steps.<id>.iterations, not step outputs (descriptions are stored and shown unmasked)", s.ID)
	}
	if v.inDefer && (unsafeRunRef(s.Run) || unsafeRunRef(s.Dir)) {
		return fmt.Errorf("step %q: do not use {{.run.error}} (or .run as a whole) in a shell command (it is not quoted and can inject code); use \"$DEV_FLOW_RUN_ERROR\"", s.ID)
	}
	if s.Defer != nil {
		return v.deferStep(s, visible, inLoop)
	}
	if s.Loop == nil {
		return nil
	}
	return v.loop(s, visible, inLoop)
}

// safeStepRef matches the .steps references a description may use.
var safeStepRef = regexp.MustCompile(`\.steps\.[A-Za-z0-9_]+\.(?:status|iterations)\b`)

// usesStepOutput reports whether text reads .steps other than status/iterations.
func usesStepOutput(text string) bool {
	return strings.Contains(safeStepRef.ReplaceAllString(text, ""), ".steps")
}

// unsafeRunRef reports whether text uses .run other than .run.id/.dir/.status.
func unsafeRunRef(text string) bool {
	for _, m := range runRef.FindAllStringSubmatch(text, -1) {
		if m[1] == "" {
			return true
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
			return fmt.Errorf("step %q: references %q which is not an earlier step", stepID, m[1])
		}
	}
	for _, m := range paramRef.FindAllStringSubmatch(text, -1) {
		if _, ok := v.params[m[1]]; !ok {
			return fmt.Errorf("step %q: references undeclared param %q", stepID, m[1])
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
			return nil, fmt.Errorf("unknown param %q", k)
		}
	}
	for name, p := range w.Params {
		v := in[name]
		if v == "" {
			v = p.Default
		}
		if v == "" && p.Required {
			return nil, fmt.Errorf("missing required param %q", name)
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
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		w, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		all = append(all, w)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all, nil
}
