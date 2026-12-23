package store

import "testing"

func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"  a \t b\n c  ":  "a b c",
		"x\x1b[31my\x07":  "x[31my",
		"a\u2028b\u0085c": "a b c",
		"":                "",
	} {
		if got := OneLine(in, 50); got != want {
			t.Errorf("OneLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := OneLine("abcdefghij", 5); got != "abcd…" {
		t.Errorf("cut = %q", got)
	}
}
