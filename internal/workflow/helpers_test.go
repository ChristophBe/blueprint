package workflow

import "testing"

// must fails the test when setting it up failed.
func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
