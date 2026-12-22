package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func isDone(ctx context.Context, wait time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(wait):
		return false
	}
}

func TestWatchInterruptsTwoStages(t *testing.T) {
	sigs := make(chan os.Signal, 3)
	var out bytes.Buffer
	ctx, abort, stop := watchInterrupts(sigs, &out)

	if isDone(ctx, 10*time.Millisecond) || isDone(abort, 0) {
		t.Fatal("nothing may be cancelled before an interrupt")
	}
	sigs <- os.Interrupt
	if !isDone(ctx, 2*time.Second) {
		t.Fatal("first interrupt must cancel ctx")
	}
	if isDone(abort, 20*time.Millisecond) {
		t.Fatal("first interrupt must not abort deferred cleanup")
	}
	sigs <- os.Interrupt
	if !isDone(abort, 2*time.Second) {
		t.Fatal("second interrupt must abort")
	}
	sigs <- os.Interrupt // ignored, must not panic or block
	stop()

	got := out.String()
	if strings.Count(got, "interrupted;") != 1 || strings.Count(got, "aborting deferred cleanup") != 1 {
		t.Errorf("messages = %q", got)
	}
}

func TestWatchInterruptsStopReleases(t *testing.T) {
	ctx, abort, stop := watchInterrupts(make(chan os.Signal), &bytes.Buffer{})
	stop()
	if !isDone(ctx, time.Second) || !isDone(abort, time.Second) {
		t.Error("stop must cancel both contexts")
	}
}
