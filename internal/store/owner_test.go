package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveOwned(t *testing.T) {
	tests := []struct {
		name   string
		stored *Run   // run.json before the save; nil = not stored yet
		raw    string // raw run.json instead of stored
		save   Run
		err    error // errors.Is target
		fail   bool  // any other error
	}{
		{name: "first save", save: Run{ID: "r", Owner: "a"}},
		{name: "same owner", stored: &Run{ID: "r", Owner: "a"}, save: Run{ID: "r", Owner: "a", Status: Success}},
		{name: "taken over", stored: &Run{ID: "r", Owner: "b"}, save: Run{ID: "r", Owner: "a"}, err: ErrTakenOver},
		{name: "legacy run without owner", stored: &Run{ID: "r"}, save: Run{ID: "r", Owner: "a"}, err: ErrTakenOver},
		{name: "unreadable run", raw: "{not json", save: Run{ID: "r", Owner: "a"}, fail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Store{Root: t.TempDir()}
			if tt.stored != nil {
				must(t, s.Save(*tt.stored))
			}
			if tt.raw != "" {
				must(t, os.MkdirAll(s.Dir("r"), 0o755))
				must(t, os.WriteFile(filepath.Join(s.Dir("r"), "run.json"), []byte(tt.raw), 0o644))
			}
			err := s.SaveOwned(tt.save, tt.save.Owner)
			switch {
			case tt.err != nil && !errors.Is(err, tt.err), tt.fail && (err == nil || errors.Is(err, ErrTakenOver)), tt.err == nil && !tt.fail && err != nil:
				t.Fatalf("err = %v, want %v (fail = %v)", err, tt.err, tt.fail)
			}
			got, gerr := s.Get("r")
			if tt.err == nil && !tt.fail {
				// the owner survives the JSON round trip
				if gerr != nil || got.Owner != tt.save.Owner || got.Status != tt.save.Status {
					t.Errorf("stored = %+v err = %v, want %+v", got, gerr, tt.save)
				}
			} else if tt.err != nil && got.Owner == tt.save.Owner {
				t.Errorf("stored = %+v, a refused save was written", got)
			}
			if _, err := os.Stat(filepath.Join(s.Dir("r"), "lock")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("lock file left behind: %v", err)
			}
		})
	}
}

// Two resumes of one run both expect the old owner: the first swaps in its own,
// the second finds it changed and writes nothing. The paused engine, which
// still expects the old owner, is refused too.
func TestSaveOwnedIsACompareAndSwap(t *testing.T) {
	s := Store{Root: t.TempDir()}
	must(t, s.Save(Run{ID: "r", Owner: "old"}))
	must(t, s.SaveOwned(Run{ID: "r", Owner: "first"}, "old"))
	if err := s.SaveOwned(Run{ID: "r", Owner: "second"}, "old"); !errors.Is(err, ErrTakenOver) {
		t.Errorf("second resume: err = %v, want ErrTakenOver", err)
	}
	if err := s.SaveOwned(Run{ID: "r", Owner: "old", Status: Failed}, "old"); !errors.Is(err, ErrTakenOver) {
		t.Errorf("paused engine: err = %v, want ErrTakenOver", err)
	}
	if got, _ := s.Get("r"); got.Owner != "first" || got.Status == Failed {
		t.Errorf("stored = %+v, want the first resume untouched", got)
	}
}
