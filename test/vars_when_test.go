package test

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestVarsSetRules: set applies after a success or a tolerated failure, never for a skipped step,
// and never for a failure that stops the run.
func TestVarsSetRules(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"vars.yaml": `
name: vars
params: {mode: {default: a}, die: {default: "no"}}
vars: {seen: "start", count: "0"}
steps:
  - id: ok
    run: echo ok
    set: {seen: '{{ .vars.seen }}+ok'}
  - id: tolerated
    run: exit 1
    allow_failure: true
    set: {seen: '{{ .vars.seen }}+tolerated-{{ .steps.tolerated.status }}'}
  - id: skipped
    when: '{{ eq .params.mode "b" }}'
    run: echo never
    set: {seen: '{{ .vars.seen }}+skipped'}
  - id: counted
    loop:
      max: 3
      steps:
        - id: bump
          run: echo bump
          set: {count: '{{ add1 (.vars.count | atoi) }}'}
  - id: dies
    when: '{{ eq .params.die "yes" }}'
    run: exit 1
    set: {seen: '{{ .vars.seen }}+dies-must-not-appear'}
  - id: show
    run: 'echo "{{ .vars.seen }} count={{ .vars.count }} skipped={{ .steps.skipped.status }}"'
`})
	code, r := runJSON(t, bin, dir, "vars")
	show, _ := r.Step("show")
	if code != 0 || strings.TrimSpace(show.Output) != "start+ok+tolerated-failed count=3 skipped=skipped" {
		t.Fatalf("code %d, show = %q, error %q", code, show.Output, r.Error)
	}
	if r.Vars["seen"] != "start+ok+tolerated-failed" || r.Vars["count"] != "3" {
		t.Errorf("stored vars = %v", r.Vars)
	}
	// mode=b runs the conditional step and applies its set
	_, r = runJSON(t, bin, dir, "vars", "-p", "mode=b")
	if r.Vars["seen"] != "start+ok+tolerated-failed+skipped" {
		t.Errorf("vars with mode=b = %v", r.Vars)
	}
	// a failure that stops the run leaves the variables as they were
	code, r = runJSON(t, bin, dir, "vars", "-p", "die=yes")
	if code != 1 || r.Vars["seen"] != "start+ok+tolerated-failed" {
		t.Errorf("code %d, vars after a stopping failure = %v", code, r.Vars)
	}
}

// TestWhenMustRenderABoolean: any other text fails the step instead of silently skipping or running it.
func TestWhenMustRenderABoolean(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"when.yaml": `
name: when
params: {cond: {default: "true"}}
steps:
  - {id: gated, when: '{{ .params.cond }}', run: echo ran}
  - {id: after, run: 'echo after-{{ .steps.gated.status }}'}
`})
	for cond, tc := range map[string]struct {
		code   int
		gated  string
		status string
	}{
		"true":  {0, store.Success, "success"},
		"false": {0, store.Skipped, "skipped"},
		"maybe": {1, store.Failed, ""},
	} {
		code, r := runJSON(t, bin, dir, "when", "-p", "cond="+cond)
		gated, _ := r.Step("gated")
		after, _ := r.Step("after")
		if code != tc.code || gated.Status != tc.gated {
			t.Errorf("cond=%s: code %d, gated %s", cond, code, gated.Status)
		}
		if tc.status != "" && strings.TrimSpace(after.Output) != "after-"+tc.status {
			t.Errorf("cond=%s: after = %q", cond, after.Output)
		}
	}
}
