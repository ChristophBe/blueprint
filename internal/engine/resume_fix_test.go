package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const fixOld = "name: w\nsteps: [{id: a, run: one}, {id: b, run: broken}, {id: z, run: three}]"

// failedAt runs yaml with command failing and returns the failed run.
func failedAt(t *testing.T, yaml, command string) store.Run {
	t.Helper()
	ex := &fakeExec{fail: map[string]error{command: errors.New("exit status 1")}}
	prev, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, yaml), nil)
	if err == nil || prev.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", prev, err)
	}
	return prev
}

func TestResumeFix(t *testing.T) {
	tests := []struct {
		name      string
		yaml      string
		fix       bool
		wantErr   string
		wantCalls string
	}{
		{"fixed step runs again", "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]", true, "", "fixed,three"},
		{"without fix the change is refused", "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]", false, "changed since", ""},
		{"step added after the failure", "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}, {id: y, run: four}]", true, "", "fixed,three,four"},
		{"step removed after the failure", "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}]", true, "", "fixed"},
		{"step inserted before the failed one", "name: w\nsteps: [{id: a, run: one}, {id: n, run: new}, {id: b, run: broken}]", true, "", "new,broken"},
		{"finished step changed", "name: w\nsteps: [{id: a, run: changed}, {id: b, run: fixed}, {id: z, run: three}]", true, "already ran", ""},
		{"finished step id changed", "name: w\nsteps: [{id: x, run: one}, {id: b, run: fixed}, {id: z, run: three}]", true, "already ran", ""},
		{"finished step removed", "name: w\nsteps: [{id: b, run: fixed}, {id: z, run: three}]", true, "already ran", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev := failedAt(t, fixOld, "broken")
			ex := &fakeExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev), Fix: tt.fix}.Resume(context.Background(), wf(t, tt.yaml), prev)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || run.ID != "" || len(ex.calls) != 0 {
					t.Fatalf("run = %+v err = %v calls = %v, want %q", run, err, ex.calls, tt.wantErr)
				}
				return
			}
			if err != nil || run.Status != store.Success {
				t.Fatalf("run = %+v err = %v", run, err)
			}
			var got []string
			for _, c := range ex.calls {
				got = append(got, c.command)
			}
			if strings.Join(got, ",") != tt.wantCalls {
				t.Errorf("calls = %v, want %s", got, tt.wantCalls)
			}
			if a, _ := run.Step("a"); a.Output != prev.Steps[0].Output || a.Status != store.Success {
				t.Errorf("kept step = %+v", a)
			}
		})
	}
}

func TestResumeFixUpdatesTheDefinition(t *testing.T) {
	prev := failedAt(t, fixOld, "broken")
	fixed := wf(t, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]")
	run, err := Engine{Exec: &fakeExec{}, Store: storeOf(prev), Fix: true}.Resume(context.Background(), fixed, prev)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := definition(fixed)
	if run.Def != want || run.Def == prev.Def {
		t.Errorf("def = %s, want the new one %s", run.Def, want)
	}
	if len(run.Warnings) != 1 || !strings.Contains(run.Warnings[0], "changed workflow") {
		t.Errorf("warnings = %v", run.Warnings)
	}
}

func TestResumeFixRefusals(t *testing.T) {
	t.Run("defers already ran", func(t *testing.T) {
		yaml := "name: w\nsteps: [{id: d, defer: {steps: [{id: c, run: cleanup}]}}, {id: a, run: one}, {id: b, run: broken}]"
		prev := failedAt(t, yaml, "broken")
		fixed := wf(t, strings.Replace(yaml, "broken", "fixed", 1))
		run, err := Engine{Exec: &fakeExec{}, Store: storeOf(prev), Fix: true}.Resume(context.Background(), fixed, prev)
		if err == nil || !strings.Contains(err.Error(), "already ran") || run.ID != "" {
			t.Errorf("run = %+v err = %v", run, err)
		}
	})
	t.Run("a second fix resume of the running run", func(t *testing.T) {
		prev := failedAt(t, fixOld, "broken")
		fixed := wf(t, "name: w\nsteps: [{id: a, run: one}, {id: b, run: fixed}, {id: z, run: three}]")
		st := storeOf(prev)
		// the first resume only claims the run: it now shows as running
		if _, err := (Engine{Exec: &fakeExec{}, Store: st, Fix: true}).claim(fixed, prev); err != nil {
			t.Fatal(err)
		}
		run, err := Engine{Exec: &fakeExec{}, Store: st, Fix: true}.Resume(context.Background(), fixed, prev)
		if err == nil || !strings.Contains(err.Error(), "cannot be resumed") || run.ID != "" {
			t.Errorf("run = %+v err = %v", run, err)
		}
	})
	t.Run("run without step fingerprints", func(t *testing.T) {
		prev := failedAt(t, fixOld, "broken")
		prev.StepDefs = nil
		run, err := Engine{Exec: &fakeExec{}, Store: storeOf(prev), Fix: true}.Resume(context.Background(), wf(t, fixOld), prev)
		if err == nil || !strings.Contains(err.Error(), "fingerprints") || run.ID != "" {
			t.Errorf("run = %+v err = %v", run, err)
		}
	})
}
