package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func TestRunNameIDAndParamsPopulatedBeforeFirstSave(t *testing.T) {
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(),
		wf(t, "name: n\nrun_name: '{{.params.p}}-{{.run.id}}'\nparams: {p: {}}\nsteps: [{id: a, run: echo}]"), map[string]string{"p": "x"})
	if err != nil || run.Name != "x-"+run.ID {
		t.Fatalf("name = %q id = %q err = %v", run.Name, run.ID, err)
	}
}

func TestRunNameRenderFailureIsRecorded(t *testing.T) {
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(),
		wf(t, "name: n\nrun_name: '{{required \"boom\" \"\"}}'\nsteps: [{id: a, run: echo}]"), nil)
	if err != nil || run.Status != store.Success || run.Name != "" {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if len(run.Warnings) != 1 || !strings.Contains(run.Warnings[0], "run_name") {
		t.Errorf("warnings = %q", run.Warnings)
	}
}

func TestDescriptionRenderFailureIsRecorded(t *testing.T) {
	run, _ := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(),
		wf(t, "name: n\nsteps: [{id: a, description: '{{required \"boom\" \"\"}}', run: echo}]"), nil)
	if len(run.Warnings) != 1 || !strings.Contains(run.Warnings[0], `step "a" description`) {
		t.Errorf("warnings = %q", run.Warnings)
	}
}

func TestNameAndDescriptionAreNormalizedAndCapped(t *testing.T) {
	long := strings.Repeat("x", 500)
	run, _ := Engine{Exec: &fakeExec{}, Store: &memStore{}, RunName: "  a\tb\n\x1b[31mc  " + long}.Run(context.Background(),
		wf(t, "name: n\nparams: {p: {}}\nsteps: [{id: a, description: '{{.params.p}}', run: echo}]"),
		map[string]string{"p": "l1\nl2\x1b[0m " + long})
	if !strings.HasPrefix(run.Name, "a b [31mc xxx") || len([]rune(run.Name)) != store.MaxNameLen || !strings.HasSuffix(run.Name, "…") {
		t.Errorf("name = %q", run.Name)
	}
	d := run.Steps[0].Description
	if !strings.HasPrefix(d, "l1 l2[0m xxx") || len([]rune(d)) != store.MaxDescriptionLen || strings.ContainsAny(d, "\n\x1b") {
		t.Errorf("description = %q", d)
	}
}

// A skipped step still gets its description: it is rendered before `when`.
func TestDescriptionOnSkippedAndDeferSteps(t *testing.T) {
	w := wf(t, `name: n
params: {p: {}}
steps:
  - id: a
    description: "skip {{.params.p}}"
    when: 'false'
    run: echo
  - id: d
    description: "cleanup {{.params.p}}"
    defer:
      steps:
        - {id: c, run: echo}
`)
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, map[string]string{"p": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := run.Step("a"); s.Status != store.Skipped || s.Description != "skip x" {
		t.Errorf("skipped step = %+v", s)
	}
	if s, _ := run.Step("d"); s.Description != "cleanup x" {
		t.Errorf("defer step = %+v", s)
	}
}
