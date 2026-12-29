package store

import (
	"os"
	"path/filepath"
	"strings"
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

func TestLockIsExclusiveUntilReleasedOrAbandoned(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(Run{ID: "r", Status: Stopped}); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.Lock("r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock("r"); err == nil {
		t.Fatal("a second claim must be refused")
	}
	unlock()
	unlock, err = s.Lock("r")
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	// an abandoned claim (its owner died) is taken over
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(s.Dir("r"), "lock"), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock("r"); err != nil {
		t.Errorf("abandoned claim: %v", err)
	}
	unlock()
}

// Taking over an expired claim leaves nothing behind, a fresh claim is never
// taken, and a late release of a replaced claim does not remove the new one.
func TestLockTakeoverIsClean(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(Run{ID: "r", Status: Stopped}); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(s.Dir("r"), "lock")
	staleUnlock, err := s.Lock("r")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.Lock("r") // takes over
	if err != nil {
		t.Fatal(err)
	}
	staleUnlock() // the old owner wakes up late
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("the late release removed the new claim: %v", err)
	}
	if _, err := s.Lock("r"); err == nil {
		t.Error("the new claim must hold")
	}
	unlock()
	left, err := os.ReadDir(s.Dir("r"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if strings.HasPrefix(e.Name(), "lock") {
			t.Errorf("%s left behind", e.Name())
		}
	}
}

func TestRemoveExpired(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lock")
	if err := removeExpired(path); err != nil {
		t.Errorf("no file: %v", err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeExpired(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a fresh claim was removed: %v", err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := removeExpired(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the expired claim is still there: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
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

func TestResumable(t *testing.T) {
	tests := []struct {
		status string
		stale  bool
		want   bool
	}{
		{Stopped, false, true},
		{Failed, false, true},
		{Running, true, true},
		{Pending, true, true},
		{Running, false, false}, // alive: another process runs it
		{Pending, false, false},
		{Success, false, false},
	}
	for _, tt := range tests {
		if got := (Run{Status: tt.status, Stale: tt.stale}).Resumable(); got != tt.want {
			t.Errorf("%s stale=%v: Resumable = %v, want %v", tt.status, tt.stale, got, tt.want)
		}
	}
}

func TestStoppedRunRoundTripsAndIsNeverStale(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(Run{ID: "a", Workflow: "w", Status: Stopped, Vars: map[string]string{"k": "v"}, Name: "n"}); err != nil {
		t.Fatal(err)
	}
	age(t, s, "a", time.Hour)
	r, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != Stopped || r.Stale || r.Vars["k"] != "v" || r.Name != "n" || !r.Resumable() {
		t.Errorf("run = %+v", r)
	}
}

func fakeNow(t *testing.T, at *time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return *at }
	t.Cleanup(func() { now = old })
}

func TestTouchRefreshesAnExistingAliveFile(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(Run{ID: "a", Status: Running}); err != nil {
		t.Fatal(err)
	}
	if err := s.Touch("a"); err != nil { // creates the file
		t.Fatal(err)
	}
	age(t, s, "a", time.Hour)
	if r, _ := s.Get("a"); !r.Stale {
		t.Fatal("aged run is not stale")
	}
	if err := s.Touch("a"); err != nil { // Chtimes path
		t.Fatal(err)
	}
	r, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if r.Stale {
		t.Error("Get: a touched run is stale")
	}
	if err := s.Touch("missing-dir"); err == nil {
		t.Error("touching a run without a dir must fail")
	}
}

func TestSaveOfAFinishedRunDropsTheAliveFile(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(Run{ID: "a", Status: Running}); err != nil {
		t.Fatal(err)
	}
	if err := s.Touch("a"); err != nil {
		t.Fatal(err)
	}
	alive := filepath.Join(s.Dir("a"), aliveFile)
	if _, err := os.Stat(alive); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(Run{ID: "a", Status: Success}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(alive); !os.IsNotExist(err) {
		t.Errorf("alive file of a finished run: %v", err)
	}
}

func TestStampFollowsTheClockAndStaleEdge(t *testing.T) {
	s := Store{Root: t.TempDir()}
	if err := s.Save(Run{ID: "a", Status: Running}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(s.Dir("a"), "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	at := fi.ModTime().Add(time.Second)
	fakeNow(t, &at)
	before, _ := s.Stamp()
	if r, _ := s.Get("a"); r.Stale {
		t.Fatal("fresh run is stale")
	}
	// no file changes, but the clock crosses StaleAfter
	at = fi.ModTime().Add(StaleAfter + time.Second)
	after, _ := s.Stamp()
	if after == before {
		t.Error("stamp did not change when the run went stale")
	}
	if r, _ := s.Get("a"); !r.Stale {
		t.Error("run is not stale after StaleAfter")
	}
	// the bucket is shorter than StaleAfter
	at = at.Add(StaleAfter / 2)
	if later, _ := s.Stamp(); later == after {
		t.Error("stamp bucket is longer than StaleAfter/2")
	}
}

func TestStampSkipsFilesAndUnreadableRuns(t *testing.T) {
	s := Store{Root: t.TempDir()}
	at := time.Now()
	fakeNow(t, &at)
	if err := os.WriteFile(filepath.Join(s.Root, "stray.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(s.Root, "empty"), 0o755); err != nil { // no run.json
		t.Fatal(err)
	}
	st, err := s.Stamp()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(st, "stray") || !strings.Contains(st, "empty;") {
		t.Errorf("stamp = %q", st)
	}
}
