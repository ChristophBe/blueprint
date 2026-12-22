package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func step(id, status, out string) store.StepResult {
	return store.StepResult{ID: id, Status: status, Output: out}
}

func mkRun(steps ...store.StepResult) store.Run { return store.Run{ID: "r1", Steps: steps} }

func TestProgressHoldsBackPartialLine(t *testing.T) {
	var b bytes.Buffer
	p := progressPrinter(&b)
	p(mkRun(step("a", store.Running, "one\ntw")))
	p(mkRun(step("a", store.Running, "one\ntwo\nthr")))
	p(mkRun(step("a", store.Success, "one\ntwo\nthree")))
	want := "▶ a\n  a │ one\n  a │ two\n  a │ three\n✓ a\n"
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestProgressUnknownStatusAndDuration(t *testing.T) {
	var b bytes.Buffer
	p := progressPrinter(&b)
	start := time.Now()
	done := step("a", store.Success, "")
	done.Started, done.Ended = start, start.Add(1520*time.Millisecond)
	cancelled := step("c", "cancelled", "")
	old := step("o", store.Success, "") // stored before Started/Ended existed
	p(mkRun(done, cancelled, old))
	// a late, repeated snapshot must not change anything
	time.Sleep(10 * time.Millisecond)
	p(mkRun(done, cancelled, old))
	want := "▶ a\n✓ a (1.5s)\n▶ c\n• c\n▶ o\n✓ o\n"
	if b.String() != want {
		t.Errorf("got:\n%q\nwant:\n%q", b.String(), want)
	}
}

func TestProgressFinalOutputShorterThanPrinted(t *testing.T) {
	var b bytes.Buffer
	p := progressPrinter(&b)
	p(mkRun(step("a", store.Running, "long line\n")))
	p(mkRun(step("a", store.Failed, "")))
	if !strings.HasSuffix(b.String(), "✗ a\n") {
		t.Errorf("got %q", b.String())
	}
}

func loopRun(iters ...store.Iteration) store.Run {
	l := store.StepResult{ID: "l", Status: store.Running, Max: 3, Iterations: iters}
	return mkRun(l)
}

func iter(n int, status, out string) store.Iteration {
	return store.Iteration{Index: n, Steps: []store.StepResult{step("c", status, out)}}
}

func TestProgressKeepsIterationsApart(t *testing.T) {
	var b bytes.Buffer
	p := progressPrinter(&b)
	p(loopRun(iter(1, store.Running, "x\n")))
	p(loopRun(iter(1, store.Success, "x\nsame\n")))
	// iteration 2 reuses the id and the row positions of iteration 1
	p(loopRun(iter(1, store.Success, "x\nsame\n"), iter(2, store.Running, "y\n")))
	p(loopRun(iter(1, store.Success, "x\nsame\n"), iter(2, store.Success, "y\nz\n")))
	got := b.String()
	want := "▶ l\n▶ c\n  c │ x\n  c │ same\n✓ c\n▶ c\n  c │ y\n  c │ z\n✓ c\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunUpdatesOrdersProgressBeforeWaiting(t *testing.T) {
	var b bytes.Buffer
	u := runUpdates(&b, false)
	w := step("ask", store.Waiting, "")
	w.Kind, w.Question = "input", "name?"
	u(mkRun(step("a", store.Success, "hi\n"), w))
	got := b.String()
	i, j := strings.Index(got, "✓ a"), strings.Index(got, "waiting for input")
	if i < 0 || j < 0 || i > j {
		t.Errorf("progress must come before the announcement:\n%s", got)
	}
	// quiet: no progress, the question is still announced
	b.Reset()
	runUpdates(&b, true)(mkRun(step("a", store.Success, "hi\n"), w))
	if strings.Contains(b.String(), "▶") || !strings.Contains(b.String(), "waiting for input") {
		t.Errorf("quiet output:\n%s", b.String())
	}
}
