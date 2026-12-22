package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const valid = `
name: fix
description: d
params:
  issue: {required: true}
  mode: {default: fast}
steps:
  - id: a
    run: echo {{.params.issue}}
  - id: b
    prompt: "fix {{.steps.a.output}} {{.params.mode}}"
`

func TestParseValid(t *testing.T) {
	w, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if w.Agent != DefaultAgent || len(w.Steps) != 2 {
		t.Errorf("unexpected workflow: %+v", w)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"bad yaml", "name: [", "parse workflow"},
		{"no name", "steps: [{id: a, run: x}]", "name is required"},
		{"no steps", "name: n", "at least one step"},
		{"bad id", "name: n\nsteps: [{id: 'a-b', run: x}]", "invalid id"},
		{"dup id", "name: n\nsteps: [{id: a, run: x}, {id: a, run: y}]", "duplicate"},
		{"both", "name: n\nsteps: [{id: a, run: x, prompt: y}]", "exactly one"},
		{"neither", "name: n\nsteps: [{id: a}]", "exactly one"},
		{"later ref", "name: n\nsteps: [{id: a, run: '{{.steps.b.output}}'}, {id: b, run: x}]", "not an earlier step"},
		{"bad template", "name: n\nsteps: [{id: a, run: 'echo {{.nope'}]", "invalid template"},
		{"unknown func", "name: n\nsteps: [{id: a, run: '{{nofunc 1}}'}]", "invalid template"},
		{"undeclared param", "name: n\nsteps: [{id: a, run: '{{.params.x}}'}]", "undeclared param"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestResolveParams(t *testing.T) {
	w, _ := Parse([]byte(valid))
	got, err := w.ResolveParams(map[string]string{"issue": "7"})
	if err != nil || got["issue"] != "7" || got["mode"] != "fast" {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := w.ResolveParams(nil); err == nil {
		t.Error("expected missing required error")
	}
	if _, err := w.ResolveParams(map[string]string{"issue": "1", "nope": "x"}); err == nil {
		t.Error("expected unknown param error")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if ws, err := Load(filepath.Join(dir, "missing")); err != nil || len(ws) != 0 {
		t.Fatalf("missing dir: %v %v", ws, err)
	}
	os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(valid), 0o644)
	ws, err := Load(dir)
	if err != nil || len(ws) != 1 || ws[0].Name != "fix" {
		t.Fatalf("got %v, %v", ws, err)
	}
	os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte("name: x"), 0o644)
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "bad.yaml") {
		t.Errorf("expected error naming bad.yaml, got %v", err)
	}
}

func TestParseAcceptsSprigAndRequired(t *testing.T) {
	y := "name: n\nparams: {x: {}}\nsteps: [{id: a, run: '{{ required \"need x\" .params.x | upper | quote }}'}]"
	if _, err := Parse([]byte(y)); err != nil {
		t.Fatal(err)
	}
}
