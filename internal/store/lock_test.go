package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Lock creates nothing: an unknown id is not found and leaves no directory, and
// an id that is not a plain name (a path) is refused.
func TestLockCreatesNothing(t *testing.T) {
	tests := []struct {
		id       string
		notFound bool
	}{
		{id: "missing", notFound: true},
		{id: "../x"},
		{id: "a/b"},
		{id: ".."},
		{id: "."},
		{id: ""},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			root := t.TempDir()
			s := Store{Root: filepath.Join(root, "runs")}
			must(t, os.MkdirAll(s.Root, 0o755))
			unlock, err := s.Lock(tt.id)
			if err == nil {
				unlock()
				t.Fatal("Lock of an unknown or invalid run succeeded")
			}
			if errors.Is(err, ErrNotFound) != tt.notFound {
				t.Errorf("err = %v, want not found = %v", err, tt.notFound)
			}
			var left []string
			_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error { left = append(left, p); return nil })
			if len(left) != 2 { // root and runs
				t.Errorf("Lock left %v behind", left)
			}
		})
	}
}

// Beat refreshes the alive file for the owner of the run only.
func TestBeatIsGuardedByTheOwner(t *testing.T) {
	s := Store{Root: t.TempDir()}
	must(t, s.Save(Run{ID: "r", Status: Running, Owner: "a"}))
	if err := s.Beat("r", "a"); err != nil {
		t.Fatalf("owner: %v", err)
	}
	must(t, os.Remove(filepath.Join(s.Dir("r"), aliveFile)))
	if err := s.Beat("r", "b"); !errors.Is(err, ErrTakenOver) {
		t.Fatalf("err = %v, want ErrTakenOver", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir("r"), aliveFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a beat of a taken-over run touched the alive file: %v", err)
	}
	if err := s.Beat("gone", "a"); err == nil {
		t.Error("beat of a missing run succeeded")
	}
}

// A claim left by a crashed process expires after LockExpiry, which is what a
// waiting save has to outlast.
func TestLeftoverClaimExpires(t *testing.T) {
	s := Store{Root: t.TempDir()}
	must(t, s.Save(Run{ID: "r", Status: Running}))
	_, err := s.Lock("r") // never released: its process died
	must(t, err)
	if _, err := s.Lock("r"); err == nil {
		t.Fatal("a fresh claim was taken over")
	}
	old := time.Now().Add(-LockExpiry - time.Second)
	must(t, os.Chtimes(filepath.Join(s.Dir("r"), "lock"), old, old))
	unlock, err := s.Lock("r")
	if err != nil {
		t.Fatalf("expired claim: %v", err)
	}
	unlock()
}
