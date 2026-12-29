package engine

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristophBe/blueprint/internal/store"
)

// syncExec is a goroutine-safe Executor; fn decides what a command does.
type syncExec struct {
	mu    sync.Mutex
	cmds  []string
	fn    func(ctx context.Context, command string) (string, error)
	order []string // commands in the order they started
}

func (s *syncExec) Exec(ctx context.Context, command, _ string, _ []string) (string, error) {
	s.mu.Lock()
	s.cmds = append(s.cmds, command)
	s.order = append(s.order, command)
	s.mu.Unlock()
	if s.fn == nil {
		return "", nil
	}
	return s.fn(ctx, command)
}

// started returns a copy of the commands in the order they started.
func (s *syncExec) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.order)
}

func (s *syncExec) ran(command string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cmds {
		if c == command {
			return true
		}
	}
	return false
}

// syncStore is a goroutine-safe Saver (called runs save concurrently).
type syncStore struct {
	noResume
	mu    sync.Mutex
	saves []store.Run
}

func (m *syncStore) Save(r store.Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves = append(m.saves, r)
	return nil
}
func (m *syncStore) SaveOwned(r store.Run, _ string) error { return m.Save(r) }

func (m *syncStore) Dir(id string) string { return "/runs/" + id }

func (m *syncStore) Touch(string) error { return nil }

// barrier blocks each caller until n callers have arrived, or fails after a timeout.
func barrier(n int) func(ctx context.Context) error {
	var mu sync.Mutex
	arrived := 0
	all := make(chan struct{})
	return func(ctx context.Context) error {
		mu.Lock()
		arrived++
		if arrived == n {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
			return nil
		case <-ctx.Done():
			select {
			case <-all: // everyone arrived: select picks at random when both are ready
				return nil
			default:
				return ctx.Err()
			}
		case <-time.After(5 * time.Second):
			return errors.New("barrier timeout: branches do not run concurrently")
		}
	}
}

func runParallel(t *testing.T, ex Executor, yaml string) (store.Run, error) {
	t.Helper()
	return Engine{Exec: ex, Store: &syncStore{}}.Run(context.Background(), wf(t, yaml), nil)
}

func TestParallelRunsBranchesConcurrently(t *testing.T) {
	wait := barrier(2)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if err := wait(ctx); err != nil {
			return "", err
		}
		return "out-" + c, nil
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
  - {id: after, run: 'done {{.steps.a.output}} {{.steps.b.output}}'}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	p := run.Steps[0]
	if p.Status != store.Success || len(p.Branches) != 2 {
		t.Fatalf("parallel result = %+v", p)
	}
	if p.Branches[0].ID != "a" || p.Branches[0].Output != "out-one" || p.Branches[1].ID != "b" || p.Branches[1].Output != "out-two" {
		t.Errorf("branches = %+v", p.Branches)
	}
	if !ex.ran("done out-one out-two") {
		t.Errorf("later step did not see branch outputs: %v", ex.cmds)
	}
	if r, ok := run.Step("b"); !ok || r.Output != "out-two" {
		t.Errorf("Step(b) = %+v %v", r, ok)
	}
	if len(run.Rows()) != 4 {
		t.Errorf("rows = %d, want 4", len(run.Rows()))
	}
}

func TestParallelMaxSerialisesBranches(t *testing.T) {
	var mu sync.Mutex
	active, peak := 0, 0
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		mu.Lock()
		active++
		peak = max(peak, active)
		mu.Unlock()
		runtime.Gosched() // give a (wrongly) concurrent branch the chance to overlap
		mu.Lock()
		active--
		mu.Unlock()
		return "", nil
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      max: 1
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
        - {id: c, run: three}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if peak != 1 || strings.Join(ex.started(), ",") != "one,two,three" {
		t.Errorf("peak = %d order = %v", peak, ex.started())
	}
}

// TestParallelMaxLimitsConcurrency is deterministic: the barrier proves that two
// branches do run at the same time, and the counter proves that a third never does.
func TestParallelMaxLimitsConcurrency(t *testing.T) {
	var mu sync.Mutex
	active, over := 0, 0
	wait := barrier(2)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		mu.Lock()
		active++
		if active > 2 {
			over++
		}
		mu.Unlock()
		defer func() { mu.Lock(); active--; mu.Unlock() }()
		return "", wait(ctx)
	}}
	_, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      max: 2
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
        - {id: c, run: three}
        - {id: d, run: four}
`)
	if err != nil || over != 0 {
		t.Fatalf("over = %d err = %v", over, err)
	}
}

func TestParallelFailureCancelsSiblings(t *testing.T) {
	started := make(chan struct{})
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		switch c {
		case "slow":
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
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
      max: 2
      steps:
        - {id: a, run: slow}
        - {id: b, run: boom}
        - {id: c, run: never}
  - {id: after, run: after}
`)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if !strings.Contains(err.Error(), `"b"`) || !strings.Contains(err.Error(), "exploded") || strings.Contains(err.Error(), "canceled") {
		t.Errorf("error = %v", err)
	}
	p := run.Steps[0]
	got := []string{p.Branches[0].Status, p.Branches[1].Status, p.Branches[2].Status}
	want := []string{store.Failed, store.Failed, store.Skipped}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("branch statuses = %v, want %v", got, want)
			break
		}
	}
	if p.Status != store.Failed || run.Steps[1].Status != store.Pending || ex.ran("never") || ex.ran("after") {
		t.Errorf("p = %s after = %s cmds = %v", p.Status, run.Steps[1].Status, ex.cmds)
	}
}

func TestParallelAllowFailureBranch(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "bad" {
			return "partial", errors.New("nope")
		}
		return "ok", nil
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: bad, allow_failure: true}
        - {id: b, run: good}
`)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	p := run.Steps[0]
	if p.Status != store.Success || p.Branches[0].Status != store.Failed || p.Branches[1].Status != store.Success || p.Branches[1].Output != "ok" {
		t.Errorf("p = %+v", p)
	}
}

func TestParallelContextCancellationStopsBranches(t *testing.T) {
	arrived := make(chan struct{}, 2)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		arrived <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-arrived
		<-arrived
		cancel()
	}()
	run, err := Engine{Exec: ex, Store: &syncStore{}}.Run(ctx, wf(t, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
`), nil)
	if !errors.Is(err, context.Canceled) || run.Status != store.Stopped {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	for _, b := range run.Steps[0].Branches {
		if b.Status != store.Failed {
			t.Errorf("branch %s = %s", b.ID, b.Status)
		}
	}
}

func TestParallelDeferInLoopBranchRuns(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "work" {
			return "", errors.New("failed")
		}
		return "", nil
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - id: seq
          loop:
            max: 1
            steps:
              - id: cleanup
                defer:
                  steps: [{id: clean, run: cleanup}]
              - {id: work, run: work}
        - {id: other, run: other}
`)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if !ex.ran("cleanup") {
		t.Errorf("deferred cleanup did not run: %v", ex.cmds)
	}
}

func TestParallelGateAnsweredWhileOtherBranchRuns(t *testing.T) {
	box := newBox()
	release := make(chan struct{})
	started := make(chan struct{})
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "long" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(5 * time.Second):
				return "", errors.New("gate was never answered")
			}
		}
		return "", nil
	}}
	var once sync.Once
	e := Engine{Exec: ex, Store: &syncStore{}, Answers: box, Poll: time.Millisecond}
	e.OnUpdate = func(r store.Run) {
		if w, ok := r.Waiting(); ok {
			once.Do(func() {
				go func() {
					// answer only once the other branch is running, so the gate
					// is proven to wait while it runs
					<-started
					box.put(w.ID, store.Answer{Text: "yes"})
					time.Sleep(20 * time.Millisecond)
					close(release)
				}()
			})
		}
	}
	run, err := e.Run(context.Background(), wf(t, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: l, run: long}
        - {id: q, input: 'sure?'}
`), nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if q, _ := run.Step("q"); q.Output != "yes" {
		t.Errorf("answer = %+v", q)
	}
}

func TestParallelCallsRunAsSeparateRuns(t *testing.T) {
	callee := wf(t, `
name: callee
params: {tag: {required: true}}
steps:
  - {id: one, run: 'work {{.params.tag}}'}
`)
	wait := barrier(2)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if strings.HasPrefix(c, "work") {
			if err := wait(ctx); err != nil {
				return "", err
			}
		}
		return "out " + c, nil
	}}
	st := &syncStore{}
	run, err := Engine{Exec: ex, Store: st, Resolver: resolverOf(callee)}.Run(context.Background(), wf(t, `
name: caller
steps:
  - id: p
    parallel:
      steps:
        - {id: x, call: callee, with: {tag: X}}
        - {id: y, call: callee, with: {tag: Y}}
`), nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	b := run.Steps[0].Branches
	if b[0].Call == "" || b[1].Call == "" || b[0].Call == b[1].Call {
		t.Fatalf("child run ids = %q %q", b[0].Call, b[1].Call)
	}
	if b[0].Output != "out work X" || b[1].Output != "out work Y" {
		t.Errorf("outputs = %q %q", b[0].Output, b[1].Output)
	}
	for _, id := range []string{b[0].Call, b[1].Call} {
		st.mu.Lock()
		var last store.Run
		for _, s := range st.saves {
			if s.ID == id {
				last = s
			}
		}
		st.mu.Unlock()
		if last.Status != store.Success || last.Parent != run.ID {
			t.Errorf("child %s = %+v", id, last)
		}
	}
}

func TestParallelSetOnBlockAppliesAfterJoin(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) { return "v-" + c, nil }}
	run, err := runParallel(t, ex, `
name: w
vars: {all: ""}
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
    set: {all: '{{.steps.a.output}}+{{.steps.b.output}}'}
`)
	if err != nil || run.Vars["all"] != "v-one+v-two" {
		t.Fatalf("vars = %v err = %v", run.Vars, err)
	}
}

func TestParallelStoreErrorOutranksStepErrors(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) { return "", errors.New("x") }}
	// fails as soon as a branch has ended, whatever the order of the saves
	ms := &failingStore{failWhen: func(r store.Run) bool {
		return len(r.Steps) > 0 && slices.ContainsFunc(r.Steps[0].Branches, func(b store.StepResult) bool { return b.Status == store.Failed })
	}}
	_, err := Engine{Exec: ex, Store: ms}.Run(context.Background(), wf(t, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
`), nil)
	var fatal fatalError
	if !errors.As(err, &fatal) {
		t.Fatalf("err = %v, want a store error", err)
	}
}

// failingStore fails every save of a run for which failWhen holds.
type failingStore struct {
	noResume
	failWhen func(store.Run) bool
}

func (m *failingStore) Save(r store.Run) error {
	if m.failWhen(r) {
		return errors.New("disk full")
	}
	return nil
}
func (m *failingStore) SaveOwned(r store.Run, _ string) error { return m.Save(r) }

func (m *failingStore) Dir(id string) string { return "/runs/" + id }

func (m *failingStore) Touch(string) error { return nil }

// TestParallelCancelBetweenLaunchesFails: with max 1 the first branch succeeds,
// the parent context is cancelled, and the unstarted branch is skipped. The
// block must not report success then.
func TestParallelCancelBetweenLaunchesFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ex := &syncExec{fn: func(_ context.Context, c string) (string, error) {
		if c == "one" {
			cancel()
		}
		return "", nil
	}}
	run, err := Engine{Exec: ex, Store: &syncStore{}}.Run(ctx, wf(t, `
name: w
steps:
  - id: p
    parallel:
      max: 1
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
`), nil)
	if !errors.Is(err, context.Canceled) || run.Status == store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if ex.ran("two") || run.Steps[0].Status == store.Success || run.Steps[0].Branches[1].Status != store.Skipped {
		t.Errorf("p = %+v", run.Steps[0])
	}
}

// TestParallelPanicInBranchBecomesError: a panicking branch fails the block
// instead of killing the process.
func TestParallelPanicInBranchBecomesError(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if c == "boom" {
			panic("kaboom")
		}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	run, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: slow}
        - {id: b, run: boom}
`)
	if err == nil || !strings.Contains(err.Error(), "kaboom") || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("error should be one line: %q", err)
	}
	if b := run.Steps[0].Branches[1]; b.Status != store.Failed {
		t.Errorf("panicking branch = %s, want failed", b.Status)
	}
	if len(run.Warnings) == 0 || !strings.Contains(run.Warnings[0], "kaboom") {
		t.Errorf("warnings = %v", run.Warnings)
	}
}

// TestParallelExternalCancelReportsOnce: ctrl+c cancels every branch; the block
// reports the cancellation once instead of joining one error per branch.
func TestParallelExternalCancelReportsOnce(t *testing.T) {
	arrived := make(chan struct{}, 3)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		arrived <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for range 3 {
			<-arrived
		}
		cancel()
	}()
	_, err := Engine{Exec: ex, Store: &syncStore{}}.Run(ctx, wf(t, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
        - {id: c, run: three}
`), nil)
	if !errors.Is(err, context.Canceled) || strings.Count(err.Error(), "canceled") != 1 {
		t.Errorf("err = %v", err)
	}
}

// TestParallelTwoRealFailuresBothReported: failures for their own reasons are
// never dropped as cascade, however close together they happen. The barrier
// makes both branches run before either fails: otherwise the first failure
// could cancel the block before the second branch was launched.
func TestParallelTwoRealFailuresBothReported(t *testing.T) {
	wait := barrier(2)
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) {
		if err := wait(ctx); err != nil {
			return "", err
		}
		return "", errors.New("bad " + c)
	}}
	_, err := runParallel(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: a, run: one}
        - {id: b, run: two}
`)
	if err == nil || !strings.Contains(err.Error(), "bad one") || !strings.Contains(err.Error(), "bad two") {
		t.Errorf("err = %v", err)
	}
}

// TestParallelGateCancelledWhenSiblingFails: a branch waiting at a gate ends
// cleanly when a sibling fails.
func TestParallelGateCancelledWhenSiblingFails(t *testing.T) {
	ex := &syncExec{fn: func(ctx context.Context, c string) (string, error) { return "", errors.New("exploded") }}
	e := Engine{Exec: ex, Store: &syncStore{}, Answers: noAnswers{}, Poll: time.Millisecond}
	run, err := e.Run(context.Background(), wf(t, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: ask, input: "q?"}
        - {id: bad, run: boom}
`), nil)
	if err == nil || run.Status != store.Failed {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if st := run.Steps[0].Branches[0].Status; st != store.Failed && st != store.Skipped {
		t.Errorf("gate branch = %s", st)
	}
	if _, ok := run.Waiting(); ok {
		t.Error("run still has a waiting step")
	}
}

type noAnswers struct{}

func (noAnswers) TakeAnswer(string, string) (store.Answer, bool, error) {
	return store.Answer{}, false, nil
}
func (noAnswers) ClearAnswer(string, string) error { return nil }
