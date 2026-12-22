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

// streamExec writes its output in chunks. The pauses are longer than
// streamInterval, so every chunk is published; the assertions below only rely
// on pauses being at least that long, never on them being short.
type streamExec struct{}

func (s streamExec) Exec(ctx context.Context, c, in string, e []string) (string, error) {
	return s.ExecStream(ctx, c, in, e, io.Discard)
}

func (streamExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	for _, chunk := range []string{"one\n", "two\n"} {
		_, _ = w.Write([]byte(chunk))
		time.Sleep(2 * streamInterval)
	}
	_, _ = w.Write([]byte("three\n"))
	return "one\ntwo\nthree\n", nil
}

// collect records the output of every running step with the given id.
type collect struct {
	mu   sync.Mutex
	outs []string
	id   string
}

func (c *collect) update(r store.Run) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, row := range r.Rows() {
		if row.Step.ID == c.id && row.Step.Status == store.Running && row.Step.Output != "" {
			c.outs = append(c.outs, row.Step.Output)
		}
	}
}

func (c *collect) get() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.outs...)
}

func checkPartial(t *testing.T, partial []string) {
	t.Helper()
	if len(partial) < 2 || partial[0] != "one\n" || !strings.HasPrefix(partial[len(partial)-1], "one\ntwo") {
		t.Errorf("partial outputs = %q", partial)
	}
}

func TestStreamedOutputIsPublishedWhileRunning(t *testing.T) {
	c := &collect{id: "a"}
	e := Engine{Exec: streamExec{}, Store: &memStore{}, OnUpdate: c.update}
	run, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := run.Steps[0]; got.Output != "one\ntwo\nthree\n" || got.Started.IsZero() || got.Ended.Before(got.Started) || got.Ended.IsZero() {
		t.Errorf("step = %+v", got)
	}
	checkPartial(t, c.get())
}

// Steps in loop bodies and defer bodies are not in run.Steps directly; their
// streamed output must reach the snapshots as well.
func TestStreamedOutputInLoopAndDeferBodies(t *testing.T) {
	y := `
name: w
steps:
  - id: d
    defer:
      steps:
        - {id: dc, run: x}
  - id: l
    loop:
      max: 1
      steps:
        - {id: lc, run: x}
`
	lc, dc := &collect{id: "lc"}, &collect{id: "dc"}
	e := Engine{Exec: streamExec{}, Store: &memStore{}, OnUpdate: func(r store.Run) { lc.update(r); dc.update(r) }}
	run, err := e.Run(context.Background(), wf(t, y), nil)
	if err != nil {
		t.Fatal(err)
	}
	checkPartial(t, lc.get())
	checkPartial(t, dc.get())
	if got := run.Steps[1].Iterations[0].Steps[0].Output; got != "one\ntwo\nthree\n" {
		t.Errorf("loop body output = %q", got)
	}
	if got := run.Steps[0].Deferred[0].Output; got != "one\ntwo\nthree\n" {
		t.Errorf("defer body output = %q", got)
	}
}

// burstExec writes a second chunk right after the first, inside the throttle
// window, then keeps running: the second chunk must still be published.
type burstExec struct{ streamExec }

func (burstExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	_, _ = w.Write([]byte("a\n"))
	_, _ = w.Write([]byte("b\n"))
	time.Sleep(5 * streamInterval)
	return "a\nb\n", nil
}

func TestThrottledTailIsFlushedWhileStepKeepsRunning(t *testing.T) {
	c := &collect{id: "a"}
	e := Engine{Exec: burstExec{}, Store: &memStore{}, OnUpdate: c.update}
	if _, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil); err != nil {
		t.Fatal(err)
	}
	if outs := c.get(); len(outs) == 0 || outs[len(outs)-1] != "a\nb\n" {
		t.Errorf("partial outputs = %q", outs)
	}
}

// lateExec keeps a reference to the writer and writes after it has returned,
// like an orphaned child process would.
type lateExec struct {
	streamExec
	w *io.Writer
}

func (l lateExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	*l.w = w
	_, _ = w.Write([]byte("x\n"))
	return "x\n", nil
}

func TestLateWritesDoNotChangeFinalOutput(t *testing.T) {
	var w io.Writer
	var mu sync.Mutex
	var last store.Run
	e := Engine{Exec: lateExec{w: &w}, Store: &memStore{}, OnUpdate: func(r store.Run) { mu.Lock(); last = r; mu.Unlock() }}
	run, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("late\n"))
	time.Sleep(2 * streamInterval)
	mu.Lock()
	defer mu.Unlock()
	if run.Steps[0].Output != "x\n" || last.Steps[0].Output != "x\n" {
		t.Errorf("final = %q, last snapshot = %q", run.Steps[0].Output, last.Steps[0].Output)
	}
}

func TestLiveOutputIsCapped(t *testing.T) {
	big := strings.Repeat("y", maxLiveOutput) + "tail"
	c := &collect{id: "a"}
	e := Engine{Exec: bigExec{big}, Store: &memStore{}, OnUpdate: c.update}
	run, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Steps[0].Output != big {
		t.Errorf("final output was cut: %d bytes", len(run.Steps[0].Output))
	}
	for _, o := range c.get() {
		if len(o) > maxLiveOutput || !strings.HasPrefix(big, o) {
			t.Errorf("live output is not a capped prefix: %d bytes", len(o))
		}
	}
}

type bigExec struct{ out string }

func (b bigExec) Exec(ctx context.Context, c, in string, e []string) (string, error) {
	return b.ExecStream(ctx, c, in, e, io.Discard)
}

func (b bigExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	_, _ = w.Write([]byte(b.out))
	time.Sleep(2 * streamInterval)
	return b.out, nil
}
