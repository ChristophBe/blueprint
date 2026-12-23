package workflow

import "testing"

// run_name and descriptions are validated at load like every other template.
func TestNamesAndDescriptionsAreValidatedAtLoad(t *testing.T) {
	for name, y := range map[string]string{
		"undeclared param in run_name":  "name: n\nrun_name: '{{.params.q}}'\nsteps: [{id: a, run: x}]",
		"function typo in description":  "name: n\nsteps: [{id: a, description: '{{nope .run.id}}', run: x}]",
		"loop in description of a loop": "name: n\nsteps: [{id: l, description: 'pass {{.loop.index}}', loop: {max: 2, steps: [{id: a, run: x}]}}]",
		"loop in description outside":   "name: n\nsteps: [{id: a, description: '{{.loop.index}}', run: x}]",
	} {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	// .loop is fine on the steps inside the loop, .run.id in descriptions anywhere
	ok := "name: n\nsteps: [{id: l, description: 'run {{.run.id}}', loop: {max: 2, steps: [{id: a, description: 'pass {{.loop.index}}', run: x}]}}]"
	if _, err := Parse([]byte(ok)); err != nil {
		t.Errorf("valid: %v", err)
	}
}
