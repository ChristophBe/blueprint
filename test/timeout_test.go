package test

import (
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// TestTimeoutCancelsAStep: a step that outlives its timeout fails with a clear error, fast.
func TestTimeoutCancelsAStep(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"slow.yaml": `
name: slow
steps:
  - {id: hang, run: sleep 30, timeout: 300ms}
  - {id: after, run: echo never}
`})
	start := time.Now()
	code, r := runJSON(t, bin, dir, "slow")
	hang, _ := r.Step("hang")
	if code != 1 || r.Status != store.Failed || hang.Status != store.Failed {
		t.Fatalf("code %d, run %s, hang %+v", code, r.Status, hang)
	}
	if !strings.Contains(hang.Error+r.Error, "timeout after 300ms") {
		t.Errorf("error = %q / %q", hang.Error, r.Error)
	}
	if time.Since(start) > 20*time.Second {
		t.Errorf("the timeout did not cancel the command (%s)", time.Since(start))
	}
	if after, _ := r.Step("after"); after.Status != store.Pending {
		t.Errorf("after = %+v", after)
	}
}

// TestTimeoutIsRetried: a timed out attempt is retried like any failure, and the attempt number is stored.
func TestTimeoutIsRetried(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"retry.yaml": `
name: retry
steps:
  - id: flaky
    timeout: 400ms
    retry: {max: 2, delay: 10ms}
    run: 'echo x >> "$BLUEPRINT_RUN_DIR/count"; if [ "$(wc -l < "$BLUEPRINT_RUN_DIR/count")" -lt 3 ]; then sleep 30; fi; echo ok'
`})
	code, r := runJSON(t, bin, dir, "retry")
	flaky, _ := r.Step("flaky")
	if code != 0 || r.Status != store.Success || flaky.Attempt != 3 || strings.TrimSpace(flaky.Output) != "ok" {
		t.Fatalf("code %d, run %s, flaky %+v", code, r.Status, flaky)
	}
}

// TestRetryExhaustedFailsWithTheLastAttempt, and allow_failure judges only the final outcome.
func TestRetryExhaustedFailsWithTheLastAttempt(t *testing.T) {
	bin := build(t)
	for tolerate, wantCode := range map[string]int{"false": 1, "true": 0} {
		dir := projectWith(t, map[string]string{"never.yaml": `
name: never
steps:
  - id: always
    allow_failure: ` + tolerate + `
    retry: {max: 2, delay: 10ms}
    run: 'echo try >> "$BLUEPRINT_RUN_DIR/count"; echo "attempt $(wc -l < "$BLUEPRINT_RUN_DIR/count" | tr -d " ")"; exit 4'
  - id: after
    run: echo after
`})
		code, r := runJSON(t, bin, dir, "never")
		always, _ := r.Step("always")
		after, _ := r.Step("after")
		if code != wantCode || always.Status != store.Failed || always.Attempt != 3 || strings.TrimSpace(always.Output) != "attempt 3" {
			t.Errorf("allow_failure=%s: code %d, always %+v", tolerate, code, always)
		}
		if (tolerate == "true") != (after.Status == store.Success) {
			t.Errorf("allow_failure=%s: after = %+v", tolerate, after)
		}
	}
}

// TestBackoffWaitsBetweenAttempts uses lower bounds only: a slow machine must not fail the test.
func TestBackoffWaitsBetweenAttempts(t *testing.T) {
	bin := build(t)
	for name, tc := range map[string]struct {
		backoff string
		min     time.Duration // delays before attempts 2, 3, 4
	}{
		"fixed":       {"fixed", 3 * 150 * time.Millisecond},
		"linear":      {"linear", (1 + 2 + 3) * 150 * time.Millisecond},
		"exponential": {"exponential", (1 + 2 + 4) * 150 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			dir := projectWith(t, map[string]string{"b.yaml": `
name: b
steps:
  - id: fail
    run: exit 1
    retry: {max: 3, delay: 150ms, backoff: ` + tc.backoff + `}
`})
			start := time.Now()
			code, r := runJSON(t, bin, dir, "b")
			fail, _ := r.Step("fail")
			if code != 1 || fail.Attempt != 4 {
				t.Fatalf("code %d, fail %+v", code, fail)
			}
			if took := time.Since(start); took < tc.min {
				t.Errorf("%s backoff took %s, want at least %s", tc.backoff, took, tc.min)
			}
		})
	}
}

// TestRetryOfACallStartsAFreshChild: every attempt is its own stored run, the step points to the last.
func TestRetryOfACallStartsAFreshChild(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{
		"flaky_child.yaml": `
name: flaky_child
steps:
  - id: try
    run: 'echo x >> "{{.run.dir}}/../../tries"; test "$(wc -l < "{{.run.dir}}/../../tries")" -ge 3 && echo recovered'
`,
		"caller.yaml": `
name: caller
steps:
  - id: c
    call: flaky_child
    retry: {max: 3, delay: 10ms}
`})
	code, r := runJSON(t, bin, dir, "caller")
	c, _ := r.Step("c")
	if code != 0 || c.Attempt != 3 || strings.TrimSpace(c.Output) != "recovered" {
		t.Fatalf("code %d, c %+v, error %q", code, c, r.Error)
	}
	_, out, _ := exec1(t, bin, dir, "runs")
	if n := strings.Count(out, "flaky_child"); n != 3 {
		t.Errorf("%d child runs stored, want 3:\n%s", n, out)
	}
	if got := readRun(t, dir, c.Call); got.Status != store.Success {
		t.Errorf("the step must point at the last child: %+v", got)
	}
}

// TestTimeoutAndRetryAreCheckedWhenLoading rejects them where they do not apply.
func TestTimeoutAndRetryAreCheckedWhenLoading(t *testing.T) {
	bin := build(t)
	for name, step := range map[string]string{
		"bad duration":        "{id: x, run: echo, timeout: soon}",
		"retry max too large": "{id: x, run: echo, retry: {max: 99}}",
		"unknown backoff":     "{id: x, run: echo, retry: {max: 1, backoff: random}}",
		"retry on a gate":     "{id: x, input: question, retry: {max: 1}}",
		"timeout on a wait":   "{id: x, wait: 1s, timeout: 5s}",
	} {
		t.Run(name, func(t *testing.T) {
			dir := projectWith(t, map[string]string{"a.yaml": "name: a\nsteps: [" + step + "]\n"})
			if code, _, errOut := exec1(t, bin, dir, "run", "a"); code == 0 || errOut == "" {
				t.Errorf("code %d, stderr %q: accepted", code, errOut)
			}
		})
	}
}
