package executor

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExec(t *testing.T) {
	sh := Shell{Dir: t.TempDir()}
	ctx := context.Background()

	out, err := sh.Exec(ctx, "echo hi", "", nil)
	if err != nil || out != "hi\n" {
		t.Errorf("echo: %q %v", out, err)
	}
	out, _ = sh.Exec(ctx, "cat", "from stdin", nil)
	if out != "from stdin" {
		t.Errorf("stdin: %q", out)
	}
	out, _ = sh.Exec(ctx, "echo $FOO", "", []string{"FOO=bar"})
	if out != "bar\n" {
		t.Errorf("env: %q", out)
	}
	out, err = sh.Exec(ctx, "echo oops >&2; exit 3", "", nil)
	if err == nil || !strings.Contains(out, "oops") {
		t.Errorf("failure: %q %v", out, err)
	}
	if _, err = sh.Exec(ctx, "definitely-not-a-command-xyz", "", nil); err == nil {
		t.Error("missing command should fail")
	}
}

func TestExecCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := (Shell{}).Exec(ctx, "sleep 5", "", nil); err == nil {
		t.Error("expected cancel error")
	}
	if time.Since(start) > 3*time.Second {
		t.Error("cancel did not stop the command")
	}
}

type chunkLog struct {
	mu     sync.Mutex
	chunks []string
	times  []time.Time
}

func (c *chunkLog) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.chunks = append(c.chunks, string(p))
	c.times = append(c.times, time.Now())
	return len(p), nil
}

func TestExecStreamDeliversWhileRunning(t *testing.T) {
	var log chunkLog
	start := time.Now()
	out, err := Shell{Dir: t.TempDir()}.ExecStream(context.Background(), "echo a; echo b >&2; sleep 0.3; echo c", "", nil, &log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a\n") || !strings.Contains(out, "b\n") || !strings.HasSuffix(out, "c\n") {
		t.Errorf("output = %q", out)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if strings.Join(log.chunks, "") != out {
		t.Errorf("streamed %q, returned %q", log.chunks, out)
	}
	if len(log.times) < 2 || log.times[0].Sub(start) > 250*time.Millisecond {
		t.Errorf("first chunk was not delivered before the command ended: %v", log.times)
	}
}

func TestNoWritesAfterExecStreamReturns(t *testing.T) {
	old := waitDelay
	waitDelay = 100 * time.Millisecond
	defer func() { waitDelay = old }()

	var log chunkLog
	// the background child keeps the pipes open and writes after sh has exited
	out, _ := Shell{Dir: t.TempDir()}.ExecStream(context.Background(), "echo a; (sleep 0.6; echo late) &", "", nil, &log)
	log.mu.Lock()
	before := strings.Join(log.chunks, "")
	log.mu.Unlock()
	time.Sleep(900 * time.Millisecond)
	log.mu.Lock()
	defer log.mu.Unlock()
	if got := strings.Join(log.chunks, ""); got != before || strings.Contains(got, "late") {
		t.Errorf("writer was called after return: before %q after %q", before, got)
	}
	if strings.Contains(out, "late") {
		t.Errorf("out = %q", out)
	}
}
