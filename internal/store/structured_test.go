package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStepDataRoundTrip(t *testing.T) {
	s := Store{Root: t.TempDir()}
	run := Run{ID: NewID(), Workflow: "w", Status: Success,
		Steps:   []StepResult{{ID: "a", Status: Success, Output: `{"n":1}`, Data: map[string]any{"n": json.Number("1"), "big": json.Number("12345678901234567890")}}, {ID: "b", Status: Success}},
		VarData: map[string]any{"v": []any{"x", json.Number("12345678901234567890")}}}
	if err := s.Save(run); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := got.Step("a")
	if m, ok := a.Data.(map[string]any); !ok || m["n"] != json.Number("1") || m["big"] != json.Number("12345678901234567890") {
		t.Errorf("data = %#v", a.Data)
	}
	if v, ok := got.VarData["v"].([]any); !ok || len(v) != 2 || v[0] != "x" || v[1] != json.Number("12345678901234567890") {
		t.Errorf("var data = %#v", got.VarData)
	}
	// the snapshot taken for saving does not share the VarData map
	c := got.Clone()
	c.VarData["new"] = 1
	if _, ok := got.VarData["new"]; ok {
		t.Error("Clone shares VarData")
	}
	// templates get deep copies
	cp := CopyData(a.Data).(map[string]any)
	cp["n"] = "changed"
	if a.Data.(map[string]any)["n"] != json.Number("1") {
		t.Error("CopyData shares the map")
	}
	// List decodes through Get, so it keeps big integers exact, too
	runs, err := s.List()
	if err != nil || len(runs) != 1 {
		t.Fatalf("List = %v, %v", runs, err)
	}
	if v, ok := runs[0].VarData["v"].([]any); !ok || v[1] != json.Number("12345678901234567890") {
		t.Errorf("List var data = %#v", runs[0].VarData)
	}
	// Var reads the structured value first and falls back to the string
	r := Run{Vars: map[string]string{"a": "s", "v": "text"}, VarData: map[string]any{"v": 1, "d": 2}}
	if v, _ := r.Var("v"); v != 1 {
		t.Errorf("Var(v) = %v", v)
	}
	if v, _ := r.Var("a"); v != "s" {
		t.Errorf("Var(a) = %v", v)
	}
	if got := strings.Join(r.VarNames(), ","); got != "a,d,v" {
		t.Errorf("VarNames = %s", got)
	}
	// numbers in templates compare like Go numbers
	td := TemplateData(map[string]any{"i": json.Number("2"), "f": json.Number("0.5"), "big": json.Number("12345678901234567890")}).(map[string]any)
	if td["i"] != int64(2) || td["f"] != 0.5 || td["big"] != json.Number("12345678901234567890") {
		t.Errorf("TemplateData = %#v", td)
	}
	b, _ := json.Marshal(StepResult{ID: "b"})
	if strings.Contains(string(b), `"data"`) {
		t.Errorf("empty data should be omitted: %s", b)
	}
}
