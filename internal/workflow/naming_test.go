package workflow

import "testing"

func TestRunNameAllowsOnlyParamsAndRunID(t *testing.T) {
	if _, err := Parse([]byte("name: n\nrun_name: 'r {{.run.id}}'\nsteps: [{id: a, run: x}]")); err != nil {
		t.Errorf(".run.id in run_name: %v", err)
	}
	if _, err := Parse([]byte("name: n\nrun_name: 'r {{.loop.index}}'\nsteps: [{id: a, run: x}]")); err == nil {
		t.Error(".loop in run_name: want error")
	}
}

func TestDescriptionAndRunNameValidation(t *testing.T) {
	ok := "name: n\nrun_name: 'x {{.params.p}}'\nparams: {p: {}}\nsteps: [{id: a, description: 'd {{.params.p}}', run: x}, {id: b, description: '{{.steps.a.status}}', run: y}]"
	w, err := Parse([]byte(ok))
	if err != nil || w.RunName == "" || w.Steps[0].Description == "" {
		t.Fatalf("valid: %+v %v", w, err)
	}
	for name, y := range map[string]string{
		"unknown step in description":  "name: n\nsteps: [{id: a, description: '{{.steps.b.output}}', run: x}, {id: b, run: y}]",
		"unknown param in description": "name: n\nsteps: [{id: a, description: '{{.params.q}}', run: x}]",
		"bad run_name":                 "name: n\nrun_name: '{{.nope'\nsteps: [{id: a, run: x}]",
		"step ref in run_name":         "name: n\nrun_name: '{{.steps.a.output}}'\nsteps: [{id: a, run: x}]",
	} {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
