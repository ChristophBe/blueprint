package engine

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestMaxLargerThanStepsRunsAll(t *testing.T) {
	wait := barrier(2)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) { return "", wait(ctx) }}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      max: 50
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}

// A cancelled branch whose executor reports something other than
// context.Canceled (a killed process) must not show up in the error.
func TestParallelCancelNoiseIsDropped(t *testing.T) {
	// With allow_failure the slow branch's kill error is swallowed by the step
	// itself, without it the error is dropped as cancellation fallout; either
	// way only the real failure may show up in the block's error.
	for _, allow := range []string{"", ", allow_failure: true"} {
		started := make(chan struct{})
		ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
			switch c {
			case "slow":
				close(started)
				<-ctx.Done()
				return "", exec.Command("sh", "-c", "kill -9 $$").Run() // a really killed process
			case "boom":
				<-started
				return "", errors.New("exploded")
			}
			return "", nil
		}}
		run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: slow`+allow+`}
        - {id: b, run: boom}
`)
		if err == nil || !strings.Contains(err.Error(), "exploded") || strings.Contains(err.Error(), "killed") {
			t.Fatalf("allow %q: err = %v", allow, err)
		}
		if run.Steps[0].Status != store.Failed || run.Steps[0].Branches[0].Status != store.Failed {
			t.Errorf("allow %q: p = %+v", allow, run.Steps[0])
		}
	}
}

func TestJoinBranchErrors(t *testing.T) {
	realErr, noise := errors.New("real"), errors.New("noise")
	disk := fatalError{err: errors.New("disk")}
	tests := []struct {
		name    string
		errs    []error
		cascade []bool
		want    string // "" means no error
		not     string
	}{
		{"none", []error{nil, nil}, []bool{false, false}, "", ""},
		{"cause outranks fallout", []error{realErr, noise}, []bool{false, true}, "real", "noise"},
		{"only fallout stays", []error{nil, noise}, []bool{false, true}, "noise", ""},
		{"causes are joined", []error{realErr, errors.New("other")}, []bool{false, false}, "other", ""},
		{"fatal outranks", []error{realErr, disk}, []bool{false, false}, "disk", "real"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := joinBranchErrors(tt.errs, tt.cascade)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if tt.not != "" && strings.Contains(err.Error(), tt.not) {
				t.Errorf("err = %v contains %q", err, tt.not)
			}
		})
	}
}

func TestParallelWhen(t *testing.T) {
	ex := &syncExec{}
	run, err := runParallel(t, ex, `
name: w
vars: {go: "no"}
steps:
  - id: skipped
    when: '{{eq .vars.go "yes"}}'
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
  - id: p
    parallel:
      steps:
        - {id: c, run: three, when: '{{eq .vars.go "yes"}}'}
        - {id: d, run: four}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if run.Steps[0].Status != store.Skipped || ex.ran("one") || ex.ran("two") {
		t.Errorf("block with false when ran: %+v cmds %v", run.Steps[0], ex.cmds)
	}
	p := run.Steps[1]
	if p.Branches[0].Status != store.Skipped || p.Branches[1].Status != store.Success || ex.ran("three") || p.Status != store.Success {
		t.Errorf("p = %+v", p)
	}
}

func TestParallelSetNotAppliedWhenBranchFails(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "bad" {
			return "", errors.New("nope")
		}
		return "v", nil
	}}
	run, err := runParallel(t, ex, `
name: w
vars: {all: "unset"}
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: bad}
        - {id: b, run: good}
    set: {all: '{{.steps.b.output}}'}
`)
	if err == nil || run.Vars["all"] != "unset" {
		t.Fatalf("vars = %v err = %v", run.Vars, err)
	}
}

func TestParallelAllowFailureOnBlock(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "bad" {
			return "", errors.New("nope")
		}
		return "", nil
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    allow_failure: true
    parallel:
      steps:
        - {id: a, run: bad}
        - {id: b, run: good}
  - {id: after, run: after}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if run.Steps[0].Status != store.Failed || !ex.ran("after") {
		t.Errorf("p = %+v cmds = %v", run.Steps[0], ex.cmds)
	}
}

func TestParallelNestedAndInLoop(t *testing.T) {
	wait := barrier(3)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "x" || c == "y" || c == "z" {
			if err := wait(ctx); err != nil {
				return "", err
			}
		}
		return "out-" + c, nil
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: outer
    parallel:
      steps:
        - id: inner
          parallel:
            steps:
              - {id: x, run: x}
              - {id: y, run: y}
        - {id: z, run: z}
  - id: l
    loop:
      max: 2
      steps:
        - id: lp
          parallel:
            steps:
              - {id: m, run: m}
              - {id: n, run: n}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	paths := map[string]bool{}
	for _, row := range run.Rows() {
		paths[row.Path] = true
	}
	for _, want := range []string{"outer/parallel/inner/parallel/x", "outer/parallel/inner/parallel/y", "outer/parallel/z", "l/2/lp/parallel/m", "l/2/lp/parallel/n"} {
		if !paths[want] {
			t.Errorf("missing row %q in %v", want, paths)
		}
	}
	if r, ok := run.Step("y"); !ok || r.Output != "out-y" {
		t.Errorf("Step(y) = %+v %v", r, ok)
	}
}

// Both branches wait for a human at once; each gate is visible in the
// snapshots and can be answered independently, in any order.
func TestParallelTwoGatesWaitAtOnce(t *testing.T) {
	box := newBox()
	var mu sync.Mutex
	bothWaiting := false
	e := Engine{Exec: &syncExec{}, Store: &syncStore{}, Answers: box, Poll: time.Millisecond}
	e.OnUpdate = func(r store.Run) {
		var waiting []string
		for _, row := range r.Rows() {
			if row.Step.Status == store.Waiting {
				waiting = append(waiting, row.Step.ID)
			}
		}
		if len(waiting) == 2 {
			mu.Lock()
			first := !bothWaiting
			bothWaiting = true
			mu.Unlock()
			if first {
				go func() { // answer the second gate first
					box.put("q2", store.Answer{Text: "two", Approved: true})
					box.put("q1", store.Answer{Text: "one", Approved: true})
				}()
			}
		}
	}
	run, err := e.Run(context.Background(), wf(t, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: q1, input: 'first?'}
        - {id: q2, input: 'second?'}
`), nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !bothWaiting {
		t.Error("the two gates never waited at the same time")
	}
	q1, _ := run.Step("q1")
	q2, _ := run.Step("q2")
	if q1.Output != "one" || q2.Output != "two" {
		t.Errorf("answers = %q %q", q1.Output, q2.Output)
	}
}

// Many branches render and finish while a set on the block and on later steps
// reads the vars; meant to be run with -race.
func TestParallelRenderUnderConcurrentSettles(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) { return "o-" + c, nil }}
	run, err := runParallel(t, ex, `
name: w
vars: {v: "0"}
steps:
  - id: l
    loop:
      max: 5
      steps:
        - id: p
          parallel:
            steps:
              - {id: a, run: 'a {{.vars.v}} {{.loop.index}}'}
              - {id: b, run: 'b {{.vars.v}} {{.loop.index}}'}
              - {id: c, run: 'c {{.vars.v}} {{.loop.index}}'}
              - {id: d, run: 'd {{.vars.v}} {{.loop.index}}'}
          set: {v: '{{.steps.a.output}}'}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
}
