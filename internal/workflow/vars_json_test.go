package workflow

import (
	"encoding/json"
	"strings"
	"testing"
)

// Vars and Set are omitted from JSON when unused, and present when declared.
func TestVarsAndSetJSON(t *testing.T) {
	plain, err := Parse([]byte("name: w\nsteps: [{id: s, run: x}]"))
	must(t, err)
	b, err := json.Marshal(plain)
	must(t, err)
	if strings.Contains(string(b), `"vars"`) || strings.Contains(string(b), `"set"`) {
		t.Errorf("json = %s", b)
	}
	w, err := Parse([]byte("name: w\nvars: {a: x}\nsteps: [{id: s, run: x, set: {a: y}}]"))
	must(t, err)
	b, err = json.Marshal(w)
	must(t, err)
	if !strings.Contains(string(b), `"vars":{"a":"x"}`) || !strings.Contains(string(b), `"set":{"a":"y"}`) {
		t.Errorf("json = %s", b)
	}
}
