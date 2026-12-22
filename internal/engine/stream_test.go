package engine

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// streamExec writes its output in chunks, pausing in between.
type streamExec struct{}

func (s streamExec) Exec(ctx context.Context, c, in string, e []string) (string, error) {
	return s.ExecStream(ctx, c, in, e, io.Discard)
}

func (streamExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	for _, chunk := range []string{"one\n", "two\n"} {
		_, _ = w.Write([]byte(chunk))
		time.Sleep(streamInterval + 20*time.Millisecond)
	}
	_, _ = w.Write([]byte("three\n"))
	return "one\ntwo\nthree\n", nil
}

func TestStreamedOutputIsPublishedWhileRunning(t *testing.T) {
	var mu sync.Mutex
	var partial []string
	e := Engine{Exec: streamExec{}, Store: &memStore{}, OnUpdate: func(r store.Run) {
		mu.Lock()
		defer mu.Unlock()
		if s := r.Steps[0]; s.Status == store.Running && s.Output != "" {
			partial = append(partial, s.Output)
		}
	}}
	run, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := run.Steps[0]; got.Output != "one\ntwo\nthree\n" || got.Started.IsZero() {
		t.Errorf("step = %+v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(partial) < 2 || partial[0] != "one\n" || !strings.HasPrefix(partial[1], "one\ntwo") {
		t.Errorf("partial outputs = %q", partial)
	}
}
