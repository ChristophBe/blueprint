package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestResultData(t *testing.T) {
	a := project(t)
	y := `
name: data
steps:
  - id: j
    run: |
      echo '{"n": 12345678901234567890}'
    output_format: json
  - id: plain
    run: echo hi
`
	must(t, os.WriteFile(filepath.Join(a.Dir, ".blueprint", "workflows", "data.yaml"), []byte(y), 0o644))
	run, err := a.Run(context.Background(), "data", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// read back from the store: the big integer must survive
	out, data, err := a.ResultData(run.ID, "j")
	m, ok := data.(map[string]any)
	if err != nil || !ok || m["n"] != json.Number("12345678901234567890") || out == "" {
		t.Fatalf("j: out = %q data = %#v err = %v", out, data, err)
	}
	if _, data, err = a.ResultData(run.ID, "plain"); err != nil || data != nil {
		t.Errorf("plain: data = %#v err = %v", data, err)
	}
	// the last step is the default
	if out, data, err = a.ResultData(run.ID, ""); err != nil || data != nil || out != "hi\n" {
		t.Errorf("last: out = %q data = %#v err = %v", out, data, err)
	}
	if _, _, err = a.ResultData(run.ID, "zzz"); err == nil {
		t.Error("unknown step should fail")
	}
}
