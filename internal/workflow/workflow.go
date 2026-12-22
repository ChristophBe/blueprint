// Package workflow defines workflow templates and loads them from YAML.
package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"text/template"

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

// Step is either a shell command (Run) or a prompt for the agent (Prompt).
type Step struct {
	ID     string `yaml:"id" json:"id"`
	Run    string `yaml:"run" json:"run,omitempty"`
	Prompt string `yaml:"prompt" json:"prompt,omitempty"`
}

// Workflow is a project-defined template.
type Workflow struct {
	Name        string           `yaml:"name" json:"name"`
	Description string           `yaml:"description" json:"description"`
	Params      map[string]Param `yaml:"params" json:"params,omitempty"`
	Agent       string           `yaml:"agent" json:"agent,omitempty"`
	Steps       []Step           `yaml:"steps" json:"steps"`
}

var (
	idRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	stepRef  = regexp.MustCompile(`\.steps\.([A-Za-z0-9_]+)`)
	paramRef = regexp.MustCompile(`\.params\.([A-Za-z0-9_]+)`)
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
	seen := map[string]bool{}
	for i, s := range w.Steps {
		if !idRe.MatchString(s.ID) {
			return fmt.Errorf("step %d: invalid id %q (use letters, digits, underscore)", i+1, s.ID)
		}
		if seen[s.ID] {
			return fmt.Errorf("duplicate step id %q", s.ID)
		}
		if (s.Run == "") == (s.Prompt == "") {
			return fmt.Errorf("step %q: set exactly one of run or prompt", s.ID)
		}
		text := s.Run + s.Prompt
		if _, err := template.New(s.ID).Funcs(Funcs()).Parse(text); err != nil {
			return fmt.Errorf("step %q: invalid template: %w", s.ID, err)
		}
		for _, m := range stepRef.FindAllStringSubmatch(text, -1) {
			if !seen[m[1]] {
				return fmt.Errorf("step %q: references %q which is not an earlier step", s.ID, m[1])
			}
		}
		for _, m := range paramRef.FindAllStringSubmatch(text, -1) {
			if _, ok := w.Params[m[1]]; !ok {
				return fmt.Errorf("step %q: references undeclared param %q", s.ID, m[1])
			}
		}
		seen[s.ID] = true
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
