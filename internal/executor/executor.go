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

// Shell runs commands with `sh -c` in Dir (current dir if empty).
type Shell struct{ Dir string }

// Exec runs command with stdin and extra env, returning combined stdout+stderr.
// A non-zero exit is returned as an error together with the output.
func (s Shell) Exec(ctx context.Context, command, stdin string, env []string) (string, error) {
	return s.ExecStream(ctx, command, stdin, env, io.Discard)
}

// lockedWriter serializes writes, since stdout and stderr are copied by
// separate goroutines when the command's streams are not *os.File.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// ExecStream is Exec that also passes the combined output to w while the
// command runs. w is never called concurrently.
func (s Shell) ExecStream(ctx context.Context, command, stdin string, env []string, w io.Writer) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = s.Dir
	cmd.WaitDelay = 2 * time.Second // do not hang on orphaned children after cancel
	cmd.Env = append(cmd.Environ(), env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	lw := &lockedWriter{w: io.MultiWriter(&out, w)}
	cmd.Stdout, cmd.Stderr = lw, lw
	err := cmd.Run()
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if err != nil {
		return out.String(), fmt.Errorf("%w", err)
	}
	return out.String(), nil
}
