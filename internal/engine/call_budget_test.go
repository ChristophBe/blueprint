package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// An orchestrator that calls a workflow per work item must get past the old cap
// of 100 calls, and still stop at maxCallsPerTree.
func TestCallLimitAllowsLongOrchestrators(t *testing.T) {
	leaf := wf(t, "name: leaf\nsteps: [{id: a, run: echo x}]")
	mid := wf(t, "name: mid\nsteps: [{id: l1, call: leaf}, {id: l2, call: leaf}, {id: l3, call: leaf}]")
	tests := []struct {
		name    string
		n       int // loop iterations, each is 1 call to mid plus 3 nested calls
		wantErr bool
	}{
		{"above the old cap of 100", 40, false},
		{"just below the cap", maxCallsPerTree / 4, false},
		{"one iteration past the cap", maxCallsPerTree/4 + 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caller := wf(t, fmt.Sprintf("name: caller\nsteps:\n  - id: l\n    loop:\n      max: %d\n      steps: [{id: c, call: mid}]\n", tt.n))
			_, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, Resolver: resolverOf(leaf, mid)}.Run(context.Background(), caller, nil)
			if tt.wantErr != (err != nil) {
				t.Fatalf("err = %v, want error: %v", err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "calls in one call tree") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
