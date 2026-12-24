package workflow

import (
	"strings"
	"testing"
)

func TestSetNameValidate(t *testing.T) {
	tests := []struct {
		name, yaml, wantErr string
	}{
		{"ok", "name: w\nsteps: [{id: a, run: x, output_format: json, set_name: 'n {{.steps.a.json.t}}'}]", ""},
		{"ok after parallel", "name: w\nsteps: [{id: p, set_name: 'n {{.steps.i.output}}', parallel: {steps: [{id: i, run: x}, {id: j, run: y}]}}]", ""},
		{"on loop", "name: w\nsteps: [{id: l, set_name: n, loop: {max: 1, steps: [{id: i, run: x}]}}]", "nor do set_json and set_name"},
		{"in parallel", "name: w\nsteps: [{id: p, parallel: {steps: [{id: i, run: x, set_name: n}, {id: j, run: y}]}}]", "parallel block"},
		{"later step", "name: w\nsteps: [{id: a, run: x, set_name: '{{.steps.b.output}}'}, {id: b, run: y}]", "not an earlier step"},
		{"bad template", "name: w\nsteps: [{id: a, run: x, set_name: '{{'}]", "invalid template"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if tt.wantErr == "" {
				must(t, err)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
