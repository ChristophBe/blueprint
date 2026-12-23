package workflow

import "testing"

// Literal file names in shell text are not var references.
func TestParseVarsLiteralInShellText(t *testing.T) {
	_, err := Parse([]byte("name: w\nsteps:\n  - id: s\n    run: cat ./.vars.yaml && jq . config/.vars.json\n"))
	if err != nil {
		t.Fatalf("false positive: %v", err)
	}
}

// Non-string YAML scalars are accepted and become strings.
func TestParseVarsNonStringScalars(t *testing.T) {
	w, err := Parse([]byte("name: w\nvars: {n: 0}\nsteps: [{id: s, run: x, set: {n: 1}}]\n"))
	if err != nil || w.Vars["n"] != "0" || w.Steps[0].Set["n"] != "1" {
		t.Fatalf("w = %+v err = %v", w, err)
	}
}
