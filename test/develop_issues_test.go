package test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// children returns the stored runs called by run id (the child develop runs).
func (p *devProject) children(id string) []store.Run {
	p.t.Helper()
	files, _ := filepath.Glob(filepath.Join(p.dir, ".dev-flow", "runs", "*", "run.json"))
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

func TestDevelopIssues(t *testing.T) {
	tests := []struct {
		name         string
		env          []string
		wantChildren int
		wantPRs      int
		wantReport   []string
		noReport     []string
	}{
		{"every issue gets a PR", nil, 2, 2, []string{"#1: success", "#2: success"}, nil},
		{"a failed issue does not stop the batch", []string{"FAIL_ISSUE=1"}, 2, 1, []string{"#1: failed", "#2: success"}, nil},
		{"no issues", []string{"NO_ISSUES=1"}, 0, 0, []string{"No open issues found."}, []string{"#1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newDevProject(t, "1", "1")
			p.withCI(tt.env...)
			code, r := p.runWorkflow(nil, "develop-issues", "-p", "milestone=v1")
			if code != 0 || r.Status != store.Success {
				t.Fatalf("code %d run %s (%s)", code, r.Status, r.Error)
			}
			if n := len(p.children(r.ID)); n != tt.wantChildren {
				t.Errorf("child develop runs = %d, want %d", n, tt.wantChildren)
			}
			gh := p.read("gh.log")
			if n := strings.Count(gh, "pr create"); n != tt.wantPRs {
				t.Errorf("PRs opened = %d, want %d:\n%s", n, tt.wantPRs, gh)
			}
			if !strings.Contains(gh, "issue list --state open --limit 50 --json number,title,body --milestone v1") {
				t.Errorf("issue list call missing:\n%s", gh)
			}
			report, _ := r.Step("report")
			for _, want := range tt.wantReport {
				if !strings.Contains(report.Output, want) {
					t.Errorf("report lacks %q:\n%s", want, report.Output)
				}
			}
			for _, not := range tt.noReport {
				if strings.Contains(report.Output, not) {
					t.Errorf("report has %q:\n%s", not, report.Output)
				}
			}
			if tt.wantReport[0] == "#1: failed" && strings.Index(report.Output, "#1: failed") > strings.Index(report.Output, "#2: success") {
				t.Errorf("report order:\n%s", report.Output)
			}
			p.assertMainUntouched()
		})
	}
}
