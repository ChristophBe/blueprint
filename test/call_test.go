package test

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

var callFiles = map[string]string{
	"child.yaml": `
name: child
params: {who: {required: true}, shout: {default: "no"}}
steps:
  - id: make
    run: 'echo "hello {{.params.who}} parent=$BLUEPRINT_PARENT_RUN_ID"'
  - id: last
    run: 'echo "last of {{.params.who}}"'
`,
	"boom.yaml": `
name: boom
steps:
  - {id: bad, run: 'echo child went wrong; exit 3'}
`,
	"parent.yaml": `
name: parent
steps:
  - id: ask
    call: child
    with: {who: "{{.run.id}}"}
  - id: tolerated
    call: boom
    allow_failure: true
  - id: report
    run: 'echo "ask=[{{.steps.ask.output | trim}}] tolerated={{.steps.tolerated.status}}"'
`,
	"parent_fails.yaml": `
name: parent_fails
steps:
  - {id: first, call: boom}
  - {id: never, run: echo never}
`,
}

// TestCallRunsAChildAsItsOwnRun checks the child run, its params, the output and the parent link.
func TestCallRunsAChildAsItsOwnRun(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, callFiles)
	code, parent := runJSON(t, bin, dir, "parent")
	if code != 0 || parent.Status != store.Success {
		t.Fatalf("code %d, run %+v", code, parent)
	}
	ask, _ := parent.Step("ask")
	if ask.Call == "" || ask.CallWorkflow != "child" {
		t.Fatalf("call step = %+v", ask)
	}
	// the call's output is the child's last output
	if strings.TrimSpace(ask.Output) != "last of "+parent.ID {
		t.Errorf("output = %q", ask.Output)
	}
	if tol, _ := parent.Step("tolerated"); tol.Status != store.Failed {
		t.Errorf("tolerated = %+v", tol)
	}
	if rep, _ := parent.Step("report"); strings.TrimSpace(rep.Output) != "ask=[last of "+parent.ID+"] tolerated=failed" {
		t.Errorf("report = %q", rep.Output)
	}
	// the child is a stored run of its own: readable by id, listed, and linked to the parent
	_, made, _ := exec1(t, bin, dir, "result", ask.Call, "make")
	if strings.TrimSpace(made) != "hello "+parent.ID+" parent="+parent.ID {
		t.Errorf("child step make = %q", made)
	}
	_, list, _ := exec1(t, bin, dir, "runs")
	for _, id := range []string{parent.ID, ask.Call} {
		if !strings.Contains(list, id) {
			t.Errorf("runs does not list %s:\n%s", id, list)
		}
	}
	child := readRun(t, dir, ask.Call)
	if child.Parent != parent.ID || child.Workflow != "child" || child.Status != store.Success {
		t.Errorf("child run = %+v", child)
	}
}

// TestCallFailureFailsTheParent: a failing child fails the call step and the run (exit 1).
func TestCallFailureFailsTheParent(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, callFiles)
	code, r := runJSON(t, bin, dir, "parent_fails")
	first, _ := r.Step("first")
	never, _ := r.Step("never")
	if code != 1 || r.Status != store.Failed || first.Status != store.Failed || never.Status != store.Pending {
		t.Fatalf("code %d, run %s, first %+v, never %+v", code, r.Status, first, never)
	}
	if child := readRun(t, dir, first.Call); child.Status != store.Failed {
		t.Errorf("child = %+v", child)
	}
}

// TestCallIsCheckedWhenLoading rejects a bad call before anything runs.
func TestCallIsCheckedWhenLoading(t *testing.T) {
	bin := build(t)
	for name, files := range map[string]map[string]string{
		"unknown target":   {"a.yaml": "name: a\nsteps: [{id: x, call: missing}]\n"},
		"missing required": {"a.yaml": "name: a\nsteps: [{id: x, call: b}]\n", "b.yaml": "name: b\nparams: {p: {required: true}}\nsteps: [{id: y, run: echo}]\n"},
		"unknown with key": {"a.yaml": "name: a\nsteps: [{id: x, call: b, with: {nope: 1}}]\n", "b.yaml": "name: b\nsteps: [{id: y, run: echo}]\n"},
		"cycle":            {"a.yaml": "name: a\nsteps: [{id: x, call: b}]\n", "b.yaml": "name: b\nsteps: [{id: y, call: a}]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := projectWith(t, files)
			code, _, errOut := exec1(t, bin, dir, "run", "a")
			if code == 0 || errOut == "" {
				t.Errorf("code %d, stderr %q: a broken call was accepted", code, errOut)
			}
			if code, _, _ := exec1(t, bin, dir, "list"); code == 0 {
				t.Errorf("list accepted the broken project")
			}
		})
	}
}
