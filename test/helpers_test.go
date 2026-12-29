package test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/app"
	"github.com/ChristophBe/blueprint/internal/store"
)

// must fails the test when setting it up failed.
func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// lockedBuffer is a bytes.Buffer that a running process and the test may use at the same time.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// bgRun is a blueprint process that keeps running while the test talks to it.
type bgRun struct {
	cmd    *exec.Cmd
	stdout lockedBuffer
	stderr lockedBuffer
	done   chan struct{}
	code   int
}

// startBg starts the binary in dir and returns at once. The process is killed when the test ends.
func startBg(t *testing.T, bin, dir string, args ...string) *bgRun {
	t.Helper()
	b := &bgRun{done: make(chan struct{})}
	b.cmd = exec.Command(bin, args...)
	b.cmd.Dir = dir
	b.cmd.Stdout, b.cmd.Stderr = &b.stdout, &b.stderr
	must(t, b.cmd.Start())
	go func() {
		err := b.cmd.Wait()
		if ee, ok := err.(*exec.ExitError); ok {
			b.code = ee.ExitCode()
		}
		close(b.done)
	}()
	t.Cleanup(func() {
		select {
		case <-b.done:
		default:
			_ = b.cmd.Process.Kill()
			<-b.done
		}
	})
	return b
}

// wait returns the exit code once the process ended, or fails the test after the timeout.
func (b *bgRun) wait(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case <-b.done:
		return b.code
	case <-time.After(timeout):
		t.Fatalf("blueprint did not end within %s\nstdout: %s\nstderr: %s", timeout, b.stdout.String(), b.stderr.String())
		return -1
	}
}

// waitFor polls cond until it is true; a fixed sleep is never the assertion.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pendingGates lists the steps that wait for a human answer (`blueprint pending --json`).
func pendingGates(t *testing.T, bin, dir string) []app.Pending {
	t.Helper()
	code, out, errOut := exec1(t, bin, dir, "pending", "--json")
	if code != 0 {
		t.Fatalf("pending: code %d: %s", code, errOut)
	}
	var ps []app.Pending
	must(t, json.Unmarshal([]byte(out), &ps))
	return ps
}

// waitForGate waits until a gate of the step shows up in `pending` and returns it.
func waitForGate(t *testing.T, bin, dir, step string) app.Pending {
	t.Helper()
	var got app.Pending
	waitFor(t, 20*time.Second, "a gate at step "+step, func() bool {
		for _, p := range pendingGates(t, bin, dir) {
			if p.Step == step {
				got = p
				return true
			}
		}
		return false
	})
	return got
}

// readRun loads a stored run by id from its run.json.
func readRun(t *testing.T, dir, id string) store.Run {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ".blueprint", "runs", id, "run.json"))
	must(t, err)
	var r store.Run
	must(t, json.Unmarshal(b, &r))
	return r
}

// runFile is the path of a file in the directory of a stored run.
func runFile(dir, id, name string) string {
	return filepath.Join(dir, ".blueprint", "runs", id, name)
}
