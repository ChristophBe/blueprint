package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// A step with allow_failure that the cancellation cut off did not finish: the
// run stops, and a resume runs the step again.
func TestKilledAllowFailureStepIsRunAgainOnResume(t *testing.T) {
	tests := []struct {
		name     string
		yaml     string
		want     string // commands of the resume
		stepWant []string
	}{
		{"last step", `
name: w
steps:
  - {id: a, run: one}
  - {id: b, run: two, allow_failure: true}
`, "two", []string{store.Success, store.Pending}},
		{"step in the middle", `
name: w
steps:
  - {id: a, run: one}
  - {id: b, run: two, allow_failure: true}
  - {id: c, run: three}
`, "two,three", []string{store.Success, store.Pending, store.Pending}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev, _ := runStopping(t, &memStore{}, tt.yaml, "two")
			for i, want := range tt.stepWant {
				if got := prev.Steps[i].Status; got != want {
					t.Errorf("step %s = %s, want %s", prev.Steps[i].ID, got, want)
				}
			}
			ex := &scriptExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev)}.Resume(context.Background(), wf(t, tt.yaml), prev)
			if err != nil || run.Status != store.Success {
				t.Fatalf("run = %+v err = %v", run, err)
			}
			if got := strings.Join(cmds(ex), ","); got != tt.want {
				t.Errorf("calls = %s, want %s", got, tt.want)
			}
		})
	}
}

// An edit to anything the steps depend on is a changed workflow, not only an
// edit to the steps.
func TestResumeRefusedWhenTheDefinitionChanged(t *testing.T) {
	const base = `
name: w
agent: first
run_name: 'job {{.params.p}}'
params: {p: {default: "1"}}
vars: {k: v}
steps:
  - {id: a, run: one}
  - {id: b, run: two}
`
	prev, _ := runStopping(t, &memStore{}, base, "two")
	tests := []struct{ name, from, to string }{
		{"var default", "{k: v}", "{k: other}"},
		{"param default", `default: "1"`, `default: "2"`},
		{"run name", "'job {{", "'task {{"},
		{"agent", "first", "second"},
		{"step", "run: one", "run: uno"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed := strings.Replace(base, tt.from, tt.to, 1)
			if changed == base {
				t.Fatal("the edit changed nothing")
			}
			ex := &scriptExec{}
			run, err := Engine{Exec: ex, Store: storeOf(prev)}.Resume(context.Background(), wf(t, changed), prev)
			if err == nil || !strings.Contains(err.Error(), "changed") || run.ID != "" || len(ex.calls) != 0 {
				t.Errorf("run = %+v err = %v calls = %v", run, err, ex.calls)
			}
		})
	}
}

// The claim covers the check and the save only: a resume that runs for long
// must not keep it, or it would count as abandoned after the lock expiry.
func TestResumeReleasesTheClaimBeforeTheRunStarts(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, resumeFlow, "two")
	st := storeOf(prev)
	held := -1
	ex := &scriptExec{ctxFn: func(context.Context, call) (string, error) {
		held = len(st.locked)
		return "", nil
	}}
	run, err := Engine{Exec: ex, Store: st}.Resume(context.Background(), wf(t, resumeFlow), prev)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if held != 0 {
		t.Errorf("claims held while the run executes = %d, want 0", held)
	}
}

// Store errors of a resume say which run they are about and stay inspectable.
func TestResumeWrapsStoreErrors(t *testing.T) {
	prev, _ := runStopping(t, &memStore{}, resumeFlow, "two")
	claimed := storeOf(prev)
	if _, err := claimed.Lock(prev.ID); err != nil {
		t.Fatal(err)
	}
	saveFails := storeOf(prev)
	saveFails.failOn = 2 // the claim's save (the store holds one run already)
	tests := []struct {
		name string
		st   *memStore
		id   string
		want error
	}{
		{"unknown run", storeOf(prev), "nope", store.ErrNotFound},
		{"claim held", claimed, prev.ID, nil},
		{"save fails", saveFails, prev.ID, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := prev
			p.ID = tt.id
			_, err := Engine{Exec: &scriptExec{}, Store: tt.st}.Resume(context.Background(), wf(t, resumeFlow), p)
			if err == nil || !strings.Contains(err.Error(), "resume run "+tt.id) {
				t.Fatalf("err = %v, want it to name the run", err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v inside", err, tt.want)
			}
			if errors.Unwrap(err) == nil {
				t.Errorf("err = %v does not wrap its cause", err)
			}
		})
	}
}

// Only an error made of kills stops a run; a real failure next to a kill (a
// failed set of a killed step, say) is a failure whose defers must run.
func TestIsKill(t *testing.T) {
	killed := exec.Command("sh", "-c", "kill -9 $$").Run()
	real := errors.New("real")
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"canceled", context.Canceled, true},
		{"wrapped canceled", fmt.Errorf("step: %w", context.Canceled), true},
		{"killed process", killed, true},
		{"real error", real, false},
		{"deadline", context.DeadlineExceeded, false},
		{"kills only", errors.Join(context.Canceled, killed), true},
		{"kill and real", errors.Join(context.Canceled, real), false},
		{"real and kill", errors.Join(real, killed), false},
		{"wrapped kill and real", &stepError{ID: "s", Err: errors.Join(context.Canceled, real)}, false},
		{"wrapped kills", &stepError{ID: "s", Err: errors.Join(context.Canceled, killed)}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isKill(tt.err); got != tt.want {
				t.Errorf("isKill(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// definition covers the fields a resume depends on; the test pins that a marshal
// failure is reported instead of hashing nothing.
func TestDefinitionDiffersPerField(t *testing.T) {
	a, err := definition(wf(t, "name: w\nvars: {k: v}\nsteps:\n  - {id: a, run: one}"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := definition(wf(t, "name: w\nvars: {k: w}\nsteps:\n  - {id: a, run: one}"))
	if err != nil {
		t.Fatal(err)
	}
	if a == "" || a == b {
		t.Errorf("fingerprints %q and %q must differ", a, b)
	}
}
