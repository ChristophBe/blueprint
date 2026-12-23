package engine

import (
	"context"
	"errors"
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
