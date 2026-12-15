package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPrepareArtifactDirIsExclusive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run-1")
	first, err := prepareArtifactDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.RunID == "" {
		t.Fatal("artifact session has no run ID")
	}
	// A second run must not reuse the same evidence directory while the first
	// holds the lock.
	if _, err := prepareArtifactDir(dir); err == nil {
		t.Fatal("concurrent artifact directory was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.Close()
	if _, err := prepareArtifactDir(dir); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("populated artifact directory error = %v", err)
	}
}

func TestPlanOutputClaimsAreExclusiveAndReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out", "t-14-1-1.pdf")
	first, err := claimPlanOutputPaths([]string{path})
	if err != nil {
		t.Fatalf("first claim error = %v", err)
	}
	if _, err := claimPlanOutputPaths([]string{path}); err == nil || !strings.Contains(err.Error(), "already claimed") {
		t.Fatalf("second claim error = %v, want already claimed", err)
	}
	first()
	second, err := claimPlanOutputPaths([]string{path})
	if err != nil {
		t.Fatalf("claim after release error = %v", err)
	}
	second()
}

func TestPrepareArtifactDirConcurrentAttemptsFail(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "race")
	holder, err := prepareArtifactDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []error
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session, err := prepareArtifactDir(dir)
			if err == nil {
				session.Close()
				return
			}
			mu.Lock()
			failures = append(failures, err)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(failures) != 8 {
		t.Fatalf("concurrent attempts failed %d times, want 8", len(failures))
	}
	for _, failure := range failures {
		if !strings.Contains(failure.Error(), "in use") && !strings.Contains(failure.Error(), "not empty") {
			t.Fatalf("unexpected concurrency error: %v", failure)
		}
	}
}
