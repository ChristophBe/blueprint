package executor

import (
	"context"
	"strings"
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
