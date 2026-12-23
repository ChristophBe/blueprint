package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// A description that fails in every iteration of a loop yields one warning per step, not per pass.
func TestDescriptionWarningsInLoopAreDeduplicated(t *testing.T) {
	w := wf(t, `name: n
steps:
  - id: l
    loop:
      max: 5
      steps:
        - {id: a, description: '{{required "boom" ""}}', run: echo}
        - {id: b, description: '{{required "bang" ""}}', run: echo}
`)
	run, _ := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, nil)
	if len(run.Warnings) != 2 {
		t.Errorf("warnings = %q, want one per step", run.Warnings)
	}
}

func TestWarningsAreCapped(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("name: n\nsteps:\n")
	for i := 0; i < 3*maxWarnings; i++ {
		fmt.Fprintf(&sb, "  - {id: s%d, description: '{{required \"boom\" \"\"}}', run: echo}\n", i)
	}
	run, _ := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), wf(t, sb.String()), nil)
	if len(run.Warnings) != maxWarnings+1 || !strings.Contains(run.Warnings[maxWarnings], "further") {
		t.Errorf("%d warnings: %q", len(run.Warnings), run.Warnings)
	}
}

// An override that normalizes to nothing is reported, and run_name is used instead.
func TestEmptyNameOverrideWarns(t *testing.T) {
	for _, name := range []string{"   ", "\x1b", " \t\n"} {
		run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, RunName: name}.Run(context.Background(),
			wf(t, "name: n\nrun_name: fallback\nsteps: [{id: a, run: echo}]"), nil)
		if err != nil || run.Name != "fallback" || len(run.Warnings) != 1 || !strings.Contains(run.Warnings[0], "name override") {
			t.Errorf("%q: name %q warnings %q err %v", name, run.Name, run.Warnings, err)
		}
	}
}
