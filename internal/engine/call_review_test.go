package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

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
	run := func(caller string) (error, *fakeExec) {
		ex := &fakeExec{}
		_, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), wf(t, caller), nil)
		return err, ex
	}
	cases := []struct{ name, value, want string }{
		{"render fails", `{{ fail "nope" }}`, "with tag"},
		{"renders empty", `{{ "" }}`, `missing required param "tag"`},
	}
	for _, c := range cases {
		err, ex := run("name: caller\nsteps:\n  - id: c\n    call: callee\n    with:\n      tag: '" + c.value + "'\n")
		if err == nil || !strings.Contains(err.Error(), c.want) || len(ex.calls) != 0 {
			t.Errorf("%s: err = %v calls = %v, want %q", c.name, err, ex.calls, c.want)
		}
	}
	// without Load, ResolveParams is the only check: missing and unknown keys fail at runtime
	err, _ := run("name: caller\nsteps: [{id: c, call: callee}]")
	if err == nil || !strings.Contains(err.Error(), `missing required param "tag"`) {
		t.Errorf("missing: %v", err)
	}
	err, _ = run("name: caller\nsteps:\n  - id: c\n    call: callee\n    with:\n      tag: x\n      bogus: y\n")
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
