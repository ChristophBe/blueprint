package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/executor"
	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

// cmds lists the executed commands in order.
func cmds(ex *scriptExec) []string {
	var out []string
	calls, _ := ex.snapshot()
	for _, c := range calls {
		out = append(out, c.command)
	}
	return out
}

// failing returns an executor that fails every command containing substr.
func failing(substr string) *scriptExec {
	return &scriptExec{fn: func(c call, _ int) (string, error) {
		if strings.Contains(c.command, substr) {
			return "", errors.New("boom")
		}
		return "", nil
	}}
}

func hasEnv(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

// predStore fails every save for which fail returns true.
type predStore struct {
	memStore
	fail func(store.Run) bool
}

func (p *predStore) Save(r store.Run) error {
	_ = p.memStore.Save(r)
	if p.fail(r) {
		return errors.New("disk full")
	}
	return nil
}

func (p *predStore) SaveOwned(r store.Run, _ string) error { return p.Save(r) }

const deferFlow = `
name: w
steps:
  - id: d1
    defer: {steps: [{id: c1, run: cleanup1}]}
  - id: d2
    defer: {steps: [{id: c2, run: cleanup2}]}
  - id: a
    run: work
  - id: d3
    defer: {steps: [{id: c3, run: cleanup3}]}
`

// --- ordering, scopes and results -------------------------------------------

func TestDeferRunsLIFOOnSuccess(t *testing.T) {
	ex := failing("never")
	run, err := runWith(t, ex, deferFlow, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3,cleanup2,cleanup1" {
		t.Errorf("order = %s", got)
	}
}

func TestDeferRunsAfterFailureAndSkipsUnreached(t *testing.T) {
	ex := failing("work")
	run, err := runWith(t, ex, deferFlow, nil)
	if err == nil || !strings.Contains(err.Error(), `step "a" failed`) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup2,cleanup1" {
		t.Errorf("order = %s", got)
	}
	if run.Steps[0].Status != store.Success || run.Steps[3].Status != store.Skipped {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

// A stopped run keeps its defers pending: they would remove what a resume needs.
func TestStopSkipsDefers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if c.command == "work" {
			cancel()
		}
		return "", nil
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}\n  - {id: b, run: more}")
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work" {
		t.Errorf("cmds = %s, the defer must not run", got)
	}
	if run.Steps[0].Status != store.Pending || run.Steps[0].Deferred[0].Status != store.Pending {
		t.Errorf("defer = %+v, want it left pending", run.Steps[0])
	}
}

// A failed run still runs its defers detached from the cancellation.
func TestDeferRunsAfterFailureDuringCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var deferCtxErr error
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if c.command == "work" {
			cancel()
			return "", errors.New("boom")
		}
		deferCtxErr = ctx.Err() // the deferred "cleanup": it must not see the cancellation
		return "", nil
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}")
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup" || deferCtxErr != nil {
		t.Errorf("cmds = %s ctxErr = %v", got, deferCtxErr)
	}
}

func TestDeferInLoopRunsEachIteration(t *testing.T) {
	y := `
name: w
steps:
  - id: l
    loop:
      max: 3
      steps:
        - {id: d, defer: {steps: [{id: c, run: "cleanup {{.loop.index}}"}]}}
        - {id: a, run: "work {{.loop.index}}"}
`
	ex := failing("never")
	run, err := runWith(t, ex, y, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work 1,cleanup 1,work 2,cleanup 2,work 3,cleanup 3" {
		t.Errorf("order = %s", got)
	}
	ex = failing("work 2")
	run, err = runWith(t, ex, y, nil)
	if err == nil || strings.Join(cmds(ex), ",") != "work 1,cleanup 1,work 2,cleanup 2" {
		t.Fatalf("failure: err = %v cmds = %v", err, cmds(ex))
	}
	if run.Steps[0].Iterations[1].Steps[0].Deferred[0].Status != store.Success {
		t.Errorf("deferred result = %+v", run.Steps[0].Iterations[1].Steps[0])
	}
}

func TestDeferResultsPersistedAndNotified(t *testing.T) {
	ms := &memStore{}
	var updates []store.Run
	e := Engine{Exec: failing("never"), Store: ms, OnUpdate: func(r store.Run) { updates = append(updates, r) }}
	if _, err := e.Run(context.Background(), wf(t, deferFlow), nil); err != nil {
		t.Fatal(err)
	}
	last := ms.saves[len(ms.saves)-1]
	if last.Steps[0].Deferred[0].Status != store.Success || last.Steps[0].Status != store.Success || len(updates) != len(ms.saves) {
		t.Errorf("last = %+v updates = %d saves = %d", last.Steps, len(updates), len(ms.saves))
	}
	sawPending := false
	for _, u := range ms.saves {
		if u.Steps[0].Status == store.Pending && len(u.Steps[0].Deferred) == 1 {
			sawPending = true
		}
	}
	if !sawPending {
		t.Errorf("registered defer never observed as pending")
	}
}

func TestFailedDeferStepSkipsRestOfItsBody(t *testing.T) {
	ex := failing("first")
	y := "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c1, run: first}, {id: c2, run: second}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,first" {
		t.Errorf("cmds = %s", got)
	}
	body := run.Steps[0].Deferred
	if body[0].Status != store.Failed || body[1].Status != store.Skipped {
		t.Errorf("body = %+v", body)
	}
}

func TestLoopInsideDeferBody(t *testing.T) {
	y := `
name: w
steps:
  - id: d
    defer:
      steps:
        - id: l
          loop:
            max: 2
            steps:
              - {id: c, run: "c {{.loop.index}} {{.run.status}}"}
  - {id: a, run: work}
`
	ex := failing("never")
	if _, err := runWith(t, ex, y, nil); err != nil || strings.Join(cmds(ex), ",") != "work,c 1 success,c 2 success" {
		t.Fatalf("err = %v cmds = %v", err, cmds(ex))
	}
	ex = failing("work")
	if _, err := runWith(t, ex, y, nil); err == nil || strings.Join(cmds(ex), ",") != "work,c 1 failed,c 2 failed" {
		t.Fatalf("err = %v cmds = %v", err, cmds(ex))
	}
}

func TestDirOnInnerDeferStep(t *testing.T) {
	ex := failing("never")
	y := "name: w\nparams: {d: {default: /tmp/x y}}\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: cleanup, dir: '{{.params.d}}'}]}}\n  - {id: a, run: work}"
	if _, err := runWith(t, ex, y, map[string]string{"d": "/tmp/x y"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cd '/tmp/x y' && cleanup" {
		t.Errorf("cmds = %s", got)
	}
}

// --- run outcome inside defers (.run.status, .run.error, env) ---------------

func TestDeferSeesRunStatusAndError(t *testing.T) {
	y := `
name: w
steps:
  - id: d
    defer:
      steps:
        - {id: ok, run: "ok {{.run.status}}", when: '{{eq .run.status "success"}}'}
        - {id: bad, prompt: "bad {{.run.status}} {{.run.error}}", when: '{{eq .run.status "failed"}}'}
  - {id: a, run: work}
`
	ex := failing("never")
	if _, err := runWith(t, ex, y, nil); err != nil || strings.Join(cmds(ex), ",") != "work,ok success" {
		t.Fatalf("success: err = %v cmds = %v", err, cmds(ex))
	}
	ex = failing("work")
	_, err := runWith(t, ex, y, nil)
	got := ex.calls
	if err == nil || len(got) != 2 || !strings.HasPrefix(got[1].stdin, "bad failed step") || !strings.Contains(got[1].stdin, "boom") {
		t.Fatalf("failure: err = %v calls = %v", err, got)
	}
}

func TestRunStatusIsRunningOutsideDefer(t *testing.T) {
	ex := failing("never")
	run, err := runWith(t, ex, "name: w\nsteps: [{id: a, run: 'echo [{{.run.status}}][{{.run.error}}]'}]", nil)
	if err != nil || run.Status != store.Success || strings.Join(cmds(ex), ",") != "echo [running][]" {
		t.Fatalf("run = %+v err = %v cmds = %v", run, err, cmds(ex))
	}
}

func TestPromptInDeferGetsRunEnv(t *testing.T) {
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "work" {
			return "", errors.New("boom")
		}
		return "", nil
	}}
	y := "name: w\nagent: myagent\nsteps:\n  - {id: d, defer: {steps: [{id: p, prompt: 'report {{.run.status}}'}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || len(ex.calls) != 2 {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
	if ex.calls[1].command != "myagent" || ex.calls[1].stdin != "report failed" {
		t.Errorf("call = %+v", ex.calls[1])
	}
	env := ex.envs[1]
	if !hasEnv(env, "BLUEPRINT_RUN_STATUS=failed") || !hasEnv(env, "BLUEPRINT_RUN_ERROR="+run.Error) || !hasEnv(env, "BLUEPRINT_RUN_ID="+run.ID) {
		t.Errorf("env = %v", env)
	}
	if hasEnv(ex.envs[0], "BLUEPRINT_RUN_STATUS=failed") || len(ex.envs[0]) != 2 {
		t.Errorf("outside a defer the outcome must not be set: %v", ex.envs[0])
	}
}

func TestDeferOutcomeIsShellSafeWithRealShell(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OUT", filepath.Join(dir, "out"))
	y := `
name: w
steps:
  - id: d
    defer:
      steps:
        - id: notify
          run: 'printf "%s|%s" "$BLUEPRINT_RUN_STATUS" "$BLUEPRINT_RUN_ERROR" > "$OUT"'
  - id: a
    run: 'test -z "${BLUEPRINT_RUN_STATUS+x}" && exit 3'
`
	run, err := Engine{Exec: executor.Shell{}, Store: &memStore{}}.Run(context.Background(), wf(t, y), nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	got, rerr := os.ReadFile(filepath.Join(dir, "out"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	want := "failed|" + run.Error
	if string(got) != want || !strings.Contains(want, `step "a" failed`) {
		t.Errorf("defer saw %q, want %q", got, want)
	}
}

func TestLoopIterationDeferSeesOnlyIterationOutcome(t *testing.T) {
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "later" {
			return "", errors.New("boom")
		}
		return "", nil
	}}
	y := `
name: w
steps:
  - id: l
    loop:
      max: 1
      steps:
        - {id: d, defer: {steps: [{id: n, run: "notify {{.run.status}}"}]}}
        - {id: a, run: work}
  - {id: b, run: later}
`
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, y), nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	// the iteration succeeded, so its defer sees success although the run fails afterwards
	if got := strings.Join(cmds(ex), ","); got != "work,notify success,later" {
		t.Errorf("cmds = %s", got)
	}
}

func TestRunErrorSeenByDeferIsTruncated(t *testing.T) {
	huge := strings.Repeat("é", 100_000) // 200KB, multi-byte on purpose
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "work" {
			return "", errors.New(huge)
		}
		return "", nil
	}}
	y := "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: p, prompt: 'x {{.run.error}}'}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || len(run.Error) < len(huge) {
		t.Fatalf("the stored run keeps the full error: len = %d err = %v", len(run.Error), err)
	}
	var got string
	for _, kv := range ex.envs[1] {
		if v, ok := strings.CutPrefix(kv, "BLUEPRINT_RUN_ERROR="); ok {
			got = v
		}
	}
	if got == "" || len(got) > maxRunErrorLen || !strings.HasSuffix(got, "[truncated]") || !strings.HasPrefix(got, `step "a" failed: é`) {
		t.Errorf("env error len = %d, tail %q", len(got), got[max(0, len(got)-30):])
	}
	if !strings.Contains(ex.calls[1].stdin, "[truncated]") || len(ex.calls[1].stdin) > maxRunErrorLen+10 {
		t.Errorf("template error not truncated: len = %d", len(ex.calls[1].stdin))
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("short", 100); got != "short" {
		t.Errorf("got %q", got)
	}
	got := truncate(strings.Repeat("é", 50), 40) // cut would land mid-rune
	if len(got) > 40 || !strings.HasSuffix(got, "[truncated]") || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("got %q (%d bytes)", got, len(got))
	}
}

// --- errors -----------------------------------------------------------------

func TestFailingDeferFailsRunButOthersContinue(t *testing.T) {
	ex := failing("cleanup2")
	run, err := runWith(t, ex, deferFlow, nil)
	if err == nil || !strings.Contains(err.Error(), `step "d2" failed`) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3,cleanup2,cleanup1" {
		t.Errorf("order = %s", got)
	}
	if run.Steps[1].Status != store.Failed || run.Steps[0].Status != store.Success {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

func TestFailingDeferKeepsOriginalError(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", errors.New("boom") }}
	run, err := runWith(t, ex, deferFlow, nil)
	if err == nil || !strings.HasPrefix(run.Error, `step "a" failed: boom`+"\n") || !strings.Contains(run.Error, `step "d1" failed`) || err.Error() != run.Error {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestDeferAllowFailure(t *testing.T) {
	ex := failing("cleanup")
	y := "name: w\nsteps:\n  - {id: d, allow_failure: true, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err != nil || run.Status != store.Success || run.Steps[0].Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestAllowFailureDeferKeepsOriginalErrorExactly(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", errors.New("boom") }}
	y := "name: w\nsteps:\n  - {id: d, allow_failure: true, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || err.Error() != `step "a" failed: boom` || run.Error != `step "a" failed: boom` || run.Steps[0].Status != store.Failed {
		t.Errorf("run = %+v err = %v", run, err)
	}
}

func TestJoinedErrorFormat(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", errors.New("boom") }}
	run, err := runWith(t, ex, deferFlow, nil)
	want := strings.Join([]string{
		`step "a" failed: boom`,
		`step "d2" failed: step "c2" failed: boom`, // d3 was never reached
		`step "d1" failed: step "c1" failed: boom`,
	}, "\n")
	if err == nil || err.Error() != want || run.Error != want {
		t.Errorf("err = %v\nrun.Error = %q\nwant %q", err, run.Error, want)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup2,cleanup1" {
		t.Errorf("all registered defers must run, got %s", got)
	}
}

func TestTwoFailingDefersOnSuccessfulRun(t *testing.T) {
	ex := failing("cleanup")
	run, err := runWith(t, ex, deferFlow, nil)
	want := `step "d3" failed: step "c3" failed: boom` + "\n" +
		`step "d2" failed: step "c2" failed: boom` + "\n" +
		`step "d1" failed: step "c1" failed: boom`
	if err == nil || run.Error != want || run.Status != store.Failed {
		t.Errorf("run = %+v err = %v", run, err)
	}
}

func TestCancelledLoopIterationStillUnwindsAndErrorIsFlat(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		switch c.command {
		case "work 1":
			cancel()
		case "cleanup 1":
			return "", errors.New("boom")
		}
		return "", nil
	}}
	y := `
name: w
steps:
  - id: l
    loop:
      max: 3
      steps:
        - {id: d, defer: {steps: [{id: c, run: "cleanup {{.loop.index}}"}]}}
        - {id: a, run: "work {{.loop.index}}"}
        - {id: b, run: "more {{.loop.index}}"}
`
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, wf(t, y), nil)
	if got := strings.Join(cmds(ex), ","); got != "work 1,cleanup 1" {
		t.Errorf("cmds = %s", got)
	}
	want := "step \"l\" failed: context canceled\nstep \"d\" failed: step \"c\" failed: boom"
	if err == nil || err.Error() != want || run.Error != want || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want %q", err, want)
	}
	if run.Steps[0].Iterations[0].Steps[0].Status != store.Failed {
		t.Errorf("iteration defer = %+v", run.Steps[0].Iterations[0].Steps[0])
	}
}

const loopDeferFlow = `
name: w
steps:
  - id: l
    allow_failure: %s
    loop:
      max: 3
      until: '{{ge .loop.index 2}}'
      steps:
        - {id: d, allow_failure: %s, defer: {steps: [{id: c, run: "cleanup {{.loop.index}}"}]}}
        - {id: a, run: "work {{.loop.index}}"}
  - {id: after, run: after}
`

func TestFailingDeferInLoopIteration(t *testing.T) {
	tests := []struct {
		name, loopAllow, deferAllow string
		wantCmds                    string
		wantErr                     bool
	}{
		{"fails the loop and run", "false", "false", "work 1,cleanup 1", true},
		{"allow_failure on loop continues after it", "true", "false", "work 1,cleanup 1,after", false},
		{"allow_failure on defer keeps looping until", "false", "true", "work 1,cleanup 1,work 2,cleanup 2,after", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := failing("cleanup")
			y := strings.Replace(strings.Replace(loopDeferFlow, "%s", tt.loopAllow, 1), "%s", tt.deferAllow, 1)
			run, err := runWith(t, ex, y, nil)
			if (err != nil) != tt.wantErr || strings.Join(cmds(ex), ",") != tt.wantCmds {
				t.Fatalf("err = %v cmds = %v", err, cmds(ex))
			}
			if tt.wantErr && !strings.Contains(run.Error, `step "d" failed`) {
				t.Errorf("run.Error = %q", run.Error)
			}
			if got := run.Steps[0].Iterations[0].Steps[0].Status; got != store.Failed {
				t.Errorf("iteration 1 defer status = %s", got)
			}
		})
	}
}

// --- store errors -----------------------------------------------------------

func TestStoreErrorDuringRunSkipsDefers(t *testing.T) {
	ps := &predStore{fail: func(r store.Run) bool { return r.Steps[2].Status == store.Running }}
	ex := failing("never")
	run, err := Engine{Exec: ex, Store: ps}.Run(context.Background(), wf(t, deferFlow), nil)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if len(ex.calls) != 0 {
		t.Errorf("defers must not run after a store error: %v", cmds(ex))
	}
	for _, i := range []int{0, 1, 3} {
		if run.Steps[i].Status != store.Skipped {
			t.Errorf("step %d status = %s, want skipped (registered defers that never ran too)", i, run.Steps[i].Status)
		}
	}
}

func TestStoreErrorDuringUnwindStopsRemainingDefers(t *testing.T) {
	// fail the save that marks the second defer (d2) as running
	ps := &predStore{fail: func(r store.Run) bool { return r.Steps[1].Status == store.Running }}
	ex := failing("never")
	run, err := Engine{Exec: ex, Store: ps}.Run(context.Background(), wf(t, deferFlow), nil)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3" {
		t.Errorf("cmds = %s", got)
	}
	if run.Steps[2].Status != store.Success || run.Steps[3].Status != store.Success || run.Steps[0].Status != store.Skipped {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

func TestStoreErrorDuringUnwindKeepsOriginalError(t *testing.T) {
	// step a fails, then saving d2 as running fails: both errors must be reported
	ps := &predStore{fail: func(r store.Run) bool { return r.Steps[1].Status == store.Running }}
	_, err := Engine{Exec: failing("work"), Store: ps}.Run(context.Background(), wf(t, deferFlow), nil)
	if err == nil || !strings.Contains(err.Error(), `step "a" failed: boom`) || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
}

func TestStoreErrorWhileDeferBodyRunsMarksDefer(t *testing.T) {
	// fail the save made while the body step of d2 is running
	ps := &predStore{fail: func(r store.Run) bool {
		return len(r.Steps[1].Deferred) > 0 && r.Steps[1].Deferred[0].Status == store.Running
	}}
	ex := failing("never")
	run, err := Engine{Exec: ex, Store: ps}.Run(context.Background(), wf(t, deferFlow), nil)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3" {
		t.Errorf("cmds = %s", got)
	}
	if run.Steps[1].Status != store.Failed || run.Steps[1].Error == "" {
		t.Errorf("d2 must not stay running: %+v", run.Steps[1])
	}
	if run.Steps[0].Status != store.Skipped || run.Steps[2].Status != store.Success || run.Steps[3].Status != store.Success {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

// --- timeouts and abort -----------------------------------------------------

func TestDeferTimeoutIsPerDeferAndReported(t *testing.T) {
	var laterCtxErr error
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		switch c.command {
		case "cleanup3": // hangs until its own timeout
			<-ctx.Done()
			return "", ctx.Err()
		case "cleanup2":
			laterCtxErr = ctx.Err()
		}
		return "", nil
	}}
	e := Engine{Exec: ex, Store: &memStore{}, DeferTimeout: 30 * time.Millisecond}
	run, err := e.Run(context.Background(), wf(t, deferFlow), nil)
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup3,cleanup2,cleanup1" || laterCtxErr != nil {
		t.Errorf("cmds = %s later ctx err = %v", got, laterCtxErr)
	}
	if err == nil || !strings.Contains(err.Error(), `step "d3" failed`) || !errors.Is(err, context.DeadlineExceeded) || run.Status != store.Failed {
		t.Errorf("run = %+v err = %v", run, err)
	}
	if run.Steps[3].Status != store.Failed || run.Steps[1].Status != store.Success || run.Steps[0].Status != store.Success {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

func TestDeferTimeoutField(t *testing.T) {
	ex := &scriptExec{ctxFn: func(ctx context.Context, _ call) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {timeout: 20ms, steps: [{id: c, run: hang}]}}")
	// the engine default would be an hour; the field wins
	run, err := Engine{Exec: ex, Store: &memStore{}, DeferTimeout: time.Hour}.Run(context.Background(), w, nil)
	if !errors.Is(err, context.DeadlineExceeded) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

func TestDefaultDeferTimeout(t *testing.T) {
	var left time.Duration
	ex := &scriptExec{ctxFn: func(ctx context.Context, _ call) (string, error) {
		dl, ok := ctx.Deadline()
		if !ok {
			return "", errors.New("no deadline")
		}
		left = time.Until(dl)
		return "", nil
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: x}]}}")
	if _, err := (Engine{Exec: ex, Store: &memStore{}}).Run(context.Background(), w, nil); err != nil {
		t.Fatal(err)
	}
	if left <= 9*time.Minute || left > defaultDeferTimeout {
		t.Errorf("deadline in %v, want about %v", left, defaultDeferTimeout)
	}
}

// A timeout that did not go through workflow.Parse must fail the defer, not
// silently fall back to the default.
func TestInvalidDeferTimeoutFailsTheDefer(t *testing.T) {
	for _, timeout := range []string{"soon", "-5s", "0s"} {
		t.Run(timeout, func(t *testing.T) {
			w := workflow.Workflow{Name: "w", Steps: []workflow.Step{
				{ID: "d", Defer: &workflow.Defer{Timeout: timeout, Steps: []workflow.Step{{ID: "c", Run: "cleanup"}}}},
			}}
			ex := failing("never")
			run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), w, nil)
			if err == nil || !strings.Contains(err.Error(), "positive duration") || run.Status != store.Failed {
				t.Fatalf("run = %+v err = %v", run, err)
			}
			if len(ex.calls) != 0 {
				t.Errorf("the body must not run: %v", cmds(ex))
			}
		})
	}
}

func TestSecondInterruptAbortsHungDefer(t *testing.T) {
	abort, abortNow := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancel(WithAbort(context.Background(), abort))
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if c.command == "work" {
			cancel() // first ctrl+c
			// a failing step: after a plain cancel the run is stopped and runs no defers
			return "", errors.New("boom")
		}
		go func() { time.Sleep(20 * time.Millisecond); abortNow() }() // second ctrl+c
		<-ctx.Done()
		return "", ctx.Err()
	}}
	w := wf(t, "name: w\nsteps:\n  - {id: d, defer: {steps: [{id: c, run: hang}]}}\n  - {id: a, run: work}")
	done := make(chan error, 1)
	go func() { _, err := Engine{Exec: ex, Store: &memStore{}}.Run(ctx, w, nil); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), `step "d" failed`) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hung defer was not aborted")
	}
}

// The abort is not per block: once the second ctrl+c came, every remaining
// defer is cut short at once (and shown as failed with "context canceled").
func TestSecondInterruptAbortsAllRemainingDefers(t *testing.T) {
	abort, abortNow := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancel(WithAbort(context.Background(), abort))
	ex := &scriptExec{ctxFn: func(ctx context.Context, c call) (string, error) {
		if c.command == "work" {
			cancel() // first ctrl+c
			// a failing step: after a plain cancel the run is stopped and runs no defers
			return "", errors.New("boom")
		}
		go func() { time.Sleep(20 * time.Millisecond); abortNow() }() // second ctrl+c
		<-ctx.Done()
		return "", ctx.Err()
	}}
	var run store.Run
	var err error
	done := make(chan struct{})
	go func() { run, err = Engine{Exec: ex, Store: &memStore{}}.Run(ctx, wf(t, deferFlow), nil); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("defers were not aborted")
	}
	if got := strings.Join(cmds(ex), ","); got != "work,cleanup2" {
		t.Errorf("later defers must not start after the abort, cmds = %s", got)
	}
	if !errors.Is(err, context.Canceled) || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	for _, i := range []int{0, 1} { // d2 (aborted) and d1 (never started) end failed, none stays pending or running
		if run.Steps[i].Status != store.Failed || !strings.Contains(run.Steps[i].Error, "context canceled") {
			t.Errorf("step %d = %+v", i, run.Steps[i])
		}
	}
	if run.Steps[3].Status != store.Skipped { // d3 was never reached: the first ctrl+c cancelled the run
		t.Errorf("d3 = %+v", run.Steps[3])
	}
}
