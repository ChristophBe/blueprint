package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunPrintsDefers(t *testing.T) {
	project(t)
	wd := filepath.Join(".blueprint", "workflows")
	y := `
name: deferred
params: {fail: {default: "no"}}
steps:
  - id: cleanup
    defer:
      steps: [{id: tidy, run: 'echo tidy {{.run.status}}'}]
  - id: work
    run: if [ "{{.params.fail}}" = yes ]; then exit 4; fi
  - id: late
    defer:
      steps: [{id: never, run: echo never}]
`
	if err := os.WriteFile(filepath.Join(wd, "deferred.yaml"), []byte(y), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := do("run", "deferred")
	if code != 0 || !strings.Contains(out, "    success  tidy") {
		t.Fatalf("pass: %d\n%s\n%s", code, out, errOut)
	}

	code, out, errOut = do("run", "deferred", "-p", "fail=yes")
	if code != 1 || !strings.Contains(out, "failed   work") || !strings.Contains(out, "    success  tidy") ||
		!strings.Contains(out, "skipped  late") || !strings.Contains(errOut, `step "work" failed`) {
		t.Fatalf("fail: %d\n%s\n%s", code, out, errOut)
	}
}
