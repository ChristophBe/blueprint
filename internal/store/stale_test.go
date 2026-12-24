package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func age(t *testing.T, s Store, id string, d time.Duration) {
	t.Helper()
	old := time.Now().Add(-d)
	for _, name := range []string{"run.json", aliveFile} {
		if err := os.Chtimes(filepath.Join(s.Dir(id), name), old, old); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestStaleRunsAreMarked(t *testing.T) {
	s := Store{Root: t.TempDir()}
	for _, r := range []Run{
		{ID: "fresh", Status: Running},
		{ID: "dead", Status: Running},
		{ID: "dead-done", Status: Success},
		{ID: "beating", Status: Pending},
	} {
		if err := s.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	age(t, s, "dead", time.Minute)
	age(t, s, "dead-done", time.Minute)
	age(t, s, "beating", time.Minute)
	if err := s.Touch("beating"); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"fresh": false, "dead": true, "dead-done": false, "beating": false}
	runs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != len(want) {
		t.Fatalf("runs = %d", len(runs))
	}
	for _, r := range runs {
		if r.Stale != want[r.ID] {
			t.Errorf("%s: stale = %v, want %v", r.ID, r.Stale, want[r.ID])
		}
	}
}

func TestStampChangesWithTheStore(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	if st, err := s.Stamp(); err != nil || st != "" {
		t.Fatalf("missing root: %q %v", st, err)
	}
	if err := s.Save(Run{ID: "a", Status: Running}); err != nil {
		t.Fatal(err)
	}
	one, _ := s.Stamp()
	if again, _ := s.Stamp(); again != one {
		t.Error("stamp of an untouched store changed")
	}
	age(t, s, "a", time.Hour)
	if aged, _ := s.Stamp(); aged == one {
		t.Error("stamp did not follow the run file")
	}
	if err := s.Save(Run{ID: "b", Status: Success}); err != nil {
		t.Fatal(err)
	}
	if added, _ := s.Stamp(); added == one {
		t.Error("stamp did not see the new run")
	}
}
