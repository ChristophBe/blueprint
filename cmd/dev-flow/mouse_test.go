package main

import (
	"bytes"
	"testing"
)

func TestProgramOptionsMouseOptOut(t *testing.T) {
	var out bytes.Buffer
	env := func(v string) func(string) string {
		return func(string) string { return v }
	}
	with, without := len(programOptions(&out, env(""))), len(programOptions(&out, env("1")))
	if with != without+1 {
		t.Errorf("options: %d by default, %d with DEV_FLOW_NO_MOUSE", with, without)
	}
}
