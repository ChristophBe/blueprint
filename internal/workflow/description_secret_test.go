package workflow

import "testing"

// Descriptions are stored and shown unmasked, so they cannot embed step outputs.
func TestDescriptionRejectsStepOutput(t *testing.T) {
	pre := "name: n\nsteps: [{id: a, run: x}, {id: b, run: y, description: '"
	for _, d := range []string{"{{.steps.a.output}}", `{{index .steps "a"}}`, "{{.steps.a}}", "{{.steps}}"} {
		if _, err := Parse([]byte(pre + d + "'}]")); err == nil {
			t.Errorf("%q: want error", d)
		}
	}
	for _, d := range []string{"{{.steps.a.status}}", "{{.steps.a.iterations}} passes"} {
		if _, err := Parse([]byte(pre + d + "'}]")); err != nil {
			t.Errorf("%q: %v", d, err)
		}
	}
}
