package test

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// ghLines returns the logged gh calls that start with prefix.
func ghLines(log, prefix string) []string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

const (
	issueListBase = "issue list --state open --limit 50 --search -linked:pr --json number,title,body"
	allSuccess    = "Issues (success = PR opened):\n#1: success\n#2: success\n"
)

func TestDevelopIssues(t *testing.T) {
	tests := []struct {
		name         string
		env          []string
		args         []string
		wantIssueCmd string // the exact `gh issue list` call (the fake log drops the shell quotes)
		wantChildren int
		wantPRs      int
		wantReport   string            // the whole report output
		wantBranches []string          // pushed to origin
		wantParams   map[string]string // params every child develop run must have besides prompt and issue
	}{
		{
			name: "milestone", args: []string{"-p", "milestone=v1"},
			wantIssueCmd: issueListBase + " --milestone v1", wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
			wantBranches: []string{"feature/add-greeting-issue-1", "feature/add-greeting-issue-2"},
			wantParams:   map[string]string{"base": "main", "test_cmd": "make test"},
		},
		{
			name: "label", args: []string{"-p", "label=bug"},
			wantIssueCmd: issueListBase + " --label bug", wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "milestone and label with quotes", args: []string{"-p", "milestone=Q3 'beta'", "-p", "label=a b"},
			wantIssueCmd: issueListBase + " --milestone Q3 'beta' --label a b", wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "a shell injection stays a value", args: []string{"-p", "label=x'; touch injected; '"},
			wantIssueCmd: issueListBase + " --label x'; touch injected; '", wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
		},
		{
			name: "base and test_cmd reach the children", args: []string{"-p", "base=main", "-p", "test_cmd=test -f ok.txt"},
			wantIssueCmd: issueListBase, wantChildren: 2, wantPRs: 2, wantReport: allSuccess,
			wantParams: map[string]string{"base": "main", "test_cmd": "test -f ok.txt"},
		},
		{
			name: "a failed issue does not stop the batch", env: []string{"FAIL_ISSUE=1"},
			wantIssueCmd: issueListBase, wantChildren: 2, wantPRs: 1,
			wantReport: "Issues (success = PR opened):\n#1: failed\n#2: success\n",
		},
		{
			name: "exactly one issue", env: []string{"ISSUES=1"},
			wantIssueCmd: issueListBase, wantChildren: 1, wantPRs: 1,
			wantReport: "Issues (success = PR opened):\n#1: success\n",
		},
		{
			name: "three issues end cleanly after the last", env: []string{"ISSUES=3"},
			wantIssueCmd: issueListBase, wantChildren: 3, wantPRs: 3,
			wantReport: "Issues (success = PR opened):\n#1: success\n#2: success\n#3: success\n",
		},
		{
			name: "no issues", env: []string{"ISSUES=0"},
			wantIssueCmd: issueListBase, wantReport: "No open issues found.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newDevProject(t, "1", "1")
			p.withCI(tt.env...)
			code, r := p.runWorkflow(nil, "develop-issues", tt.args...)
			if code != 0 || r.Status != store.Success {
				t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
			}
			children := p.children(r.ID)
			if len(children) != tt.wantChildren {
				t.Errorf("child develop runs = %d, want %d", len(children), tt.wantChildren)
			}
			for _, c := range children {
				n := c.Params["issue"]
				for k, v := range tt.wantParams {
					if c.Params[k] != v {
						t.Errorf("issue %s: param %s = %q, want %q", n, k, c.Params[k], v)
					}
				}
				want := "Implement issue #" + n + ": Title " + n + "\n\nBody " + n
				if !strings.Contains(c.Params["prompt"], want) {
					t.Errorf("issue %s: prompt = %q, want it to contain %q", n, c.Params["prompt"], want)
				}
			}
			gh := p.read("gh.log")
			if n := strings.Count(gh, "pr create"); n != tt.wantPRs {
				t.Errorf("PRs opened = %d, want %d:\n%s", n, tt.wantPRs, gh)
			}
			if lines := ghLines(gh, "issue list"); len(lines) != 1 || lines[0] != tt.wantIssueCmd {
				t.Errorf("issue list calls = %q, want exactly %q", lines, tt.wantIssueCmd)
			}
			if _, err := os.Stat(filepath.Join(p.dir, "injected")); err == nil {
				t.Error("a param was run as shell code")
			}
			report, ok := r.Step("report")
			if !ok {
				t.Fatal("no report step")
			}
			if report.Output != tt.wantReport {
				t.Errorf("report = %q, want %q", report.Output, tt.wantReport)
			}
			branches := git(t, p.origin, "branch", "--list", "feature/*")
			for _, b := range tt.wantBranches {
				if !strings.Contains(branches, b) {
					t.Errorf("branch %s was not pushed:\n%s", b, branches)
				}
			}
			p.assertMainUntouched()
		})
	}
}

// A full page of 50 issues ends cleanly (no "max iterations reached") and the report warns that
// more may be left.
func TestDevelopIssuesAtTheLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("50 develop runs")
	}
	p := newDevProject(t, "1", "1")
	p.withCI("ISSUES=50")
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
