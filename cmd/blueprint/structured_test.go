package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestResultJSON(t *testing.T) {
	project(t)
	y := `
name: data
steps:
  - id: j
    run: |
      echo '{"n": 12345678901234567890, "l": ["a"]}'
    output_format: json
  - id: plain
    run: echo hi
`
	must(t, os.WriteFile(filepath.Join(".blueprint", "workflows", "data.yaml"), []byte(y), 0o644))
	_, out, _ := do("run", "data", "--json")
	var r store.Run
	must(t, json.Unmarshal([]byte(out), &r))

	const want = `{"l":["a"],"n":12345678901234567890}`
	// explicit step, --json after and before the positional arguments
	for _, args := range [][]string{
		{"result", r.ID, "j", "--json"},
		{"result", "--json", r.ID, "j"},
		{"result", r.ID, "--json", "j"},
	} {
		if code, out, errOut := do(args...); code != 0 || strings.TrimSpace(out) != want {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	// without --json the raw output is printed
	if code, out, _ := do("result", r.ID, "j"); code != 0 || !strings.Contains(out, `"l": ["a"]`) {
		t.Errorf("raw: %d %q", code, out)
	}
	// a step without output_format has no data; so does the last step by default
	for _, args := range [][]string{
		{"result", r.ID, "plain", "--json"},
		{"result", r.ID, "--json"},
	} {
		if code, out, errOut := do(args...); code != 1 || out != "" || !strings.Contains(errOut, "no parsed data") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	if code, _, _ := do("result", "--json"); code != 2 {
		t.Errorf("no run id: code = %d", code)
	}
}

// A step that declared output_format but failed to parse has no data; the
// message must not tell the author to set output_format.
func TestResultJSONFailedStepMessage(t *testing.T) {
	project(t)
	y := `
name: bad
steps:
  - id: j
    run: echo not json
    output_format: json
    allow_failure: true
`
	must(t, os.WriteFile(filepath.Join(".blueprint", "workflows", "bad.yaml"), []byte(y), 0o644))
	_, out, _ := do("run", "bad", "--json")
	var r store.Run
	must(t, json.Unmarshal([]byte(out), &r))
	code, _, errOut := do("result", r.ID, "j", "--json")
	if code != 1 || !strings.Contains(errOut, "is failed") || strings.Contains(errOut, "set output_format") {
		t.Errorf("%d %q", code, errOut)
	}
}
