package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
}

func (c *chunkLog) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.chunks = append(c.chunks, string(p))
	return len(p), nil
}

// gateWriter creates a file when the first chunk arrives. A command that waits
// for that file proves the chunk was delivered while it was still running,
// without any timing assumption (the test would hang, not flake, otherwise).
type gateWriter struct {
	chunkLog
	file string
	once sync.Once
}

func (g *gateWriter) Write(p []byte) (int, error) {
	g.once.Do(func() { _ = os.WriteFile(g.file, nil, 0o644) })
	return g.chunkLog.Write(p)
}

func TestExecStreamDeliversWhileRunning(t *testing.T) {
	dir := t.TempDir()
	log := &gateWriter{file: filepath.Join(dir, "go")}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := Shell{Dir: dir}.ExecStream(ctx, "echo a; echo b >&2; while [ ! -e go ]; do sleep 0.01; done; echo c", "", nil, log)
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
}

func TestNoWritesAfterExecStreamReturns(t *testing.T) {
	old := waitDelay
	waitDelay = 100 * time.Millisecond
	defer func() { waitDelay = old }()

	dir := t.TempDir()
	var log chunkLog
	// The background child keeps the pipes open and writes after sh has exited,
	// once the test lets it (go file) and says when it is done (done file).
	cmd := "trap '' PIPE; echo a; (while [ ! -e go ]; do sleep 0.01; done; echo late; touch done) &"
	out, _ := Shell{Dir: dir}.ExecStream(context.Background(), cmd, "", nil, &log)
	log.mu.Lock()
	before := strings.Join(log.chunks, "")
	log.mu.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "done")); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the background child never finished")
		}
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if got := strings.Join(log.chunks, ""); got != before || strings.Contains(got, "late") {
		t.Errorf("writer was called after return: before %q after %q", before, got)
	}
	if strings.Contains(out, "late") {
		t.Errorf("out = %q", out)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("consumer is gone") }

// A failing observer must neither abort the copy nor truncate the output.
func TestExecStreamIgnoresWriterErrors(t *testing.T) {
	out, err := Shell{Dir: t.TempDir()}.ExecStream(context.Background(), "echo one; echo two; seq 1 20000", "", nil, failingWriter{})
	if err != nil || !strings.HasPrefix(out, "one\ntwo\n1\n") || !strings.HasSuffix(out, "20000\n") {
		t.Errorf("err = %v, output has %d bytes", err, len(out))
	}
}

func TestExecStreamFailingCommandReturnsOutputAndError(t *testing.T) {
	var log chunkLog
	out, err := Shell{Dir: t.TempDir()}.ExecStream(context.Background(), "echo before; echo oops >&2; exit 3", "", nil, &log)
	if err == nil || !strings.Contains(out, "before\n") || !strings.Contains(out, "oops\n") {
		t.Errorf("out = %q err = %v", out, err)
	}
	if strings.Join(log.chunks, "") != out {
		t.Errorf("streamed %q, returned %q", log.chunks, out)
	}
}

func TestExecStreamCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var log chunkLog
	go func() { // cancel once the command has said something
		for {
			log.mu.Lock()
			n := len(log.chunks)
			log.mu.Unlock()
			if n > 0 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	out, err := Shell{Dir: t.TempDir()}.ExecStream(ctx, "echo started; sleep 30", "", nil, &log)
	if err == nil || !strings.HasPrefix(out, "started\n") {
		t.Errorf("out = %q err = %v", out, err)
	}
}
