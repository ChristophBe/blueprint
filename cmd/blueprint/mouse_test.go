package main

import (
	"bytes"
	"testing"
)

func TestProgramOptionsMouseOptOut(t *testing.T) {
	var out bytes.Buffer
	n := func(v string) int {
		return len(programOptions(&out, func(string) string { return v }))
	}
	base := n("1")
	for _, v := range []string{"", "0", "false", "FALSE"} {
		if got := n(v); got != base+1 {
			t.Errorf("BLUEPRINT_NO_MOUSE=%q: %d options, want %d (mouse on)", v, got, base+1)
		}
	}
	for _, v := range []string{"1", "true", "yes"} {
		if got := n(v); got != base {
			t.Errorf("BLUEPRINT_NO_MOUSE=%q: %d options, want %d (mouse off)", v, got, base)
		}
	}
}
