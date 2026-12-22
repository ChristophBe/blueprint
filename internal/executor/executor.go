// Package executor runs shell commands for workflow steps.
package executor

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Shell runs commands with `sh -c` in Dir (current dir if empty).
type Shell struct{ Dir string }

// Exec runs command with stdin and extra env, returning combined stdout+stderr.
// A non-zero exit is returned as an error together with the output.
func (s Shell) Exec(ctx context.Context, command, stdin string, env []string) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = s.Dir
	cmd.WaitDelay = 2 * time.Second // do not hang on orphaned children after cancel
	cmd.Env = append(cmd.Environ(), env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%w", err)
	}
	return out.String(), nil
}
