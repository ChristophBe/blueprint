package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStepDataRoundTrip(t *testing.T) {
	s := Store{Root: t.TempDir()}
	run := Run{ID: NewID(), Workflow: "w", Status: Success,
		Steps:   []StepResult{{ID: "a", Status: Success, Output: `{"n":1}`, Data: map[string]any{"n": json.Number("1")}}, {ID: "b", Status: Success}},
		VarData: map[string]any{"v": []any{"x"}}}
	if err := s.Save(run); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := got.Step("a")
	if m, ok := a.Data.(map[string]any); !ok || m["n"] == nil {
		t.Errorf("data = %#v", a.Data)
	}
	if got.VarData["v"] == nil {
		t.Errorf("var data = %v", got.VarData)
	}
	b, _ := json.Marshal(StepResult{ID: "b"})
	if strings.Contains(string(b), `"data"`) {
		t.Errorf("empty data should be omitted: %s", b)
	}
}
