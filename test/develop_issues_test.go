package test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// children returns the stored develop runs called by run id, in no particular order. It reads every
// run.json under .dev-flow/runs and keeps those with Parent == id and Workflow == "develop".
func (p *devProject) children(id string) []store.Run {
	p.t.Helper()
	files, err := filepath.Glob(filepath.Join(p.dir, ".dev-flow", "runs", "*", "run.json"))
	if err != nil {
		p.t.Fatal(err)
	}
	var out []store.Run
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			p.t.Fatal(err)
		}
		var r store.Run
		if err := json.Unmarshal(raw, &r); err != nil {
			p.t.Fatalf("%s: %v", f, err)
		}
		if r.Parent == id && r.Workflow == "develop" {
			out = append(out, r)
		}
	}
	return out
}

// ghCalls returns the arguments of every logged gh call (the fake gh writes one argument per line
// and ends a call with "--"), so quoting is visible: an argument split by the shell shows up as two.
func ghCalls(log string) [][]string {
	var calls [][]string
	var cur []string
	for _, l := range strings.Split(strings.TrimSuffix(log, "\n"), "\n") {
		if l == "--" {
			calls = append(calls, cur)
			cur = nil
			continue
		}
		cur = append(cur, l)
	}
	return calls
}

// issue is one entry of the JSON `gh issue list` prints.
type issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

// numbered returns issues 1..n titled "Title <n>" with the body "Body <n>".
func numbered(n int) []issue {
	var out []issue
	for i := 1; i <= n; i++ {
		out = append(out, issue{i, fmt.Sprintf("Title %d", i), fmt.Sprintf("Body %d", i)})
	}
	return out
}

func issuesEnv(t *testing.T, issues []issue) string {
	t.Helper()
	raw, err := json.Marshal(issues)
	if err != nil {
		t.Fatal(err)
	}
	return "ISSUES_JSON=" + string(raw)
}

// find returns the path of a file called name anywhere under dir (worktrees included), or "".
func find(t *testing.T, dir, name string) string {
	t.Helper()
	var found string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if err == nil && !d.IsDir() && d.Name() == name {
			found = path
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// originBranches lists the feature branches pushed to origin.
func (p *devProject) originBranches() []string {
	p.t.Helper()
	var out []string
	for _, b := range strings.Fields(git(p.t, p.origin, "branch", "--list", "feature/*")) {
		out = append(out, b)
	}
	return out
}

var (
	issueListBase = []string{"issue", "list", "--state", "open", "--limit", "50", "--search", "-linked:pr", "--json", "number,title,body"}
	allSuccess    = "Issues (success = PR opened):\n#1: success\n#2: success\n"
	// hostile is issue text that would break or run a shell command if it ever reached one, or
	// that a template engine would expand if it were evaluated twice.
	hostile = issue{1, "Fix 'quotes' \"dq\" {{ .params.base }} $(touch injected)",
		"first\nDEVFLOW_EOF\n'; touch injected; echo '\n$(touch injected) `touch injected`\n{{ .params.base }} {{ end }} {{"}
)

func withArgs(extra ...string) []string {
	return append(append([]string{}, issueListBase...), extra...)
}

func TestDevelopIssues(t *testing.T) {
	tests := []struct {
		name         string
		env          []string
		args         []string
		issues       []issue // what gh lists, default numbered(2)
		rawJSON      string  // instead of issues
		answers      map[string][]answer
		wantArgv     []string // the argv of the one `gh issue list` call (after gh)
		wantFail     bool     // the whole run fails
		wantChildren int
		wantPRs      int
		wantReport   string            // the whole report output
		wantParams   map[string]string // params every child develop run must have besides prompt and issue
	}{
		{
			name: "milestone", args: []string{"-p", "milestone=v1"},
			wantArgv: withArgs("--milestone", "v1"), wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
			wantParams: map[string]string{"base": "main", "test_cmd": "make test"},
		},
		{
			name: "label", args: []string{"-p", "label=bug"},
			wantArgv: withArgs("--label", "bug"), wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "milestone and label with quotes", args: []string{"-p", "milestone=Q3 'beta'", "-p", "label=a b"},
			wantArgv: withArgs("--milestone", "Q3 'beta'", "--label", "a b"), wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "a shell injection stays one argument", args: []string{"-p", "label=x'; touch injected; '"},
			wantArgv: withArgs("--label", "x'; touch injected; '"), wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "search extends the query", args: []string{"-p", "search=sort:created-asc -label:wontfix"},
			wantArgv:     append(append([]string{}, issueListBase[:6]...), "--search", "-linked:pr sort:created-asc -label:wontfix", "--json", "number,title,body"),
			wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "a search with quotes stays one argument", args: []string{"-p", "search=x' $(touch injected) '"},
			wantArgv:     append(append([]string{}, issueListBase[:6]...), "--search", "-linked:pr x' $(touch injected) '", "--json", "number,title,body"),
			wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "base and test_cmd reach the children", args: []string{"-p", "base=main", "-p", "test_cmd=test -f ok.txt"},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
			wantParams: map[string]string{"base": "main", "test_cmd": "test -f ok.txt"},
		},
		{
			name: "the first issue fails", env: []string{"FAIL_ISSUE=1"},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 1,
			wantReport: "Issues (success = PR opened):\n#1: failed\n#2: success\n",
		},
		{
			name: "the last issue fails", env: []string{"FAIL_ISSUE=2"},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 1,
			wantReport: "Issues (success = PR opened):\n#1: success\n#2: failed\n",
		},
		{
			// a rejected plan is drafted again, three rejections (the loop max) fail the run
			name: "a rejected gate fails that issue only", answers: map[string][]answer{"approve_plan": {{reject: true}, {reject: true}, {reject: true}}},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 1,
			wantReport: "Issues (success = PR opened):\n#1: failed\n#2: success\n",
		},
		{
			name: "exactly one issue", issues: numbered(1),
			wantArgv: issueListBase, wantChildren: 1, wantPRs: 1,
			wantReport: "Issues (success = PR opened):\n#1: success\n",
		},
		{
			name: "three issues end cleanly after the last", issues: numbered(3),
			wantArgv: issueListBase, wantChildren: 3, wantPRs: 3,
			wantReport: "Issues (success = PR opened):\n#1: success\n#2: success\n#3: success\n",
		},
		{
			name: "an empty body", issues: []issue{{1, "Title 1", ""}, {2, "Title 2", "Body 2"}},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "template syntax and shell syntax in the issue text is data", issues: []issue{hostile, {2, "Title 2", "Body 2"}},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "no issues", issues: []issue{},
			wantArgv: issueListBase, wantReport: "No open issues found.\n",
		},
		{
			name: "gh issue list fails", env: []string{"ISSUES_FAIL=1"},
			wantArgv: issueListBase, wantFail: true,
		},
		{
			name: "gh prints something that is not JSON", rawJSON: "not json",
			wantArgv: issueListBase, wantFail: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues := tt.issues
			if issues == nil {
				issues = numbered(2)
			}
			p := newDevProject(t, "1", "1")
			p.withCI(tt.env...)
			if tt.rawJSON != "" {
				p.withCI("ISSUES_JSON=" + tt.rawJSON)
			} else {
				p.withCI(issuesEnv(t, issues))
			}
			code, r := p.runWorkflow(tt.answers, "develop-issues", tt.args...)
			if tt.wantFail {
				if code == 0 || r.Status != store.Failed {
					t.Fatalf("code %d run %s, want a failed run", code, r.Status)
				}
			} else if code != 0 || r.Status != store.Success {
				t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
			}
			var lists [][]string
			for _, c := range ghCalls(p.read("gh-argv.log")) {
				if len(c) > 1 && c[0] == "issue" && c[1] == "list" {
					lists = append(lists, c)
				}
			}
			if len(lists) != 1 || !reflect.DeepEqual(lists[0], tt.wantArgv) {
				t.Errorf("issue list calls = %q, want exactly %q", lists, tt.wantArgv)
			}
			if tt.wantFail {
				if n := len(p.children(r.ID)); n != 0 {
					t.Errorf("child develop runs = %d, want none", n)
				}
				return
			}
			children := p.children(r.ID)
			if len(children) != tt.wantChildren {
				t.Errorf("child develop runs = %d, want %d", len(children), tt.wantChildren)
			}
			seen := map[string]bool{}
			for _, c := range children {
				n := c.Params["issue"]
				num, _ := strconv.Atoi(n)
				var is *issue
				for i := range issues {
					if issues[i].Number == num {
						is = &issues[i]
					}
				}
				if is == nil || seen[n] {
					t.Errorf("child with issue param %q, which is not a listed issue or repeats one", n)
					continue
				}
				seen[n] = true
				for k, v := range tt.wantParams {
					if c.Params[k] != v {
						t.Errorf("issue %s: param %s = %q, want %q", n, k, c.Params[k], v)
					}
				}
				// the text arrives as it is: not expanded, not cut at quotes or a heredoc marker
				want := "Implement issue #" + n + ": " + is.Title + "\n\n" + is.Body
				if !strings.Contains(c.Params["prompt"], want) {
					t.Errorf("issue %s: prompt = %q, want it to contain %q", n, c.Params["prompt"], want)
				}
			}
			gh := p.read("gh.log")
			if n := strings.Count(gh, "pr create"); n != tt.wantPRs {
				t.Errorf("PRs opened = %d, want %d:\n%s", n, tt.wantPRs, gh)
			}
			if f := find(t, p.dir, "injected"); f != "" {
				t.Errorf("a param or issue text was run as shell code: %s exists", f)
			}
			report, ok := r.Step("report")
			if !ok {
				t.Fatal("no report step")
			}
			if report.Output != tt.wantReport {
				t.Errorf("report = %q, want %q", report.Output, tt.wantReport)
			}
			// every pushed issue branch has its PR body close its own issue and no other
			prs := 0
			for _, c := range children {
				n := c.Params["issue"]
				branch := "feature/add-greeting-issue-" + n
				if !contains(p.originBranches(), branch) {
					continue
				}
				prs++
				body := p.read("pr-body-" + strings.ReplaceAll(branch, "/", "_") + ".md")
				if !strings.Contains(body, "Closes #"+n) || strings.Count(body, "Closes #") != 1 {
					t.Errorf("PR body of %s = %q, want exactly one \"Closes #%s\"", branch, body, n)
				}
			}
			if prs != tt.wantPRs {
				t.Errorf("pushed issue branches = %d, want %d: %q", prs, tt.wantPRs, p.originBranches())
			}
			p.assertMainUntouched()
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// A re-run after a failure: the issues with a linked PR are no longer listed (the test lists what gh
// would), and an issue whose earlier attempt left a branch gets the next free branch name instead of
// failing at branch_free.
func TestDevelopIssuesRerun(t *testing.T) {
	p := newDevProject(t, "1", "1")
	p.withCI("FAIL_ISSUE=1", issuesEnv(t, numbered(2)))
	code, r := p.runWorkflow(nil, "develop-issues")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("first run: code %d run %s (%s)", code, r.Status, r.Error)
	}
	if report, _ := r.Step("report"); !strings.Contains(report.Output, "#1: failed\n#2: success\n") {
		t.Fatalf("first report = %q", report.Output)
	}
	// #2 has its PR now, #1 is listed again; its failed attempt left the local branch and a worktree
	retry := []struct {
		suffix string
	}{{"-2"}, {"-3"}} // the second retry also finds the branch the first one pushed
	for i, tc := range retry {
		p.withCI("FAIL_ISSUE=", issuesEnv(t, numbered(1)))
		code, r = p.runWorkflow(nil, "develop-issues")
		if code != 0 || r.Status != store.Success {
			t.Fatalf("retry %d: code %d run %s (%s)", i+1, code, r.Status, r.Error)
		}
		if report, _ := r.Step("report"); report.Output != "Issues (success = PR opened):\n#1: success\n" {
			t.Errorf("retry %d: report = %q", i+1, report.Output)
		}
		want := "feature/add-greeting-issue-1" + tc.suffix
		if got := p.originBranches(); !contains(got, want) {
			t.Errorf("retry %d: branch %s was not pushed: %q", i+1, want, got)
		}
		if body := p.read("pr-body-feature_add-greeting-issue-1" + tc.suffix + ".md"); !strings.Contains(body, "Closes #1") {
			t.Errorf("retry %d: PR body = %q", i+1, body)
		}
	}
	if got := p.originBranches(); contains(got, "feature/add-greeting-issue-1") {
		t.Errorf("the failed first attempt was pushed: %q", got)
	}
}

// The issue param is digits only wherever it reaches a shell command or the PR text.
func TestDevelopIssueParamIsSanitised(t *testing.T) {
	p := newDevProject(t, "1", "1")
	code, r := p.runWorkflow(nil, "develop", "-p", "prompt=Add a greeting", "-p", "issue=12abc;touch injected #34")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if got := p.originBranches(); !contains(got, "feature/add-greeting-issue-1234") {
		t.Errorf("branches = %q, want feature/add-greeting-issue-1234", got)
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "Closes #1234") {
		t.Errorf("PR body = %q", body)
	}
	if f := find(t, p.dir, "injected"); f != "" {
		t.Errorf("the issue param was run as shell code: %s exists", f)
	}
}

// A full page of 50 issues ends cleanly (no "max iterations reached") and the report warns that
// more may be left.
func TestDevelopIssuesAtTheLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("50 develop runs")
	}
	p := newDevProject(t, "1", "1")
	p.withCI(issuesEnv(t, numbered(50)))
	code, r := p.runWorkflow(nil, "develop-issues")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if n := len(p.children(r.ID)); n != 50 {
		t.Errorf("child develop runs = %d, want 50", n)
	}
	report, ok := r.Step("report")
	if !ok || !strings.Contains(report.Output, "#50: success\n") || !strings.Contains(report.Output, "Warning: 50 issues") {
		t.Errorf("report = %q (ok %v)", report.Output, ok)
	}
}
