package engine

import (
	"strings"
	"testing"
)

// Numbers read from parsed data compare and calculate like Go numbers, so
// when and loop.until can use them.
func TestStructuredNumbersInConditions(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"count": 2, "ratio": 0.5, "big": 12345678901234567890}`})
	run, err := runWith(t, ex, `
name: w
vars: {n: ""}
steps:
  - id: x
    run: emit
    output_format: json
    set_json: {n: '{{.steps.x.json.count}}'}
  - id: gt
    when: '{{gt .steps.x.json.count 0}}'
    run: gt
  - id: eq
    when: '{{eq .steps.x.json.count 2}}'
    run: eq
  - id: lt
    when: '{{lt .steps.x.json.count 1}}'
    run: lt
  - id: add
    run: 'add {{add .steps.x.json.count 3}} {{.steps.x.json.ratio}} {{.steps.x.json.big}}'
  - id: var
    when: '{{eq .vars.n 2}}'
    run: var
  - id: l
    loop:
      max: 5
      until: '{{ge .loop.index .steps.x.json.count}}'
      steps:
        - id: tick
          run: tick
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range ex.calls {
		got = append(got, c.command)
	}
	want := "emit gt eq add 5 0.5 12345678901234567890 var tick tick"
	if strings.Join(got, " ") != want {
		t.Errorf("calls = %q, want %q", got, want)
	}
	if s, _ := run.Step("lt"); s.Status != "skipped" {
		t.Errorf("lt = %+v", s)
	}
}

// A structured var used as a plain value prints in Go's notation; toJson gives
// JSON. This is documented.
func TestStructuredVarStringForm(t *testing.T) {
	ex := outByCmd(nil)
	run, err := runWith(t, ex, `
name: w
vars: {v: ""}
steps:
  - id: a
    run: emit
    set_json: {v: '{"k": 1}'}
  - id: b
    run: 'b {{.vars.v}} {{.vars.v | toJson}}'
`, nil)
	if err != nil || ex.calls[1].command != "b map[k:1] "+`{"k":1}` {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	if run.Vars["v"] != `{"k":1}` {
		t.Errorf("stored text = %q", run.Vars["v"])
	}
}

// The copy of the data a template gets is decided by analysing the template,
// so every way of reaching the data must see it.
func TestTemplatesReachDataInAnyForm(t *testing.T) {
	for name, tpl := range map[string]string{
		"field":    `{{.steps.x.json.a}}`,
		"variable": `{{$s := .steps}}{{index $s "x" "json" "a"}}`,
		"index":    `{{index .steps "x" "json" "a"}}`,
		"with":     `{{with .steps}}{{.x.json.a}}{{end}}`,
		"define":   `{{define "t"}}{{.steps.x.json.a}}{{end}}{{template "t" .}}`,
		"dollar":   `{{with .run}}{{$.steps.x.json.a}}{{end}}`,
		"toJson":   `{{(.steps.x.json | toJson | fromJson).a}}`,
		"vars":     `{{.vars.v.a}}`,
		"varsIdx":  `{{index .vars "v" "a"}}`,
		"varsDot":  `{{range $k, $v := .vars}}{{if eq $k "v"}}{{$v.a}}{{end}}{{end}}`,
		"varsDef":  `{{define "t"}}{{.vars.v.a}}{{end}}{{template "t" .}}`,
		"chain":    `{{(index .steps "x").json.a}}`,
	} {
		ex := outByCmd(map[string]string{"emit": `{"a": 7}`})
		const y = `
name: w
vars: {v: ""}
steps:
  - id: x
    run: emit
    output_format: json
    set_json: {v: '{"a": 7}'}
  - id: y
    run: 'y TPL'
`
		_ = ex
		run, err := runWith(t, ex, strings.Replace(y, "TPL", tpl, 1), nil)
		if err != nil || len(ex.calls) != 2 || ex.calls[1].command != "y 7" {
			t.Errorf("%s: err = %v calls = %v run = %+v", name, err, ex.calls, run.Status)
		}
	}
}
