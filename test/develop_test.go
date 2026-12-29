package test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// The fake tools are steered by env vars (see withCI): REVIEW_BREAKS, FIX_TESTS,
// FAIL_ISSUE=<n> (with FIX_TESTS=1: the develop run of issue #n cannot fix its
// tests; it matches the line "Body <n>", the body the issue tests give that issue,
// never when unset), ISSUES_JSON (what the fake `gh issue list` prints; the issue
// tests always set it) and ISSUES_FAIL=1 (the fake `gh issue list` exits with an error).
const fakeClaude = `#!/bin/sh
prompt=$(cat)
echo "$*" >> "$FAKE_DIR/claude-args.log"
case "$prompt" in
  *"Write the commit message for the staged diff"*)
      files=$(echo "$prompt" | sed -n 's/^+++ b\///p' | tr '\n' ' ')
      hint=$(echo "$prompt" | sed -n 's/^This commit is: //p' | head -1)
      case "$hint" in
        *"human hint"*"tests"*|*"tests"*"human hint"*) subject="repair tests with a human hint" ;;
        *"human hint"*) subject="repair CI with a human hint" ;;
        *"implementation"*) subject="add greeting file" ;;
        *"review"*) subject="handle review findings" ;;
        *"simplification"*) subject="simplify the greeting" ;;
        *"failing tests"*) subject="repair failing tests" ;;
        *) subject="repair failing CI checks" ;;
      esac
      # the body quotes the task (issue text) like a real agent may; JSON-escaped, so quotes, $(...) and DEVFLOW_EOF reach the commit step as data
      task=$(echo "$prompt" | sed -n 's/^Task: //p' | head -1 | sed 's/\\/\\\\/g; s/"/\\"/g')
      printf '{"type": "FIX", "scope": "Greet!", "subject": "%s.", "body": "Changes in: %s\\nTask: %s"}\n' "$subject" "$files" "$task" ;;
  *"planning a change"*)
      np=$(cat "$FAKE_DIR/plans" 2>/dev/null || echo 0); np=$((np+1)); echo "$np" > "$FAKE_DIR/plans" # every draft differs
      case "$prompt" in
        *"Feedback to address"*) echo "1. create greet.txt (draft $np, revised: $(echo "$prompt" | sed -n '/Feedback to address/{n;p;}'))" ;;
        *) echo "1. create greet.txt (draft $np)" ;;
      esac ;;
  *"short kebab-case"*) printf 'Sure, here it is: {"branch": "Add Greeting!!", "type": "feat", "scope": "greeting", "subject": "add greeting feature.", "summary": "Greeting feature", "title": "feat(greeting): add greeting feature"}\n' ;;
  *"Implement this task"*) echo hello > greet.txt; [ "$REVIEW_BREAKS" = 1 ] && touch ok.txt; echo implemented ;;
  *"checks of the pull request"*) echo "ci fix" >> greet.txt; echo "fixed ci" ;;
  *"A human gave this hint"*) touch ok.txt; echo "applied the hint" ;;
  *"fails in the current directory"*)
      if [ "$FIX_TESTS" = "1" ] && ! { [ -n "$FAIL_ISSUE" ] && printf '%s\n' "$prompt" |grep -q "^Body $FAIL_ISSUE\$"; }; then touch ok.txt; echo "fixed the tests"; else echo "could not fix"; fi ;;
  *"A code review found issues"*) echo "reviewed" >> greet.txt; [ "$REVIEW_BREAKS" = 1 ] && rm -f ok.txt; echo addressed ;;
  *"Review this change"*)
      n=$(cat "$FAKE_DIR/reviews" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$FAKE_DIR/reviews"
      if [ "$n" -ge "$APPROVE_AT" ]; then echo '{"verdict": "approved", "issues": []}'; else echo '{"verdict": "changes_requested", "issues": ["add docs"]}'; fi ;;
  *"Review the tests of this change"*) echo '{"verdict": "approved", "issues": []}' ;;
  *"architecture and coding standards"*)
      if [ "$ARCH_BREAKS" = 1 ]; then printf '%s\n' '{"verdict": "changes_requested", "issues": ["engine imports ui '"'"'q'"'"' $(touch injected) DEVFLOW_EOF"]}'; else echo '{"verdict": "approved", "issues": []}'; fi ;;
  *"Write a pull request description"*) printf '%s\n' "$prompt" ;;
esac
`

const fakeGH = `#!/bin/sh
echo "$@" >> "$FAKE_DIR/gh.log"
{ printf '%s\n' "$@"; echo '--'; } >> "$FAKE_DIR/gh-argv.log" # one argument per line, a call ends with --
case "$1 $2" in
  "auth status") exit 0 ;;
  "pr checks")
    if [ "$CI_NONE" = 1 ]; then echo "no checks reported on the '$3' branch"; exit 1; fi
    case "$*" in
      *--watch*)
        n=$(cat "$FAKE_DIR/ci-watch" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$FAKE_DIR/ci-watch"
        if [ "$n" -le "${CI_RED_UNTIL:-0}" ]; then echo "lint  fail  1m"; exit 1; fi
        echo "all checks passed"; exit 0 ;;
    esac
    echo "checks registered"; exit 0 ;;
  "issue list")
    if [ "$ISSUES_FAIL" = 1 ]; then echo "gh: HTTP 502" >&2; exit 1; fi
    printf '%s\n' "$ISSUES_JSON"; exit 0 ;;
  "run list") echo 4242; exit 0 ;;
  "run view") echo "lint: errcheck: unchecked error in x.go"; exit 0 ;;
esac
prev=""; head=""
for a in "$@"; do
  [ "$prev" = "--head" ] && head=$a
  if [ "$prev" = "--body-file" ]; then cp "$a" "$FAKE_DIR/pr-body.md"; cp "$a" "$FAKE_DIR/pr-body-$(echo "$head" | tr / _).md"; fi
  prev=$a
done
echo "Creating pull request for the branch"
echo "https://github.com/example/repo/pull/7"
`

// devProject is a real git repo with a bare "origin", the real develop workflow and fake claude/gh tools.
type devProject struct {
	t      *testing.T
	bin    string
	dir    string // working checkout
	origin string // bare remote
	fake   string // logs and state of the fake tools
	env    []string
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newDevProject(t *testing.T, approveAt, fixTests string) *devProject {
	t.Helper()
	root := t.TempDir()
	p := &devProject{t: t, bin: build(t), dir: filepath.Join(root, "work"), origin: filepath.Join(root, "origin.git"), fake: filepath.Join(root, "fake")}
	tools := filepath.Join(root, "tools")
	for _, d := range []string{p.dir, p.origin, p.fake, tools, filepath.Join(p.dir, ".dev-flow", "workflows")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{"claude": fakeClaude, "gh": fakeGH} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		".gitignore": ".dev-flow/runs/\n",
		"Makefile":   "test:\n\t@test -f ok.txt || { echo 'ok.txt is missing'; exit 1; }\n",
	}
	for _, name := range []string{"develop", "commit", "develop-issues"} { // develop calls commit
		wf, err := os.ReadFile("../.dev-flow/workflows/" + name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		files[".dev-flow/workflows/"+name+".yaml"] = string(wf)
	}
	git(t, p.origin, "init", "--bare", "-b", "main")
	git(t, p.dir, "init", "-b", "main")
	for k, v := range map[string]string{"user.name": "Test", "user.email": "t@example.com", "commit.gpgsign": "false"} {
		git(t, p.dir, "config", k, v)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, p.dir, "add", "-A")
	git(t, p.dir, "commit", "-m", "initial")
	git(t, p.dir, "remote", "add", "origin", p.origin)
	git(t, p.dir, "push", "-u", "origin", "main")

	p.env = append(os.Environ(), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_DIR="+p.fake, "DEV_FLOW_CI_POLL=0", "APPROVE_AT="+approveAt, "FIX_TESTS="+fixTests)
	return p
}

// answer is what a human replies to a gate.
type answer struct {
	text   string
	reject bool
}

// run executes `dev-flow run develop` and returns the exit code and the stored run.
// Gates are answered like a human would from a second terminal (`dev-flow pending` / `dev-flow answer`):
// the next entry of answers[step], or approve (approve steps) / empty (input steps) when the list is used up.
func (p *devProject) run(answers map[string][]answer) (int, store.Run) {
	return p.execute(answers, "run", "develop", "--json", "-p", "prompt=Add a greeting")
}

// runWorkflow is run for any workflow; args are the flags after its name.
func (p *devProject) runWorkflow(answers map[string][]answer, name string, args ...string) (int, store.Run) {
	return p.execute(answers, append([]string{"run", name, "--json"}, args...)...)
}

// execute runs dev-flow with args (a `run` or `resume` command printing the run
// as JSON) and answers its gates, see run.
func (p *devProject) execute(answers map[string][]answer, args ...string) (int, store.Run) {
	p.t.Helper()
	cmd := exec.Command(p.bin, args...)
	cmd.Dir, cmd.Env = p.dir, p.env
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	finished := make(chan struct{})
	answerer := make(chan struct{})
	go func() {
		defer close(answerer)
		inflight := map[string]bool{}
		for {
			select {
			case <-finished:
				return
			case <-time.After(30 * time.Millisecond):
			}
			list := exec.Command(p.bin, "pending", "--json")
			list.Dir, list.Env = p.dir, p.env
			raw, err := list.Output()
			if err != nil { // the run is finishing, nothing to answer anymore
				continue
			}
			var ps []struct {
				RunID string `json:"run_id"`
				Step  string `json:"step"`
				Kind  string `json:"kind"`
				// a repeated step (loop) is a new question when its text changes
				Question string `json:"question"`
			}
			if err := json.Unmarshal(raw, &ps); err != nil {
				p.t.Errorf("pending json: %v: %s", err, raw)
			}
			current := map[string]bool{}
			for _, w := range ps {
				key := w.Step + "\x00" + w.Question
				current[key] = true
				if inflight[key] {
					continue
				}
				inflight[key] = true
				a := answer{}
				if q := answers[w.Step]; len(q) > 0 {
					a, answers[w.Step] = q[0], q[1:]
				}
				args := []string{"answer", w.RunID, w.Step}
				if a.text != "" {
					args = append(args, a.text)
				}
				if a.reject {
					args = append(args, "--reject")
				}
				ans := exec.Command(p.bin, args...)
				ans.Dir, ans.Env = p.dir, p.env
				if o, err := ans.CombinedOutput(); err != nil {
					p.t.Errorf("answer %v: %v %s", args, err, o)
				}
			}
			for key := range inflight {
				if !current[key] {
					delete(inflight, key)
				}
			}
		}
	}()
	code := 0
	if err := cmd.Wait(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			p.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	close(finished)
	<-answerer
	var r store.Run
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
		p.t.Fatalf("no run JSON (code %d): %v\nstdout: %s\nstderr: %s", code, err, out.String(), errOut.String())
	}
	return code, r
}

func (p *devProject) worktree(r store.Run) string {
	return filepath.Join(p.dir, ".dev-flow", "runs", r.ID, "worktree")
}

func (p *devProject) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(p.fake, name))
	return string(b)
}

func iterations(r store.Run, id string) int {
	s, _ := r.Step(id)
	return len(s.Iterations)
}

// assertMainUntouched: the main checkout stays on main with no uncommitted changes.
func (p *devProject) assertMainUntouched() {
	p.t.Helper()
	if b := git(p.t, p.dir, "branch", "--show-current"); b != "main" {
		p.t.Errorf("main checkout is on %q", b)
	}
	if s := git(p.t, p.dir, "status", "--porcelain"); s != "" {
		p.t.Errorf("main checkout is dirty:\n%s", s)
	}
}

func TestDevelopHappyPath(t *testing.T) {
	p := newDevProject(t, "2", "1")
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	// tests failed once, were fixed; the first review requested changes, the second approved
	if n := iterations(r, "test_loop"); n != 2 {
		t.Errorf("test loop passes = %d, want 2", n)
	}
	if n := iterations(r, "review_loop"); n != 2 {
		t.Errorf("review loop passes = %d, want 2", n)
	}
	// the branch with all commits was pushed
	if got := git(t, p.origin, "branch", "--list", "feature/*"); !strings.Contains(got, "feature/add-greeting") {
		t.Errorf("branch not pushed: %q", got)
	}
	log := git(t, p.origin, "log", "--format=%s", "main..feature/add-greeting")
	for _, want := range []string{"fix(greet): add greeting file", "fix(greet): repair failing tests", "fix(greet): handle review findings"} {
		if !strings.Contains(log, want) {
			t.Errorf("commit %q missing in:\n%s", want, log)
		}
	}
	// every commit is a Conventional Commit whose body names the changed files
	conv := regexp.MustCompile(`^(feat|fix|refactor|docs|test|chore|perf|build|ci|style)(\([a-z0-9-]+\))?: \S`)
	for _, subject := range strings.Split(strings.TrimSpace(log), "\n") {
		if !conv.MatchString(subject) {
			t.Errorf("not a conventional commit: %q", subject)
		}
	}
	if body := git(t, p.origin, "log", "--format=%b", "-1", "--grep=add greeting file", "main..feature/add-greeting"); !strings.Contains(body, "greet.txt") {
		t.Errorf("commit body does not describe the change: %q", body)
	}
	// the PR was opened against main with the generated title and body
	gh := p.read("gh.log")
	for _, want := range []string{"pr create", "--base main", "--head feature/add-greeting", "--title feat(greeting): add greeting feature"} {
		if !strings.Contains(gh, want) {
			t.Errorf("gh call missing %q: %s", want, gh)
		}
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "approved") || !strings.Contains(body, "create greet.txt") {
		t.Errorf("PR body = %q", body)
	}
	// without the issue param: the plain branch name and no "Closes #"
	if got := git(t, p.origin, "branch", "--list", "feature/*"); strings.Contains(got, "-issue-") {
		t.Errorf("branch of a plain develop run has an issue suffix: %q", got)
	}
	if body := p.read("pr-body.md"); strings.Contains(body, "Closes #") {
		t.Errorf("PR body closes an issue: %q", body)
	}
	// planning and review used the read-only agent, code changes the editing agent
	args := p.read("claude-args.log")
	if !strings.Contains(args, "--permission-mode plan") || !strings.Contains(args, "--permission-mode acceptEdits") {
		t.Errorf("agents used:\n%s", args)
	}
	// the worktree is cleaned up, the main checkout untouched
	if _, err := os.Stat(p.worktree(r)); !os.IsNotExist(err) {
		t.Errorf("worktree still exists (%v)", err)
	}
	if wt := git(t, p.dir, "worktree", "list"); strings.Count(wt, "\n") != 0 {
		t.Errorf("worktrees left:\n%s", wt)
	}
	p.assertMainUntouched()
	// `dev-flow result` prints the PR URL
	cmd := exec.Command(p.bin, "result", r.ID)
	cmd.Dir = p.dir
	if out, _ := cmd.Output(); strings.TrimSpace(string(out)) != "https://github.com/example/repo/pull/7" {
		t.Errorf("result = %q", out)
	}
}

func TestDevelopFailingTestsStopBeforePush(t *testing.T) {
	p := newDevProject(t, "1", "0")
	code, r := p.run(nil)
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("code %d run %s", code, r.Status)
	}
	if n := iterations(r, "test_loop"); n != 3 {
		t.Errorf("test loop passes = %d, want 3", n)
	}
	if final, _ := r.Step("final_test"); final.Status != store.Failed || !strings.Contains(final.Output, "git worktree remove --force") {
		t.Errorf("final_test = %+v", final)
	}
	if push, _ := r.Step("publish"); push.Status != store.Pending {
		t.Errorf("push must not run: %+v", push)
	}
	if got := git(t, p.origin, "branch", "--list", "feature/*"); got != "" {
		t.Errorf("nothing may be pushed: %q", got)
	}
	if gh := strings.ReplaceAll(p.read("gh.log"), "auth status\n", ""); gh != "" { // preflight only checks the login
		t.Errorf("gh must not be called: %q", gh)
	}
	// the worktree is kept for inspection
	if _, err := os.Stat(p.worktree(r)); err != nil {
		t.Errorf("worktree must be kept: %v", err)
	}
	p.assertMainUntouched()
}

func TestDevelopUnapprovedReviewStillOpensPR(t *testing.T) {
	p := newDevProject(t, "99", "1")
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if loop, _ := r.Step("review_loop"); loop.Status != store.Failed || len(loop.Iterations) != 3 {
		t.Errorf("review_loop = %s with %d passes", loop.Status, len(loop.Iterations))
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "changes_requested") {
		t.Errorf("PR body must carry the verdict: %q", body)
	}
	if _, err := os.Stat(p.worktree(r)); !os.IsNotExist(err) {
		t.Errorf("worktree must be removed after the PR (%v)", err)
	}
	p.assertMainUntouched()
}

func TestDevelopArchitectureReviewGatesApproval(t *testing.T) {
	p := newDevProject(t, "1", "1")
	p.withCI("ARCH_BREAKS=1")
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	// code and test reviewers approve, the architecture reviewer never does
	if loop, _ := r.Step("review_loop"); loop.Status != store.Failed || len(loop.Iterations) != 3 {
		t.Errorf("review_loop = %s with %d passes", loop.Status, len(loop.Iterations))
	}
	// the finding holds a quote, $(...) and a heredoc marker: it must reach the PR text unchanged and run nothing
	if body := p.read("pr-body.md"); !strings.Contains(body, "engine imports ui 'q' $(touch injected) DEVFLOW_EOF") {
		t.Errorf("PR body must carry the architecture finding: %q", body)
	}
	if f := find(t, p.dir, "injected"); f != "" {
		t.Errorf("a review finding was run as shell code: %s exists", f)
	}
	p.assertMainUntouched()
}

func TestDevelopPlanRejectedWithFeedbackThenApproved(t *testing.T) {
	p := newDevProject(t, "1", "1")
	code, r := p.run(map[string][]answer{"approve_plan": {{text: "put it in the docs folder", reject: true}}})
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if n := iterations(r, "plan_loop"); n != 2 {
		t.Errorf("plan loop passes = %d, want 2", n)
	}
	// the feedback reached the planner and the approved (revised) plan is what was built and described
	if plan, _ := r.Step("plan"); !strings.Contains(plan.Output, "revised: put it in the docs folder") {
		t.Errorf("plan = %q", plan.Output)
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "revised: put it in the docs folder") {
		t.Errorf("PR body must carry the approved plan: %q", body)
	}
}

func TestDevelopPlanNeverApprovedBuildsNothing(t *testing.T) {
	p := newDevProject(t, "1", "1")
	no := answer{text: "no", reject: true}
	code, r := p.run(map[string][]answer{"approve_plan": {no, no, no}})
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("code %d run %s", code, r.Status)
	}
	if n := iterations(r, "plan_loop"); n != 3 {
		t.Errorf("plan loop passes = %d, want 3", n)
	}
	if wt, _ := r.Step("worktree"); wt.Status != store.Pending {
		t.Errorf("nothing may be built before approval: %+v", wt)
	}
	if _, err := os.Stat(p.worktree(r)); !os.IsNotExist(err) {
		t.Errorf("no worktree expected (%v)", err)
	}
	if got := git(t, p.origin, "branch", "--list", "feature/*"); got != "" {
		t.Errorf("nothing may be pushed: %q", got)
	}
	p.assertMainUntouched()
}

func TestDevelopHintFixesFailingTests(t *testing.T) {
	p := newDevProject(t, "1", "0") // the agent cannot fix the tests on its own
	code, r := p.run(map[string][]answer{"test_hint": {{text: "create ok.txt"}}})
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if hint, _ := r.Step("test_hint"); hint.Status != store.Success || hint.Output != "create ok.txt" || !strings.Contains(hint.Question, "Tests still fail") {
		t.Errorf("test_hint = %+v", hint)
	}
	if fix, _ := r.Step("fix_hint"); fix.Status != store.Success || !strings.Contains(fix.Output, "applied the hint") {
		t.Errorf("fix_hint = %+v", fix)
	}
	if got := git(t, p.origin, "log", "--format=%s", "main..feature/add-greeting"); !strings.Contains(got, "repair tests with a human hint") {
		t.Errorf("hint commit missing:\n%s", got)
	}
	if !strings.Contains(p.read("gh.log"), "pr create") {
		t.Error("a PR must be opened")
	}
}

// stopAtGate starts the develop workflow and interrupts it (ctrl+c) once step
// waits for an answer. It returns the exit code and the stopped run.
func (p *devProject) stopAtGate(step string) (int, store.Run) {
	p.t.Helper()
	cmd := exec.Command(p.bin, "run", "develop", "--json", "-p", "prompt=Add a greeting")
	cmd.Dir, cmd.Env = p.dir, p.env
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(60 * time.Second)
	answered := map[string]bool{}
	for stopped := false; !stopped; {
		select {
		case err := <-done:
			p.t.Fatalf("the run ended before %s waited: %v\n%s\n%s", step, err, out.String(), errOut.String())
		case <-deadline:
			_ = cmd.Process.Kill()
			p.t.Fatalf("%s never waited\n%s", step, errOut.String())
		case <-time.After(30 * time.Millisecond):
		}
		list := exec.Command(p.bin, "pending", "--json")
		list.Dir, list.Env = p.dir, p.env
		raw, err := list.Output()
		if err != nil {
			continue
		}
		var ps []struct {
			RunID string `json:"run_id"`
			Step  string `json:"step"`
		}
		if err := json.Unmarshal(raw, &ps); err != nil {
			p.t.Fatalf("pending json: %v: %s", err, raw)
		}
		for _, w := range ps {
			if w.Step == step {
				stopped = true
			} else if !answered[w.Step] { // approve the other gates on the way
				answered[w.Step] = true
				ans := exec.Command(p.bin, "answer", w.RunID, w.Step)
				ans.Dir, ans.Env = p.dir, p.env
				if o, err := ans.CombinedOutput(); err != nil {
					p.t.Errorf("answer %s: %v %s", w.Step, err, o)
				}
			}
		}
		if stopped {
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				p.t.Fatal(err)
			}
		}
	}
	code := 0
	if err := <-done; err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			p.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	var r store.Run
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
		p.t.Fatalf("no run JSON (code %d): %v\nstdout: %s\nstderr: %s", code, err, out.String(), errOut.String())
	}
	return code, r
}

// Stopping keeps the worktree (the defers do not run); resuming continues at
// the gate with the same worktree and vars, opens the PR and then cleans up.
func TestDevelopStopAtGateThenResume(t *testing.T) {
	p := newDevProject(t, "1", "0")
	code, stopped := p.stopAtGate("test_hint")
	if code != 1 || stopped.Status != store.Stopped {
		t.Fatalf("code %d run %s (%s)", code, stopped.Status, stopped.Error)
	}
	if _, err := os.Stat(p.worktree(stopped)); err != nil {
		t.Fatalf("the worktree must stay when a run is stopped: %v", err)
	}
	if gh := strings.ReplaceAll(p.read("gh.log"), "auth status\n", ""); gh != "" {
		t.Errorf("no PR before the resume: %q", gh)
	}

	code, r := p.execute(map[string][]answer{"test_hint": {{text: "touch ok.txt, the human hint"}}}, "resume", stopped.ID, "--json")
	if code != 0 || r.Status != store.Success || r.ID != stopped.ID {
		t.Fatalf("resume: code %d run %s (%s)", code, r.Status, r.Error)
	}
	if got := git(t, p.origin, "branch", "--list", "feature/*"); !strings.Contains(got, "feature/add-greeting") {
		t.Errorf("branch not pushed: %q", got)
	}
	if gh := p.read("gh.log"); !strings.Contains(gh, "pr create") {
		t.Errorf("the PR was not opened: %s", gh)
	}
	if _, err := os.Stat(p.worktree(r)); !os.IsNotExist(err) {
		t.Errorf("worktree must be removed by the re-registered cleanup (%v)", err)
	}
	if wt := git(t, p.dir, "worktree", "list"); strings.Count(wt, "\n") != 0 {
		t.Errorf("worktrees left:\n%s", wt)
	}
	p.assertMainUntouched()
}

func TestDevelopNoHintGivesUpAndKeepsWorktree(t *testing.T) {
	p := newDevProject(t, "1", "0")
	code, r := p.run(map[string][]answer{"test_hint": {{}}}) // empty answer = give up
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("code %d run %s", code, r.Status)
	}
	if fix, _ := r.Step("fix_hint"); fix.Status != store.Skipped {
		t.Errorf("fix_hint must be skipped: %+v", fix)
	}
	if final, _ := r.Step("final_test"); final.Status != store.Failed {
		t.Errorf("final_test = %+v", final)
	}
	if _, err := os.Stat(p.worktree(r)); err != nil {
		t.Errorf("worktree must be kept: %v", err)
	}
	if gh := strings.ReplaceAll(p.read("gh.log"), "auth status\n", ""); gh != "" { // preflight only checks the login
		t.Errorf("no PR expected: %q", gh)
	}
}

func TestDevelopHintNotAskedWhenTestsPass(t *testing.T) {
	p := newDevProject(t, "1", "1")
	_, r := p.run(nil)
	if hint, _ := r.Step("test_hint"); hint.Status != store.Skipped {
		t.Errorf("no question expected when tests pass: %+v", hint)
	}
}

// withCI makes the fake gh report red checks for the first `red` watched check runs.
func (p *devProject) withCI(env ...string) { p.env = append(p.env, env...) }

func TestDevelopCIGreenSkipsFixes(t *testing.T) {
	p := newDevProject(t, "1", "1")
	_, r := p.run(nil)
	if n := iterations(r, "ci_loop"); n != 1 {
		t.Errorf("ci loop passes = %d, want 1", n)
	}
	if rc, _ := r.Step("ci_recheck"); rc.Status != store.Skipped {
		t.Errorf("ci_recheck = %+v", rc)
	}
	if !strings.Contains(p.read("gh.log"), "pr checks feature/add-greeting --watch") {
		t.Errorf("checks were not watched:\n%s", p.read("gh.log"))
	}
}

func TestDevelopCIFailureIsFixed(t *testing.T) {
	p := newDevProject(t, "1", "1")
	p.withCI("CI_RED_UNTIL=1")
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if n := iterations(r, "ci_loop"); n != 2 {
		t.Errorf("ci loop passes = %d, want 2", n)
	}
	// the first pass was red: logs were fetched and the agent fixed it; the second pass skipped both
	loop, _ := r.Step("ci_loop")
	first, second := loop.Iterations[0].Steps, loop.Iterations[1].Steps
	if first[2].ID != "fix_ci" || first[2].Status != store.Success || !strings.Contains(first[2].Output, "fixed ci") {
		t.Errorf("fix_ci in pass 1 = %+v", first[2])
	}
	if first[1].ID != "ci_logs" || !strings.Contains(first[1].Output, "errcheck") {
		t.Errorf("ci_logs in pass 1 = %+v", first[1])
	}
	if second[2].Status != store.Skipped {
		t.Errorf("fix_ci in pass 2 = %+v", second[2])
	}
	if got := git(t, p.origin, "log", "--format=%s", "main..feature/add-greeting"); !strings.Contains(got, "repair failing CI checks") {
		t.Errorf("CI fix not pushed:\n%s", got)
	}
	if _, err := os.Stat(p.worktree(r)); !os.IsNotExist(err) {
		t.Errorf("worktree must be removed by the cleanup defer (%v)", err)
	}
}

func TestDevelopCIHintFixesStubbornFailure(t *testing.T) {
	p := newDevProject(t, "1", "1")
	p.withCI("CI_RED_UNTIL=4") // three rounds and the recheck are red, the check after the hint is green
	code, r := p.run(map[string][]answer{"ci_hint": {{text: "mind the lint config"}}})
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if n := iterations(r, "ci_loop"); n != 3 {
		t.Errorf("ci loop passes = %d, want 3", n)
	}
	if hint, _ := r.Step("ci_hint"); hint.Output != "mind the lint config" || !strings.Contains(hint.Question, "still fail") {
		t.Errorf("ci_hint = %+v", hint)
	}
	if final, _ := r.Step("ci_final"); final.Status != store.Success {
		t.Errorf("ci_final = %+v", final)
	}
	if got := git(t, p.origin, "log", "--format=%s", "main..feature/add-greeting"); !strings.Contains(got, "repair CI with a human hint") {
		t.Errorf("hint fix not pushed:\n%s", got)
	}
}

func TestDevelopCIRedWithoutHintFailsAndKeepsWorktree(t *testing.T) {
	p := newDevProject(t, "1", "1")
	p.withCI("CI_RED_UNTIL=99")
	code, r := p.run(nil) // the hint is answered empty
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("code %d run %s", code, r.Status)
	}
	if give, _ := r.Step("ci_give_up"); give.Status != store.Failed {
		t.Errorf("ci_give_up = %+v", give)
	}
	if !strings.Contains(p.read("gh.log"), "pr create") {
		t.Error("the PR was opened before CI ran")
	}
	if _, err := os.Stat(p.worktree(r)); err != nil {
		t.Errorf("worktree must be kept: %v", err)
	}
	cleanup, _ := r.Step("cleanup")
	if len(cleanup.Deferred) != 2 || cleanup.Deferred[1].Status != store.Success || !strings.Contains(cleanup.Deferred[1].Output, "worktree is kept") {
		t.Errorf("cleanup defer = %+v", cleanup.Deferred)
	}
	if cleanup.Deferred[0].Status != store.Skipped {
		t.Errorf("remove_worktree must be skipped: %+v", cleanup.Deferred[0])
	}
}

func TestDevelopWithoutCIChecksCountsAsGreen(t *testing.T) {
	p := newDevProject(t, "1", "1")
	p.withCI("CI_NONE=1")
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if loop, _ := r.Step("ci_loop"); len(loop.Iterations) != 1 {
		t.Errorf("ci_loop = %+v", loop)
	}
	if check, _ := r.Step("ci_check"); !strings.Contains(check.Output, "no CI checks reported") {
		t.Errorf("ci_check = %+v", check)
	}
}

func TestDevelopPlanNotApprovedCreatesNoCleanup(t *testing.T) {
	p := newDevProject(t, "1", "1")
	no := answer{text: "no", reject: true}
	_, r := p.run(map[string][]answer{"approve_plan": {no, no, no}})
	if cleanup, _ := r.Step("cleanup"); cleanup.Status != store.Skipped {
		t.Errorf("the defer registers only after the worktree exists: %+v", cleanup)
	}
}

func TestDevelopReviewFixesAreTestedAndRepaired(t *testing.T) {
	p := newDevProject(t, "2", "1") // the first review requests changes
	p.withCI("REVIEW_BREAKS=1")     // the implementation passes, the review fix breaks the tests
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	// the tests ran after the review: red once (broken by the review fix), fixed, green
	if n := iterations(r, "test_loop"); n != 2 {
		t.Errorf("test loop passes = %d, want 2", n)
	}
	if got := git(t, p.origin, "log", "--format=%s", "main..feature/add-greeting"); !strings.Contains(got, "repair failing tests") {
		t.Errorf("the repair of the review change was not committed:\n%s", got)
	}
}

func TestDevelopRunNameAndPreflight(t *testing.T) {
	p := newDevProject(t, "1", "1")
	code, r := p.run(nil)
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	// the run starts with the prompt and is renamed to a short summary once the change is named
	if r.Name != "develop: Greeting feature" {
		t.Errorf("run name = %q", r.Name)
	}
	if s, _ := r.Step("preflight"); s.Status != store.Success {
		t.Errorf("preflight = %+v", s)
	}
}

func TestDevelopTakenBranchFailsEarly(t *testing.T) {
	p := newDevProject(t, "1", "1")
	git(t, p.dir, "branch", "feature/add-greeting")
	code, r := p.run(nil)
	if code == 0 || r.Status != store.Failed {
		t.Fatalf("code %d run %s", code, r.Status)
	}
	if s, _ := r.Step("branch_free"); s.Status != store.Failed {
		t.Errorf("branch_free = %+v", s)
	}
	if s, _ := r.Step("implement"); s.Status == store.Success {
		t.Errorf("nothing may be built: %+v", s)
	}
}
