package main

import (
	"strings"
	"testing"
)

func TestBlankNameFlagWarns(t *testing.T) {
	project(t)
	for _, n := range []string{"   ", "\x1b"} {
		code, _, errOut := do("run", "ok", "-p", "who=a", "--name", n, "-q")
		if code != 0 || !strings.Contains(errOut, "warning: name override is empty") {
			t.Errorf("--name %q: code %d stderr %q", n, code, errOut)
		}
	}
}

func TestPendingNameContainingSeparator(t *testing.T) {
	project(t)
	var out, errOut syncBuf
	done := make(chan int, 1)
	go func() { done <- run([]string{"run", "gate", "--name", "a: b: c"}, &out, &errOut) }()
	id := waitForPending(t, "ask")
	_, text, _ := do("pending")
	if want := id + "\task\tinput\tgate: a: b: c\tName?"; !strings.Contains(text, want) {
		t.Errorf("pending = %q, want %q", text, want)
	}
	if n := strings.Count(strings.TrimSuffix(text, "\n"), "\t"); n != 4 {
		t.Errorf("pending row has %d tabs, want 4: %q", n, text)
	}
	do("answer", id, "ask", "x")
	waitForPending(t, "ok")
	do("answer", id, "ok", "yes")
	<-done
}
