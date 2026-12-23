package store

import "testing"

func TestOneLine(t *testing.T) {
	// the whole ANSI sequence goes, not only the ESC byte
	for _, c := range [][2]string{
		{"  a \t b\n c  ", "a b c"},
		{"x\x1b[31my\x07", "xy"},
		{"x\x1b]0;title\x07y", "xy"},
		{"a\u2028b\u0085c", "a b c"},
		{"\x1b", ""},
		{"   ", ""},
		{"", ""},
	} {
		if got := OneLine(c[0], 50); got != c[1] {
			t.Errorf("OneLine(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	if got := OneLine("abcdefghij", 5); got != "abcd…" {
		t.Errorf("cut = %q", got)
	}
}

// max 1 leaves no room for text: only the marker stays. max 0 means no limit.
func TestOneLineMaxEdgeCases(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"abc", 1, "…"},
		{"a", 1, "a"},
		{"abc", 2, "a…"},
		{"abc", 3, "abc"},
		{"abcdef", 0, "abcdef"},
		{"ab  cd", 4, "ab…"},
	} {
		if got := OneLine(c.in, c.max); got != c.want {
			t.Errorf("OneLine(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}
