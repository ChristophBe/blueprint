package engine

import (
	"context"
	"strings"
	"testing"
)

const setNameWF = `
name: w
run_name: 'w: {{.params.p}}'
params: {p: {default: start}}
steps:
  - id: a
    run: pick
    set_name: 'w: {{.steps.a.output | trim}}'
  - id: b
    run: other
`

func TestSetNameRenamesTheRun(t *testing.T) {
	tests := []struct {
		name, yaml, override, want, warn string
	}{
		{"renamed", setNameWF, "", "w: add greeting", ""},
		{"override wins", setNameWF, "mine", "mine", ""},
		{"empty keeps name", strings.Replace(setNameWF, "'w: {{.steps.a.output | trim}}'", "'  '", 1), "", "w: start", "is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms := &memStore{}
			ex := outByCmd(map[string]string{"pick": " add greeting\n"})
			run, err := Engine{Exec: ex, Store: ms, RunName: tt.override}.Run(context.Background(), wf(t, tt.yaml), map[string]string{"p": "start"})
			if err != nil || run.Name != tt.want {
				t.Fatalf("name = %q err = %v, want %q", run.Name, err, tt.want)
			}
			if tt.warn != "" && !strings.Contains(strings.Join(run.Warnings, "|"), tt.warn) {
				t.Errorf("warnings = %v, want %q", run.Warnings, tt.warn)
			}
		})
	}
}
