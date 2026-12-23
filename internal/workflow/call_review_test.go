package workflow

import (
	"strings"
	"testing"
)

func TestValidateCallsDuplicateNames(t *testing.T) {
	a := mustParse(t, "name: a\nsteps: [{id: x, run: echo}]")
	err := ValidateCalls([]Workflow{a, a})
	if err == nil || !strings.Contains(err.Error(), "duplicate workflow name") {
		t.Errorf("err = %v", err)
	}
}

func TestParseRejectsTemplatedCall(t *testing.T) {
	_, err := Parse([]byte("name: n\nparams: {x: {}}\nsteps: [{id: a, call: '{{.params.x}}'}]"))
	if err == nil || !strings.Contains(err.Error(), "cannot be templated") {
		t.Errorf("err = %v", err)
	}
}

func TestValidateCallsEmptyWithCountsAsMissing(t *testing.T) {
	callee := mustParse(t, "name: callee\nparams: {tag: {required: true}}\nsteps: [{id: a, run: echo}]")
	caller := mustParse(t, "name: caller\nsteps: [{id: c, call: callee, with: {tag: ''}}]")
	if err := ValidateCalls([]Workflow{callee, caller}); err == nil || !strings.Contains(err.Error(), `required param "tag"`) {
		t.Errorf("err = %v", err)
	}
}
