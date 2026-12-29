package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/app"
)

func addWorkflow(t *testing.T, name, yaml string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(".blueprint", "workflows", name+".yaml"), []byte(yaml), 0o644))
}

func TestResumeErrors(t *testing.T) {
	project(t)
	_, out, _ := do("run", "ok", "-p", "who=a", "--json")
	if !strings.Contains(out, `"success"`) {
		t.Fatalf("run: %q", out)
	}
	_, runs, _ := do("runs")
	doneID := strings.Fields(runs)[0]
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{"no run id", []string{"resume"}, 2, "usage: blueprint resume"},
		{"extra arg", []string{"resume", "a", "b"}, 2, "usage: blueprint resume"},
		{"unknown flag", []string{"resume", "--nope", "a"}, 2, ""},
		{"unknown run", []string{"resume", "nope"}, 2, "not found"},
		{"finished run", []string{"resume", doneID}, 2, "cannot be resumed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, errOut := do(tt.args...)
			if code != tt.wantCode || !strings.Contains(errOut, tt.wantErr) {
				t.Errorf("code = %d stderr = %q", code, errOut)
			}
		})
	}
}

func TestResumeAFailedRun(t *testing.T) {
	project(t)
	addWorkflow(t, "flaky", "name: flaky\nsteps:\n  - {id: first, run: 'echo $$'}\n  - {id: second, run: 'cat ready'}")
	code, _, _ := do("run", "flaky")
	if code != 1 {
		t.Fatalf("run flaky: %d", code)
	}
	_, runs, _ := do("runs")
	id := strings.Fields(runs)[0]

	if code, out, errOut := do("resume", id, "-q"); code != 1 || !strings.Contains(out, "failed") {
		t.Errorf("resume while still broken: %d %q %q", code, out, errOut)
	}
	must(t, os.WriteFile("ready", []byte("fine"), 0o644))
	code, out, errOut := do("resume", "--json", id)
	if code != 0 || !strings.Contains(out, `"success"`) {
		t.Fatalf("resume: %d %q %q", code, out, errOut)
	}
	if _, second, _ := do("result", id, "second"); strings.TrimSpace(second) != "fine" {
		t.Errorf("second = %q", second)
	}
}

// An interrupt ends the run as stopped (exit code 1), and resume finishes it.
func TestInterruptStopsTheRunAndResumeContinues(t *testing.T) {
	project(t)
	// the step announces itself and waits to be interrupted; once `go` exists it finishes
	addWorkflow(t, "slow", "name: slow\nsteps:\n  - {id: first, run: 'echo before'}\n  - {id: wait, run: 'if [ -e go ]; then echo after; else touch started; sleep 30; fi'}")
	a := app.App{Dir: mustWd(t)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			if _, err := os.Stat("started"); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var out, errOut bytes.Buffer
	if code := cmdRun(ctx, a, []string{"slow", "-q"}, &out, &errOut); code != 1 {
		t.Fatalf("exit code = %d stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "stopped") {
		t.Fatalf("out = %q", out.String())
	}
	_, runs, _ := do("runs")
	fields := strings.Fields(runs)
	if len(fields) < 3 || fields[2] != "stopped" {
		t.Fatalf("runs = %q", runs)
	}
	id := fields[0]

	must(t, os.WriteFile("go", nil, 0o644))
	if code, out, errOut := do("resume", id); code != 0 || !strings.Contains(out, "success") {
		t.Fatalf("resume: %d %q %q", code, out, errOut)
	}
	if _, after, _ := do("result", id, "wait"); strings.TrimSpace(after) != "after" {
		t.Errorf("wait = %q", after)
	}
}

func mustWd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	must(t, err)
	return wd
}
