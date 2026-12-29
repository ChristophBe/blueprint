package test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

const paramsFlow = `
name: params
description: params and names
run_name: 'greet {{ .params.who }}'
params:
  who: {required: true}
  mode: {default: fast}
steps:
  - id: show
    description: 'Show {{ .params.who }} in {{ .params.mode }} mode'
    run: 'echo "{{ .params.who | upper }}|{{ .params.mode | default "slow" | squote }}|{{ .params.who | trunc 2 }}|{{ required "who is needed" .params.who }}"'
    set_name: 'greeted {{ .steps.show.output | trim | lower }}'
  - id: last
    run: echo done
`

// TestParamsDefaultsFunctionsAndNames covers params, Sprig functions, run_name, description and set_name.
func TestParamsDefaultsFunctionsAndNames(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"params.yaml": paramsFlow})

	code, r := runJSON(t, bin, dir, "params", "-p", "who=Ada")
	show, _ := r.Step("show")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d, run %+v", code, r)
	}
	if got := strings.TrimSpace(show.Output); got != `ADA|'fast'|Ad|Ada` {
		t.Errorf("output = %q", got)
	}
	if show.Description != "Show Ada in fast mode" {
		t.Errorf("description = %q", show.Description)
	}
	// set_name replaces run_name once the step has finished
	if r.Name != `greeted ada|'fast'|ad|ada` {
		t.Errorf("name = %q", r.Name)
	}
	if r.Params["who"] != "Ada" || r.Params["mode"] != "fast" {
		t.Errorf("params = %v", r.Params)
	}
	if _, out, _ := exec1(t, bin, dir, "runs", "--names"); !strings.Contains(out, "\tgreeted ada") {
		t.Errorf("runs --names = %q", out)
	}

	// a param overrides the default
	_, r = runJSON(t, bin, dir, "params", "-p", "who=Bob", "-p", "mode=slow")
	if show, _ := r.Step("show"); !strings.Contains(show.Output, `|'slow'|`) {
		t.Errorf("output = %q", show.Output)
	}
}

// TestRunNameFromTemplateAndOverride: run_name names the run before any step, --name wins over set_name.
func TestRunNameFromTemplateAndOverride(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"params.yaml": paramsFlow})

	// the name is there while the run is still going
	dir2 := projectWith(t, map[string]string{"gate.yaml": "name: gate\nrun_name: 'job {{.params.n}}'\nparams: {n: {default: one}}\nsteps: [{id: ask, input: q}]\n"})
	bg := startBg(t, bin, dir2, "run", "gate")
	g := waitForGate(t, bin, dir2, "ask")
	if g.Name != "job one" {
		t.Errorf("pending name = %q", g.Name)
	}
	if _, out, _ := exec1(t, bin, dir2, "pending", "--names"); !strings.HasSuffix(strings.TrimSpace(out), "\tjob one") {
		t.Errorf("pending --names = %q", out)
	}
	exec1(t, bin, dir2, "answer", g.RunID, "ask", "x")
	bg.wait(t, 20*time.Second)

	code, out, errOut := exec1(t, bin, dir, "run", "params", "-p", "who=Ada", "--name", "my   run\x1b[31m!", "--json")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errOut)
	}
	if !strings.Contains(out, `"name": "my run!"`) && !strings.Contains(out, `"name":"my run!"`) {
		t.Errorf("--name must win and be normalized: %s", out)
	}
}

// TestParamErrorsAreUsageErrors: the run never starts (exit 2) and nothing is stored.
func TestParamErrorsAreUsageErrors(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"params.yaml": paramsFlow})
	for name, args := range map[string][]string{
		"missing required":   {"run", "params"},
		"empty required":     {"run", "params", "-p", "who="},
		"undeclared param":   {"run", "params", "-p", "who=a", "-p", "extra=1"},
		"unknown workflow":   {"run", "nope"},
		"param without =":    {"run", "params", "-p", "who"},
		"no workflow given":  {"run"},
		"unknown subcommand": {"frobnicate"},
	} {
		t.Run(name, func(t *testing.T) {
			if code, _, errOut := exec1(t, bin, dir, args...); code != 2 || errOut == "" {
				t.Errorf("code %d, stderr %q, want exit 2 with a message", code, errOut)
			}
		})
	}
	if _, out, _ := exec1(t, bin, dir, "runs"); strings.TrimSpace(out) != "" {
		t.Errorf("a refused run was stored:\n%s", out)
	}
}

// TestStepDir runs steps in another directory, absolute, relative to the project and templated.
func TestStepDir(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"dir.yaml": `
name: dir
steps:
  - {id: mk, run: 'mkdir -p "{{.run.dir}}/work" sub'}
  - {id: abs, dir: '{{.run.dir}}/work', run: 'pwd -P'}
  - {id: rel, dir: sub, run: 'pwd -P'}
  - {id: missing, dir: nowhere, run: 'pwd -P'}
`})
	code, r := runJSON(t, bin, dir, "dir")
	want := func(p string) string {
		real, err := filepath.EvalSymlinks(p)
		must(t, err)
		return real
	}
	abs, _ := r.Step("abs")
	rel, _ := r.Step("rel")
	if strings.TrimSpace(abs.Output) != want(filepath.Join(dir, ".blueprint", "runs", r.ID, "work")) {
		t.Errorf("abs = %q", abs.Output)
	}
	if strings.TrimSpace(rel.Output) != want(filepath.Join(dir, "sub")) {
		t.Errorf("rel = %q", rel.Output)
	}
	// a directory that does not exist fails that step
	if missing, _ := r.Step("missing"); code != 1 || missing.Status != store.Failed {
		t.Errorf("code %d, missing = %+v", code, missing)
	}
}
