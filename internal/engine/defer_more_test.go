package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/executor"
	"github.com/ChristophBe/dev-flow/internal/store"
)

// predStore fails every save for which fail returns true.
type predStore struct {
	memStore
	fail func(store.Run) bool
}

func (p *predStore) Save(r store.Run) error {
	p.saves = append(p.saves, r)
	if p.fail(r) {
		return errors.New("disk full")
	}
	return nil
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
          run: 'printf "%s|%s" "$DEV_FLOW_RUN_STATUS" "$DEV_FLOW_RUN_ERROR" > "$OUT"'
  - id: a
    run: 'test -z "${DEV_FLOW_RUN_STATUS+x}" && exit 3'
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

func TestRunStatusIsRunningOutsideDefer(t *testing.T) {
	ex := failing("never")
	run, err := runWith(t, ex, "name: w\nsteps: [{id: a, run: 'echo [{{.run.status}}][{{.run.error}}]'}]", nil)
	if err != nil || run.Status != store.Success || strings.Join(cmds(ex), ",") != "echo [running][]" {
		t.Fatalf("run = %+v err = %v cmds = %v", run, err, cmds(ex))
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

func TestAllowFailureDeferKeepsOriginalErrorExactly(t *testing.T) {
	ex := &scriptExec{fn: func(call, int) (string, error) { return "", errors.New("boom") }}
	y := "name: w\nsteps:\n  - {id: d, allow_failure: true, defer: {steps: [{id: c, run: cleanup}]}}\n  - {id: a, run: work}"
	run, err := runWith(t, ex, y, nil)
	if err == nil || err.Error() != `step "a" failed: boom` || run.Error != `step "a" failed: boom` || run.Steps[0].Status != store.Failed {
		t.Errorf("run = %+v err = %v", run, err)
	}
}

func TestDeferTimeoutIsPerDeferAndReported(t *testing.T) {
	var laterCtxErr error
	ex := &execFunc{fn: func(ctx context.Context, c string) (string, error) {
		switch c {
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
	if got := strings.Join(ex.cmds, ","); got != "work,cleanup3,cleanup2,cleanup1" || laterCtxErr != nil {
		t.Errorf("cmds = %s later ctx err = %v", got, laterCtxErr)
	}
	if err == nil || !strings.Contains(err.Error(), `step "d3" failed`) || !errors.Is(err, context.DeadlineExceeded) || run.Status != store.Failed {
		t.Errorf("run = %+v err = %v", run, err)
	}
	if run.Steps[3].Status != store.Failed || run.Steps[1].Status != store.Success || run.Steps[0].Status != store.Success {
		t.Errorf("statuses = %+v", run.Steps)
	}
}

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
