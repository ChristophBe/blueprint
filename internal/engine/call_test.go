package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
	"github.com/ChristophBe/dev-flow/internal/workflow"
)

// resolverOf serves the given workflows by name.
func resolverOf(ws ...workflow.Workflow) func(string) (workflow.Workflow, bool) {
	return func(n string) (workflow.Workflow, bool) {
		for _, w := range ws {
			if w.Name == n {
				return w, true
			}
		}
		return workflow.Workflow{}, false
	}
}

// savedRun returns the last saved snapshot of the run with the given id.
func savedRun(m *memStore, id string) (store.Run, bool) {
	for i := len(m.saves) - 1; i >= 0; i-- {
		if m.saves[i].ID == id {
			return m.saves[i], true
		}
	}
	return store.Run{}, false
}

const calleeYAML = `
name: callee
params: {tag: {required: true}, mode: {default: fast}}
steps:
  - id: one
    run: echo one {{.params.tag}} {{.params.mode}}
  - id: two
    run: echo two
`

func TestCallRunsChildAsSeparateRun(t *testing.T) {
	callee := wf(t, calleeYAML)
	caller := wf(t, `
name: caller
params: {version: {}}
steps:
  - id: build
    call: callee
    with: {tag: "v{{.params.version}}"}
  - id: after
    run: echo got {{.steps.build.output}}
`)
	ex := &fakeExec{out: map[string]string{"echo two": "child-out"}}
	st := &memStore{}
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), caller, map[string]string{"version": "1"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	res := run.Steps[0]
	if res.Output != "child-out" || res.Call == "" || res.CallWorkflow != "callee" {
		t.Errorf("call result = %+v", res)
	}
	child, ok := savedRun(st, res.Call)
	if !ok || child.Workflow != "callee" || child.Status != store.Success || child.ID == run.ID {
		t.Fatalf("child = %+v ok = %v", child, ok)
	}
	if child.Params["tag"] != "v1" || child.Params["mode"] != "fast" { // templated with and default
		t.Errorf("child params = %v", child.Params)
	}
	if got := ex.calls[0].command; got != "echo one v1 fast" {
		t.Errorf("first command = %q", got)
	}
	if got := ex.calls[2].command; got != "echo got child-out" {
		t.Errorf("after = %q", got)
	}
	// the child id is published before the child finishes
	published := false
	for _, s := range st.saves {
		if s.ID == run.ID && s.Steps[0].Call == res.Call && s.Steps[0].Status == store.Running {
			published = true
		}
	}
	if !published {
		t.Error("child run id was not published while the call step was running")
	}
}

func TestCallChildFailure(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: boom, run: fail-me}]")
	ex := &fakeExec{fail: map[string]error{"fail-me": errors.New("exit 1")}}
	caller := wf(t, "name: caller\nsteps:\n  - {id: c, call: callee}\n  - {id: after, run: echo after}")
	st := &memStore{}
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err == nil || run.Status != store.Failed || !strings.Contains(err.Error(), "exit 1") || !strings.Contains(err.Error(), `step "c"`) {
		t.Fatalf("err = %v run = %+v", err, run)
	}
	if run.Steps[0].Status != store.Failed || run.Steps[1].Status != store.Pending || run.Steps[0].Call == "" {
		t.Errorf("steps = %+v", run.Steps)
	}
	if child, _ := savedRun(st, run.Steps[0].Call); child.Status != store.Failed {
		t.Errorf("child = %+v", child)
	}

	caller = wf(t, "name: caller\nsteps:\n  - {id: c, call: callee, allow_failure: true}\n  - {id: after, run: echo after}")
	run, err = Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil || run.Status != store.Success || run.Steps[0].Status != store.Failed || run.Steps[1].Status != store.Success {
		t.Fatalf("allow_failure: err = %v run = %+v", err, run)
	}
}

func TestCallWhenSkips(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo child}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee, when: 'false'}]")
	ex := &fakeExec{}
	run, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil || run.Steps[0].Status != store.Skipped || run.Steps[0].Call != "" || len(ex.calls) != 0 {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
}

func TestCallWithoutResolverOrTarget(t *testing.T) {
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	if _, err := (Engine{Exec: &fakeExec{}, Store: &memStore{}}).Run(context.Background(), caller, nil); err == nil || !strings.Contains(err.Error(), "resolve") {
		t.Errorf("no resolver: %v", err)
	}
	if _, err := (Engine{Exec: &fakeExec{}, Store: &memStore{}, Resolver: resolverOf()}).Run(context.Background(), caller, nil); err == nil || !strings.Contains(err.Error(), "unknown workflow") {
		t.Errorf("unknown: %v", err)
	}
}

// blockExec blocks every command until its ctx is cancelled.
type blockExec struct {
	started chan struct{}
	once    sync.Once
}

func (b *blockExec) Exec(ctx context.Context, _, _ string, _ []string) (string, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return "", ctx.Err()
}

func TestCallCancellationReachesChild(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: slow, run: sleep}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	ex := &blockExec{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	st := &memStore{}
	done := make(chan error, 1)
	go func() {
		_, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(callee)}.Run(ctx, caller, nil)
		done <- err
	}()
	<-ex.started
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the parent did not stop the child")
	}
}

func TestCallDepthCap(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	e := Engine{Exec: &fakeExec{}, Store: &memStore{}, Resolver: resolverOf(callee), depth: maxCallDepth}
	_, err := e.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "nested deeper") {
		t.Errorf("err = %v", err)
	}
	// a hand-built cycle (static validation would reject it) hits the cap
	loop := wf(t, "name: loop\nsteps: [{id: c, call: loop}]")
	_, err = Engine{Exec: &fakeExec{}, Store: &memStore{}, Resolver: resolverOf(loop)}.Run(context.Background(), loop, nil)
	if err == nil || !strings.Contains(err.Error(), "nested deeper") {
		t.Errorf("cycle: %v", err)
	}
}

func TestCallGateInChildIsAnswered(t *testing.T) {
	callee := wf(t, "name: callee\nsteps:\n  - {id: ask, input: 'Name?'}\n  - {id: use, run: 'echo hi {{.steps.ask.output}}'}")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	box := newBox()
	stop := make(chan struct{})
	go func() { // the answer lands after the child cleared a stale one
		for {
			select {
			case <-stop:
				return
			default:
				box.put("ask", store.Answer{Text: "Ada"})
				time.Sleep(time.Millisecond)
			}
		}
	}()
	defer close(stop)
	ex := &fakeExec{}
	run, err := Engine{Exec: ex, Store: &memStore{}, Answers: box, Poll: time.Millisecond, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if len(ex.calls) != 1 || ex.calls[0].command != "echo hi Ada" {
		t.Errorf("calls = %v", ex.calls)
	}
}

func TestCallChildDefersRunInChildScope(t *testing.T) {
	callee := wf(t, `
name: callee
steps:
  - id: d
    defer:
      steps: [{id: cleanup, run: 'cleanup {{.run.status}}'}]
  - id: boom
    run: fail-me
`)
	caller := wf(t, `
name: caller
steps:
  - {id: c, call: callee, allow_failure: true}
  - {id: after, run: echo after}
`)
	ex := &fakeExec{fail: map[string]error{"fail-me": errors.New("exit 1")}}
	run, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	var cmds []string
	for _, c := range ex.calls {
		cmds = append(cmds, c.command)
	}
	// the child's defer runs when the child ends, before the parent continues
	want := []string{"fail-me", "cleanup failed", "echo after"}
	if strings.Join(cmds, "|") != strings.Join(want, "|") {
		t.Errorf("commands = %v, want %v", cmds, want)
	}
}

func TestCallChildGetsParentRunID(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: env}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	var envs [][]string
	ex := &envExec{on: func(env []string) { envs = append(envs, env) }}
	run, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range envs[0] {
		if e == "DEV_FLOW_PARENT_RUN_ID="+run.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("env = %v", envs[0])
	}
}

type envExec struct{ on func([]string) }

func (e *envExec) Exec(_ context.Context, _, _ string, env []string) (string, error) {
	e.on(env)
	return "", nil
}

func TestCallChildErrorKeepsChain(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: slow, run: sleep}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	ex := &blockExec{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(ctx, caller, nil)
		done <- err
	}()
	<-ex.started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false, err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the parent did not stop the child")
	}
	// a deadline keeps its identity too
	tctx, tcancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer tcancel()
	ex = &blockExec{started: make(chan struct{})}
	_, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(tctx, caller, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, context.DeadlineExceeded) = false, err = %v", err)
	}
}

func TestCallWithErrors(t *testing.T) {
	callee := wf(t, calleeYAML)
	run := func(caller string) (*fakeExec, error) {
		ex := &fakeExec{}
		_, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), wf(t, caller), nil)
		return ex, err
	}
	cases := []struct{ name, value, want string }{
		{"render fails", `{{ fail "nope" }}`, "with tag"},
		{"renders empty", `{{ "" }}`, `missing required param "tag"`},
	}
	for _, c := range cases {
		ex, err := run("name: caller\nsteps:\n  - id: c\n    call: callee\n    with:\n      tag: '" + c.value + "'\n")
		if err == nil || !strings.Contains(err.Error(), c.want) || len(ex.calls) != 0 {
			t.Errorf("%s: err = %v calls = %v, want %q", c.name, err, ex.calls, c.want)
		}
	}
	// without Load, ResolveParams is the only check: missing and unknown keys fail at runtime
	_, err := run("name: caller\nsteps: [{id: c, call: callee}]")
	if err == nil || !strings.Contains(err.Error(), `missing required param "tag"`) {
		t.Errorf("missing: %v", err)
	}
	_, err = run("name: caller\nsteps:\n  - id: c\n    call: callee\n    with:\n      tag: x\n      bogus: y\n")
	if err == nil || !strings.Contains(err.Error(), `unknown param "bogus"`) {
		t.Errorf("unknown key: %v", err)
	}
}

func TestCallInLoopAndDefer(t *testing.T) {
	callee := wf(t, "name: callee\nparams:\n  n:\n    default: x\nsteps:\n  - id: a\n    run: 'echo child {{.params.n}}'\n")
	caller := wf(t, `
name: caller
steps:
  - id: l
    loop:
      max: 2
      steps:
        - id: c
          call: callee
          with:
            n: '{{.loop.index}}'
  - id: d
    defer:
      steps:
        - id: cleanup
          call: callee
          with:
            n: end
`)
	ex := &fakeExec{}
	run, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	var cmds []string
	for _, c := range ex.calls {
		cmds = append(cmds, c.command)
	}
	if len(cmds) != 3 || cmds[2] != "echo child end" {
		t.Errorf("commands = %v", cmds)
	}
	ids := map[string]bool{}
	for _, it := range run.Steps[0].Iterations {
		for _, s := range it.Steps {
			if s.Call == "" {
				t.Errorf("loop call step has no child run: %+v", s)
			}
			ids[s.Call] = true
		}
	}
	if len(ids) != 2 {
		t.Errorf("want one child run per iteration, got %v", ids)
	}
	if got := run.Steps[1].Deferred; len(got) != 1 || got[0].Call == "" || got[0].Status != store.Success {
		t.Errorf("deferred = %+v", got)
	}
}

func TestCallChildFailsBeforeFirstSnapshot(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	// saves: 1 parent start, 2 call step running, 3 child start (fails)
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{failOn: 3}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if run.Steps[0].Call != "" {
		t.Errorf("Call published without a snapshot: %+v", run.Steps[0])
	}
}

func TestCallStoreErrorWhilePublishingChild(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	// saves: 1 parent start, 2 call step running, 3 child start, 4 parent publishes the child id (fails)
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{failOn: 4}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v run = %+v", err, run)
	}
}

func TestCallLastOutputOfAllowedFailure(t *testing.T) {
	callee := wf(t, "name: callee\nsteps:\n  - {id: ok, run: echo ok}\n  - {id: bad, run: fail-me, allow_failure: true}")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	ex := &fakeExec{fail: map[string]error{"fail-me": errors.New("exit 1")}}
	run, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil || run.Steps[0].Output != "partial" { // the failed step's output wins
		t.Errorf("output = %q err = %v", run.Steps[0].Output, err)
	}
}

func TestCallShowsChildGate(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: ask, input: 'Name?'}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	box := newBox()
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				box.put("ask", store.Answer{Text: "Ada"})
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	defer close(stop)
	st := &memStore{}
	run, err := Engine{Exec: &fakeExec{}, Store: st, Answers: box, Poll: time.Millisecond, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, s := range st.saves {
		if s.ID == run.ID && s.Steps[0].CallWaiting == "ask: Name?" && s.Steps[0].Status == store.Running {
			seen = true
		}
	}
	if !seen {
		t.Error("the parent step never showed the child's gate")
	}
	if run.Steps[0].CallWaiting != "" {
		t.Errorf("CallWaiting not cleared: %q", run.Steps[0].CallWaiting)
	}
}

func TestCallStoreErrorStopsChildAndKeepsItsFailure(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: slow, run: sleep}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	ex := &blockExec{started: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		// saves: 1 parent start, 2 call step running, 3 child start, 4 parent publishes the child id (fails)
		_, err := Engine{Exec: ex, Store: &memStore{failOn: 4}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
		done <- err
	}()
	select {
	case err := <-done:
		var fatal fatalError
		if err == nil || !errors.As(err, &fatal) || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("err = %v", err)
		}
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "called workflow") {
			t.Errorf("the child's failure was lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a store error did not stop the child")
	}
}

func TestCallChildStoreErrorIsFatal(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	// saves: 1 parent start, 2 call step running, 3 child start, 4 parent publishes
	// the child id, 5 child step running (fails: fatal inside the child)
	st := &memStore{failOn: 5}
	run, err := Engine{Exec: &fakeExec{}, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	var fatal fatalError
	if !errors.As(err, &fatal) {
		t.Fatalf("err = %v, want a fatalError", err)
	}
	if run.Status != store.Running || run.Error != "" { // the run is not marked failed
		t.Errorf("run = %+v", run)
	}
}

func TestCallLimitPerTree(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, fmt.Sprintf("name: caller\nsteps:\n  - id: l\n    loop:\n      max: %d\n      steps: [{id: c, call: callee}]\n", maxCallsPerTree+1))
	ex := &fakeExec{}
	_, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "calls in one call tree") {
		t.Fatalf("err = %v", err)
	}
	if len(ex.calls) != maxCallsPerTree {
		t.Errorf("executed %d child steps, want %d", len(ex.calls), maxCallsPerTree)
	}
}

// An orchestrator that calls a workflow per work item must get past the old cap of 100 calls.
func TestCallLimitAllowsMoreThanOldCap(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps:\n  - id: l\n    loop:\n      max: 150\n      steps: [{id: c, call: callee}]\n")
	ex := &fakeExec{}
	if _, err := (Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}).Run(context.Background(), caller, nil); err != nil {
		t.Fatal(err)
	}
	if len(ex.calls) != 150 {
		t.Errorf("executed %d child steps, want 150", len(ex.calls))
	}
}

// Nesting must not multiply the cap: every child run starts with the budget
// of its caller, not with a fresh one.
func TestCallLimitIsSharedByNestedCalls(t *testing.T) {
	leaf := wf(t, "name: leaf\nsteps: [{id: a, run: echo x}]")
	mid := wf(t, "name: mid\nsteps: [{id: l1, call: leaf}, {id: l2, call: leaf}]")
	caller := wf(t, fmt.Sprintf("name: caller\nsteps:\n  - id: l\n    loop:\n      max: %d\n      steps: [{id: c, call: mid}]\n", maxCallsPerTree))
	ex := &fakeExec{}
	_, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(leaf, mid)}.Run(context.Background(), caller, nil)
	if err == nil || !strings.Contains(err.Error(), "calls in one call tree") {
		t.Fatalf("err = %v", err)
	}
	if len(ex.calls) >= maxCallsPerTree { // each leaf runs one command; calls to mid run none
		t.Errorf("executed %d leaf steps, the whole tree is capped at %d calls", len(ex.calls), maxCallsPerTree)
	}
}

func TestCallChildRecordsParent(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: a, run: echo x}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	st := &memStore{}
	run, err := Engine{Exec: &fakeExec{}, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := savedRun(st, run.Steps[0].Call)
	if child.Parent != run.ID || run.Parent != "" {
		t.Errorf("parent of child = %q (want %q), of root = %q", child.Parent, run.ID, run.Parent)
	}
}

// A value from the parent reaches the child's params byte for byte: it is data
// to the engine, and inserted into the child's shell commands as-is, like any
// param (see docs/TEMPLATES.md "Params and shell commands").
func TestCallWithValueIsPassedVerbatim(t *testing.T) {
	callee := wf(t, "name: callee\nparams: {v: {required: true}}\nsteps: [{id: a, run: 'echo {{.params.v}}'}]")
	caller := wf(t, "name: caller\nsteps:\n  - {id: gen, run: produce}\n  - {id: c, call: callee, with: {v: '{{.steps.gen.output}}'}}")
	evil := `it's"; touch pwned #`
	ex := &fakeExec{out: map[string]string{"produce": evil}}
	st := &memStore{}
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := savedRun(st, run.Steps[1].Call)
	if child.Params["v"] != evil {
		t.Errorf("param = %q, want %q", child.Params["v"], evil)
	}
	if got := ex.calls[1].command; got != "echo "+evil {
		t.Errorf("command = %q", got)
	}
}

// A gate two calls down is shown on every call step above it, so each level
// of a UI can answer it, and is cleared again when the chain finishes.
func TestCallShowsNestedChildGate(t *testing.T) {
	c := wf(t, "name: c\nsteps: [{id: ask, input: 'Name?'}]")
	b := wf(t, "name: b\nsteps: [{id: callc, call: c}]")
	a := wf(t, "name: a\nsteps: [{id: callb, call: b}]")
	box := newBox()
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				box.put("ask", store.Answer{Text: "Ada"})
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	defer close(stop)
	st := &memStore{}
	run, err := Engine{Exec: &fakeExec{}, Store: st, Answers: box, Poll: time.Millisecond, Resolver: resolverOf(b, c)}.Run(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	var seen *store.Gate
	for _, s := range st.saves {
		if s.ID == run.ID && s.Steps[0].CallGate != nil && s.Steps[0].Status == store.Running {
			seen = s.Steps[0].CallGate
		}
	}
	if seen == nil || seen.Step != "ask" || seen.Question != "Name?" || seen.Run == run.ID || seen.Run == run.Steps[0].Call {
		t.Fatalf("a's step shows gate %+v, want the one in the grandchild run", seen)
	}
	if g, ok := savedRunGate(st, seen.Run); ok || run.Steps[0].CallGate != nil {
		t.Errorf("gate not cleared: %+v %v", g, run.Steps[0].CallGate)
	}
}

func savedRunGate(m *memStore, id string) (store.Gate, bool) {
	r, ok := savedRun(m, id)
	if !ok {
		return store.Gate{}, false
	}
	return r.Gate()
}

// When the child is cancelled, the call step fails, keeps the child's id and
// shows no gate; the child's own run says it failed.
func TestCallStepAfterCancelledChild(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: ask, input: 'Name?'}]")
	caller := wf(t, "name: caller\nsteps: [{id: c, call: callee}]")
	st := &memStore{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// the gate is shown (and saved) before the child first looks for an answer
	run, _ := Engine{Exec: &fakeExec{}, Store: st, Answers: cancelOnTake{cancel}, Poll: time.Millisecond, Resolver: resolverOf(callee)}.Run(ctx, caller, nil)
	s := run.Steps[0]
	if run.Status != store.Failed || s.Status != store.Failed || s.CallGate != nil || s.CallWaiting != "" || s.Call == "" {
		t.Errorf("call step = %+v run %s", s, run.Status)
	}
	if child, _ := savedRun(st, s.Call); child.Status != store.Failed {
		t.Errorf("child status = %s", child.Status)
	}
}

// cancelOnTake cancels the run the first time an answer is looked up.
type cancelOnTake struct{ cancel context.CancelFunc }

func (c cancelOnTake) TakeAnswer(string, string) (store.Answer, bool, error) {
	c.cancel()
	return store.Answer{}, false, nil
}
func (cancelOnTake) ClearAnswer(string, string) error { return nil }

func TestLastOutput(t *testing.T) {
	step := func(s, out string) store.StepResult { return store.StepResult{Status: s, Output: out} }
	cases := []struct {
		name  string
		steps []store.StepResult
		want  string
	}{
		{"empty child", nil, ""},
		{"all skipped", []store.StepResult{step(store.Skipped, "a"), step(store.Skipped, "b")}, ""},
		{"all pending", []store.StepResult{step(store.Pending, "a")}, ""},
		{"trailing skipped", []store.StepResult{step(store.Success, "a"), step(store.Skipped, "b")}, "a"},
		{"last executed", []store.StepResult{step(store.Success, "a"), step(store.Success, "b")}, "b"},
	}
	for _, c := range cases {
		if got := lastOutput(store.Run{Steps: c.steps}); got != c.want {
			t.Errorf("%s: lastOutput = %q, want %q", c.name, got, c.want)
		}
	}
}
