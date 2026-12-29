package engine

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ChristophBe/blueprint/internal/store"
)

// setInterval replaces the throttle for one test. With 0 every write is
// published at once, so the tests need no sleeps.
func setInterval(t *testing.T, d time.Duration) {
	t.Helper()
	old := streamInterval
	streamInterval = d
	t.Cleanup(func() { streamInterval = old })
}

// streamExec writes its output in three chunks.
type streamExec struct{}

func (s streamExec) Exec(ctx context.Context, c, in string, e []string) (string, error) {
	return s.ExecStream(ctx, c, in, e, io.Discard)
}

func (streamExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	for _, chunk := range []string{"one\n", "two\n", "three\n"} {
		_, _ = w.Write([]byte(chunk))
	}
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

// waitFor blocks until a published output equals want (or the deadline hits).
func (c *collect) waitFor(want string) {
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		for _, o := range c.get() {
			if o == want {
				return
			}
		}
	}
}

func checkPartial(t *testing.T, partial []string) {
	t.Helper()
	if len(partial) < 2 || partial[0] != "one\n" || !strings.HasPrefix(partial[len(partial)-1], "one\ntwo") {
		t.Errorf("partial outputs = %q", partial)
	}
}

func TestStreamedOutputIsPublishedWhileRunning(t *testing.T) {
	setInterval(t, 0)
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
	setInterval(t, 0)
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
// window, then keeps running until the observer has seen the second chunk.
type burstExec struct {
	streamExec
	c *collect
}

func (b burstExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	_, _ = w.Write([]byte("a\n"))
	_, _ = w.Write([]byte("b\n"))
	b.c.waitFor("a\nb\n") // only the trailing flush can get it there
	return "a\nb\n", nil
}

func TestThrottledTailIsFlushedWhileStepKeepsRunning(t *testing.T) {
	setInterval(t, 20*time.Millisecond)
	c := &collect{id: "a"}
	e := Engine{Exec: burstExec{c: c}, Store: &memStore{}, OnUpdate: c.update}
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
	setInterval(t, 0)
	var w io.Writer
	var mu sync.Mutex
	var last store.Run
	e := Engine{Exec: lateExec{w: &w}, Store: &memStore{}, OnUpdate: func(r store.Run) { mu.Lock(); last = r; mu.Unlock() }}
	run, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("late\n")) // with no throttle a live writer would publish at once
	mu.Lock()
	defer mu.Unlock()
	if run.Steps[0].Output != "x\n" || last.Steps[0].Output != "x\n" {
		t.Errorf("final = %q, last snapshot = %q", run.Steps[0].Output, last.Steps[0].Output)
	}
}

func TestLiveOutputIsCappedOnARuneBoundary(t *testing.T) {
	setInterval(t, 0)
	// "é" is two bytes, so the cap falls in the middle of one
	big := strings.Repeat("y", maxLiveOutput-1) + "éé" + "tail"
	c := &collect{id: "a"}
	e := Engine{Exec: bigExec{big}, Store: &memStore{}, OnUpdate: c.update}
	run, err := e.Run(context.Background(), wf(t, "name: w\nsteps:\n  - id: a\n    run: x\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Steps[0].Output != big {
		t.Errorf("final output was cut: %d bytes", len(run.Steps[0].Output))
	}
	outs := c.get()
	if len(outs) == 0 {
		t.Fatal("no live output")
	}
	for _, o := range outs {
		if len(o) > maxLiveOutput || !strings.HasPrefix(big, o) || !utf8.ValidString(o) {
			t.Errorf("live output is not a capped, valid prefix: %d bytes", len(o))
		}
	}
}

func TestValidUTF8Prefix(t *testing.T) {
	for in, want := range map[string]string{
		"":              "",
		"abc":           "abc",
		"aé":            "aé",
		"a\xc3":         "a",
		"a\xe2\x82":     "a",
		"a\xf0\x9f\x98": "a",
		"a\xff":         "a\xff", // invalid, not incomplete: left alone
	} {
		if got := string(validUTF8Prefix([]byte(in))); got != want {
			t.Errorf("validUTF8Prefix(%q) = %q, want %q", in, got, want)
		}
	}
}

type bigExec struct{ out string }

func (b bigExec) Exec(ctx context.Context, c, in string, e []string) (string, error) {
	return b.ExecStream(ctx, c, in, e, io.Discard)
}

func (b bigExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	_, _ = w.Write([]byte(b.out))
	return b.out, nil
}

// manyExec writes from several goroutines at once, like stdout and stderr
// copiers do, while the observer reads the snapshots. Run with -race.
type manyExec struct{ streamExec }

func (manyExec) ExecStream(_ context.Context, _, _ string, _ []string, w io.Writer) (string, error) {
	var wg sync.WaitGroup
	var mu sync.Mutex // the executor serializes writes to w; mimic that
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				mu.Lock()
				_, _ = w.Write([]byte("line\n"))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return strings.Repeat("line\n", 800), nil
}

func TestStreamingWhileSnapshotsAreCloned(t *testing.T) {
	setInterval(t, 0)
	y := "name: w\nsteps:\n  - {id: a, run: x}\n  - {id: l, loop: {max: 2, steps: [{id: c, run: x}]}}\n"
	var n int
	e := Engine{Exec: manyExec{}, Store: &memStore{}, OnUpdate: func(r store.Run) {
		n++
		for _, row := range r.Rows() { // read everything a consumer would
			_ = len(row.Step.Output) + len(row.Step.Status)
		}
	}}
	if _, err := e.Run(context.Background(), wf(t, y), nil); err != nil {
		t.Fatal(err)
	}
	if n < 100 {
		t.Errorf("only %d snapshots", n)
	}
}

// --- Started / Ended on every kind of step -----------------------------------

func checkTimes(t *testing.T, name string, s store.StepResult) {
	t.Helper()
	if s.Started.IsZero() || s.Ended.IsZero() || s.Ended.Before(s.Started) {
		t.Errorf("%s: Started = %v, Ended = %v", name, s.Started, s.Ended)
	}
}

func TestStartedAndEndedOnFailedDeferAndGateSteps(t *testing.T) {
	y := `
name: w
steps:
  - {id: d, defer: {steps: [{id: dc, run: cleanup}]}}
  - {id: ask, input: "name?"}
  - {id: skipped, when: 'false', run: no}
  - {id: bad, run: boom}
`
	box := newBox()
	ex := failing("boom")
	run, err := gateRun(t, ex, box, y, func(w store.StepResult, b *answerBox) { b.put(w.ID, store.Answer{Text: "Ada"}) })
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	checkTimes(t, "defer", run.Steps[0])
	checkTimes(t, "defer body", run.Steps[0].Deferred[0])
	checkTimes(t, "gate", run.Steps[1])
	checkTimes(t, "failed", run.Steps[3])
	if s := run.Steps[2]; !s.Started.IsZero() || !s.Ended.IsZero() {
		t.Errorf("skipped step has times: %+v", s)
	}
}
