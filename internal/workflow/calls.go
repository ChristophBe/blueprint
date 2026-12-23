package workflow

import (
	"fmt"
	"sort"
	"strings"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// callSites returns the call steps of steps, including those in loops and defers.
func callSites(steps []Step) []Step {
	var out []Step
	for _, s := range steps {
		if s.Call != "" {
			out = append(out, s)
		}
		if s.Loop != nil {
			out = append(out, callSites(s.Loop.Steps)...)
		}
		if s.Defer != nil {
			out = append(out, callSites(s.Defer.Steps)...)
		}
		if s.Parallel != nil {
			out = append(out, callSites(s.Parallel.Steps)...)
		}
	}
	return out
}

// ValidateCalls checks the calls between workflows: every target exists, every
// with key is a param of the target, required params without a default are
// provided (an empty value counts as not passed, as in ResolveParams, so a
// templated value that renders empty fails at runtime), called workflows have
// unique names, and no workflow calls itself, directly or indirectly.
func ValidateCalls(all []Workflow) error {
	byName := map[string]Workflow{}
	count := map[string]int{}
	for _, w := range all {
		byName[w.Name] = w
		count[w.Name]++
	}
	edges := map[string][]string{}
	for _, w := range all {
		for _, s := range callSites(w.Steps) {
			t, ok := byName[s.Call]
			if !ok {
				return fmt.Errorf("workflow %q: step %q calls unknown workflow %q", w.Name, s.ID, s.Call)
			}
			if count[s.Call] > 1 {
				return fmt.Errorf("workflow %q: step %q calls %q, but several workflows have that name", w.Name, s.ID, s.Call)
			}
			for _, k := range sortedKeys(s.With) {
				if _, ok := t.Params[k]; !ok {
					return fmt.Errorf("workflow %q: step %q passes unknown param %q to %q", w.Name, s.ID, k, t.Name)
				}
			}
			for _, name := range t.ParamNames() {
				if p := t.Params[name]; p.Required && p.Default == "" && s.With[name] == "" {
					return fmt.Errorf("workflow %q: step %q does not pass required param %q of %q", w.Name, s.ID, name, t.Name)
				}
			}
			edges[w.Name] = append(edges[w.Name], t.Name)
		}
	}
	const visiting, done = 1, 2
	state := map[string]int{}
	var path []string
	var visit func(n string) error
	visit = func(n string) error {
		switch state[n] {
		case done:
			return nil
		case visiting:
			i := 0
			for path[i] != n {
				i++
			}
			cycle := append(append([]string{}, path[i:]...), n)
			return fmt.Errorf("workflow call cycle: %s", strings.Join(cycle, " -> "))
		}
		state[n] = visiting
		path = append(path, n)
		for _, m := range edges[n] {
			if err := visit(m); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[n] = done
		return nil
	}
	for _, w := range all {
		if err := visit(w.Name); err != nil {
			return err
		}
	}
	return nil
}
