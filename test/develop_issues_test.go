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
	return strings.Fields(git(p.t, p.origin, "branch", "--list", "feature/*"))
}

// searchBase is the search every list starts with: no linked PR, not a failed attempt.
const searchBase = "-linked:pr -label:dev-flow-failed"

var (
	issueListBase = []string{"issue", "list", "--state", "open", "--limit", "50", "--search", searchBase, "--json", "number,title,body"}
	allSuccess    = "Issues (success = PR opened):\n#1: success\n#2: success\n"
	// hostile is issue text that would break or run a shell command if it ever reached one, or
	// that a template engine would expand if it were evaluated twice.
	hostile = issue{1, "Fix 'quotes' \"dq\" {{ .params.base }} $(touch injected) DEVFLOW_EOF",
		"first\nDEVFLOW_EOF\n'; touch injected; echo '\n$(touch injected) `touch injected`\n{{ .params.base }} {{ end }} {{"}
)

// withSearch is the list call with another --search value, followed by extra arguments.
func withSearch(search string, extra ...string) []string {
	args := append([]string{}, issueListBase[:6]...)
	return append(append(args, "--search", search, "--json", "number,title,body"), extra...)
}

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
			wantArgv:     withSearch(searchBase + " sort:created-asc -label:wontfix"),
			wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "a search with quotes stays one argument", args: []string{"-p", "search=x' $(touch injected) '"},
			wantArgv:     withSearch(searchBase + " x' $(touch injected) '"),
			wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "template syntax in search, milestone and label is not expanded", args: []string{"-p", "search={{ .params.base }} {{", "-p", "milestone={{ end }}", "-p", "label={{ .params.test_cmd }}"},
			wantArgv:     withSearch(searchBase+" {{ .params.base }} {{", "--milestone", "{{ end }}", "--label", "{{ .params.test_cmd }}"),
			wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "empty search, milestone and label add nothing", args: []string{"-p", "search=", "-p", "milestone=", "-p", "label="},
			wantArgv: issueListBase, wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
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
			if tt.wantFail || strings.Contains(tt.wantReport, ": failed") { // a failed issue fails the run after the report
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
			// a failed issue gets the label that keeps it out of the next list, a successful one does not
			for _, is := range issues {
				labelled := strings.Contains(gh, fmt.Sprintf("issue edit %d --add-label dev-flow-failed", is.Number))
				failed := strings.Contains(tt.wantReport, fmt.Sprintf("#%d: failed", is.Number))
				if labelled != failed {
					t.Errorf("issue %d: labelled %v, failed %v", is.Number, labelled, failed)
				}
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
				// the fake agents quote the task in the PR body and the commit message: it must arrive unchanged
				task := "Implement issue #" + n + ": " + issueByNumber(issues, c.Params["issue"]).Title
				if !strings.Contains(body, task) {
					t.Errorf("PR body of %s = %q, want it to contain %q", branch, body, task)
				}
				if msg := git(t, p.origin, "log", "--format=%B", "main.."+branch); !strings.Contains(msg, "Task: "+task) {
					t.Errorf("commit messages of %s = %q, want them to contain %q", branch, msg, "Task: "+task)
				}
			}
			if prs != tt.wantPRs {
				t.Errorf("pushed issue branches = %d, want %d: %q", prs, tt.wantPRs, p.originBranches())
			}
			p.assertMainUntouched()
		})
	}
}

// issueByNumber returns the listed issue with the number n (a decimal string).
func issueByNumber(issues []issue, n string) issue {
	for _, is := range issues {
		if strconv.Itoa(is.Number) == n {
			return is
		}
	}
	return issue{}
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
	if code == 0 || r.Status != store.Failed { // a failed issue fails the run, after the report
		t.Fatalf("first run: code %d run %s (%s), want a failed run", code, r.Status, r.Error)
	}
	if report, _ := r.Step("report"); !strings.Contains(report.Output, "#1: failed\n#2: success\n") {
		t.Fatalf("first report = %q", report.Output)
	}
	// #2 has its PR now; the label was removed by hand and #1 is listed again. Its failed attempt left the local branch and a worktree.
	for i, suffix := range []string{"-2", "-3"} { // the second retry also finds the branch the first one pushed
		p.withCI("FAIL_ISSUE=", issuesEnv(t, numbered(1)))
		code, r = p.runWorkflow(nil, "develop-issues")
		if code != 0 || r.Status != store.Success {
			t.Fatalf("retry %d: code %d run %s (%s)", i+1, code, r.Status, r.Error)
		}
		if report, _ := r.Step("report"); report.Output != "Issues (success = PR opened):\n#1: success\n" {
			t.Errorf("retry %d: report = %q", i+1, report.Output)
		}
		want := "feature/add-greeting-issue-1" + suffix
		if got := p.originBranches(); !contains(got, want) {
			t.Errorf("retry %d: branch %s was not pushed: %q", i+1, want, got)
		}
		if body := p.read("pr-body-feature_add-greeting-issue-1" + suffix + ".md"); !strings.Contains(body, "Closes #1") {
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

// A branch that exists only on origin (pushed before CI failed, in another clone) is taken too: the
// local show-ref check alone would hand out the name, only the ls-remote check finds it.
func TestDevelopIssuesBranchOnlyOnOrigin(t *testing.T) {
	p := newDevProject(t, "1", "1")
	git(t, p.dir, "push", "origin", "main:refs/heads/feature/add-greeting-issue-1")
	p.withCI(issuesEnv(t, numbered(1)))
	code, r := p.runWorkflow(nil, "develop-issues")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if got := p.originBranches(); !contains(got, "feature/add-greeting-issue-1-2") {
		t.Errorf("branches = %q, want feature/add-greeting-issue-1-2 next to the existing one", got)
	}
}

// A base other than the default reaches the children and the PR: they branch from it and target it,
// and a base with shell syntax is refused before it can reach a shell.
func TestDevelopIssuesBase(t *testing.T) {
	p := newDevProject(t, "1", "1")
	git(t, p.dir, "push", "origin", "main:refs/heads/release/1.0")
	p.withCI(issuesEnv(t, numbered(1)))
	code, r := p.runWorkflow(nil, "develop-issues", "-p", "base=release/1.0")
	if code != 0 || r.Status != store.Success {
		t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
	}
	if c := p.children(r.ID); len(c) != 1 || c[0].Params["base"] != "release/1.0" {
		t.Errorf("children = %+v, want one with base release/1.0", c)
	}
	var created []string
	for _, c := range ghCalls(p.read("gh-argv.log")) {
		if len(c) > 1 && c[0] == "pr" && c[1] == "create" {
			created = c
		}
	}
	if !contains(created, "release/1.0") || created[indexOf(created, "--base")+1] != "release/1.0" {
		t.Errorf("pr create = %q, want --base release/1.0", created)
	}
	if body := p.read("pr-body.md"); !strings.Contains(body, "Closes #1") {
		t.Errorf("PR body = %q", body)
	}

	p = newDevProject(t, "1", "1")
	p.withCI(issuesEnv(t, numbered(1)))
	if code, r := p.runWorkflow(nil, "develop-issues", "-p", "base=main; touch injected"); code == 0 || r.Status != store.Failed {
		t.Errorf("code %d run %s, want a failed run", code, r.Status)
	}
	if f := find(t, p.dir, "injected"); f != "" {
		t.Errorf("the base was run as shell code: %s exists", f)
	}
	if strings.Contains(p.read("gh.log"), "pr create") {
		t.Error("a PR was opened for a refused base")
	}
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

// A full page of 50 issues ends cleanly (no "max iterations reached") and the report warns that
// more may be left. It runs 50 develop runs, so it is opt-in: DEV_FLOW_SLOW_TESTS=1.
func TestDevelopIssuesAtTheLimit(t *testing.T) {
	if os.Getenv("DEV_FLOW_SLOW_TESTS") != "1" {
		t.Skip("50 develop runs: set DEV_FLOW_SLOW_TESTS=1")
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
