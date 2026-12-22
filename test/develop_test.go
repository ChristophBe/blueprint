package test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

const fakeClaude = `#!/bin/sh
prompt=$(cat)
echo "$*" >> "$FAKE_DIR/claude-args.log"
case "$prompt" in
  *"planning a change"*) echo "1. create greet.txt" ;;
  *"short kebab-case"*) printf 'Add Greeting!!\nAdd greeting feature\n' ;;
  *"Implement this task"*) echo hello > greet.txt; echo implemented ;;
  *"fails in the current directory"*)
      if [ "$FIX_TESTS" = "1" ]; then touch ok.txt; echo "fixed the tests"; else echo "could not fix"; fi ;;
  *"A code review found issues"*) echo "reviewed" >> greet.txt; echo addressed ;;
  *"Review this change"*)
      n=$(cat "$FAKE_DIR/reviews" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$FAKE_DIR/reviews"
      if [ "$n" -ge "$APPROVE_AT" ]; then echo APPROVED; else printf 'CHANGES_REQUESTED\n1. add docs\n'; fi ;;
  *"Write a pull request description"*) printf '%s\n' "$prompt" ;;
esac
`

const fakeGH = `#!/bin/sh
echo "$@" >> "$FAKE_DIR/gh.log"
while [ $# -gt 0 ]; do
  if [ "$1" = "--body-file" ]; then cp "$2" "$FAKE_DIR/pr-body.md"; fi
  shift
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
	wf, err := os.ReadFile("../.dev-flow/workflows/develop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".dev-flow/workflows/develop.yaml": string(wf),
		".gitignore":                       ".dev-flow/runs/\n",
		"Makefile":                         "test:\n\t@test -f ok.txt || { echo 'ok.txt is missing'; exit 1; }\n",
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
		"FAKE_DIR="+p.fake, "APPROVE_AT="+approveAt, "FIX_TESTS="+fixTests)
	return p
}

// run executes `dev-flow run develop` and returns the exit code and the stored run.
func (p *devProject) run() (int, store.Run) {
	p.t.Helper()
	cmd := exec.Command(p.bin, "run", "develop", "--json", "-p", "prompt=Add a greeting")
	cmd.Dir, cmd.Env = p.dir, p.env
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	code := 0
	if err := cmd.Run(); err != nil {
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
	code, r := p.run()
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
	for _, want := range []string{"Add greeting feature", "Fix failing tests", "Address review feedback"} {
		if !strings.Contains(log, want) {
			t.Errorf("commit %q missing in:\n%s", want, log)
		}
	}
	// the PR was opened against main with the generated title and body
	gh := p.read("gh.log")
	for _, want := range []string{"pr create", "--base main", "--head feature/add-greeting", "--title Add greeting feature"} {
		if !strings.Contains(gh, want) {
			t.Errorf("gh call missing %q: %s", want, gh)
		}
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "APPROVED") || !strings.Contains(body, "create greet.txt") {
		t.Errorf("PR body = %q", body)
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
	code, r := p.run()
	if code != 1 || r.Status != store.Failed {
		t.Fatalf("code %d run %s", code, r.Status)
	}
	if n := iterations(r, "test_loop"); n != 3 {
		t.Errorf("test loop passes = %d, want 3", n)
	}
	if final, _ := r.Step("final_test"); final.Status != store.Failed || !strings.Contains(final.Output, "git worktree remove --force") {
		t.Errorf("final_test = %+v", final)
	}
	if push, _ := r.Step("push"); push.Status != store.Pending {
		t.Errorf("push must not run: %+v", push)
	}
	if got := git(t, p.origin, "branch", "--list", "feature/*"); got != "" {
		t.Errorf("nothing may be pushed: %q", got)
	}
	if gh := p.read("gh.log"); gh != "" {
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
	code, r := p.run()
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if loop, _ := r.Step("review_loop"); loop.Status != store.Failed || len(loop.Iterations) != 3 {
		t.Errorf("review_loop = %s with %d passes", loop.Status, len(loop.Iterations))
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "CHANGES_REQUESTED") {
		t.Errorf("PR body must carry the verdict: %q", body)
	}
	if _, err := os.Stat(p.worktree(r)); !os.IsNotExist(err) {
		t.Errorf("worktree must be removed after the PR (%v)", err)
	}
	p.assertMainUntouched()
}
