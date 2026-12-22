// Package executor runs shell commands for workflow steps.
package executor

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// waitDelay is how long to wait for I/O pipes held by orphaned children.
var waitDelay = 2 * time.Second

// Shell runs commands with `sh -c` in Dir (current dir if empty).
type Shell struct{ Dir string }

// Exec runs command with stdin and extra env, returning combined stdout+stderr.
// A non-zero exit is returned as an error together with the output.
func (s Shell) Exec(ctx context.Context, command, stdin string, env []string) (string, error) {
	return s.ExecStream(ctx, command, stdin, env, io.Discard)
}

// lockedWriter serializes writes, since stdout and stderr are copied by
// separate goroutines when the command's streams are not *os.File. After
// close, writes are discarded.
type lockedWriter struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return len(p), nil
	}
	return l.w.Write(p)
}

// ignoreErrors hides the errors of a writer: a failing observer must not make
// the copy of the command's output fail (SIGPIPE, truncated output).
type ignoreErrors struct{ w io.Writer }

func (i ignoreErrors) Write(p []byte) (int, error) {
	_, _ = i.w.Write(p)
	return len(p), nil
}

// ExecStream is Exec that also passes the combined output to w while the
// command runs. w is never called concurrently, and never after ExecStream
// has returned. Errors from w are ignored: the command runs on and the
// returned output is complete.
func (s Shell) ExecStream(ctx context.Context, command, stdin string, env []string, w io.Writer) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = s.Dir
	cmd.WaitDelay = waitDelay // do not hang on orphaned children after cancel
	cmd.Env = append(cmd.Environ(), env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	lw := &lockedWriter{w: io.MultiWriter(&out, ignoreErrors{w})}
	cmd.Stdout, cmd.Stderr = lw, lw
	err := cmd.Run()
	// Run can return while copy goroutines still run: after WaitDelay the pipes
	// are abandoned even if orphaned children keep them open, and those children
	// may still write. Taking the lock waits for a write in progress (so out is
	// not read mid-write); closing makes later writes no-ops, so neither out
	// nor w changes once we return.
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.closed = true
	if err != nil {
		return out.String(), fmt.Errorf("%w", err)
	}
	return out.String(), nil
}
