package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSessionCleanupDryRunAndDelete(t *testing.T) {
	var mu sync.Mutex
	deleted := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/identities/users/@currentUser":
			_, _ = w.Write([]byte(`{"id":"alice","name":"Alice"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions":
			_, _ = w.Write([]byte(`{"count":3,"items":[
				{"id":"s-1","name":"viya-cli-100","state":"idle","owner":"alice","creationTimeStamp":"2026-01-01T00:00:00Z"},
				{"id":"s-2","name":"viya-cli-run-200","state":"idle","owner":"alice","creationTimeStamp":"2026-01-01T00:00:00Z"},
				{"id":"s-3","name":"user-session","state":"idle","owner":"bob","creationTimeStamp":"2026-01-01T00:00:00Z"}
			]}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			id := strings.TrimPrefix(r.URL.Path, "/compute/sessions/")
			_, _ = w.Write([]byte(`{"id":"` + id + `","state":"idle","owner":"alice"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			deleted[strings.TrimPrefix(r.URL.Path, "/compute/sessions/")] = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("session", "--base-url", server.URL, "--access-token", "test-token", "-o", "json",
		"cleanup", "--filter-name", "viya-cli-", "--dry-run")
	if err != nil {
		t.Fatalf("dry-run error = %v, stdout = %s", err, stdout)
	}
	if len(deleted) != 0 {
		t.Fatalf("dry-run deleted %#v", deleted)
	}
	var dry sessionCleanupResult
	if err := json.Unmarshal([]byte(stdout), &dry); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if len(dry.Matched) != 2 || !dry.DryRun {
		t.Fatalf("dry run = %#v, want two matches", dry)
	}

	stdout, _, err = executeCLI("session", "--base-url", server.URL, "--access-token", "test-token", "-o", "json",
		"cleanup", "--filter-name", "viya-cli-", "--apply")
	if err != nil {
		t.Fatalf("cleanup error = %v, stdout = %s", err, stdout)
	}
	if !deleted["s-1"] || !deleted["s-2"] || deleted["s-3"] {
		t.Fatalf("deleted = %#v, want only viya-cli sessions", deleted)
	}
	var result sessionCleanupResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.OK || len(result.Deleted) != 2 {
		t.Fatalf("cleanup result = %#v", result)
	}
}

func TestSessionCleanupRequiresScopedSelector(t *testing.T) {
	stdout, _, err := executeCLI("session", "cleanup", "-o", "json")
	if err == nil {
		t.Fatalf("cleanup() error = nil, stdout = %s", stdout)
	}
	if !strings.Contains(stdout, "so cleanup is scoped") {
		t.Fatalf("stdout = %s, want scoped cleanup error", stdout)
	}
}

func TestSessionListFiltersByName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/compute/sessions" {
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":2,"items":[
			{"id":"s-1","name":"viya-cli-100","state":"idle"},
			{"id":"s-2","name":"other","state":"idle"}
		]}`))
	}))
	defer server.Close()

	stdout, _, err := executeCLI("session", "--base-url", server.URL, "--access-token", "test-token", "-o", "json",
		"list", "--filter-name", "VIYA-CLI")
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	if !strings.Contains(stdout, "s-1") || strings.Contains(stdout, "s-2") {
		t.Fatalf("stdout = %s, want only s-1", stdout)
	}
}

func TestRunArtifactDirWritesRunBundle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Studio"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/contexts/ctx-1/sessions":
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: run log\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("run listing\n"))
		case r.Method == http.MethodDelete && r.URL.Path == "/compute/sessions/session-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	artifactDir := t.TempDir()
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "test-token", "--artifact-dir", artifactDir, "-o", "json",
		"--code", "data _null_; put 'x'; run;")
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	for _, name := range []string{"program.sas", "log.txt", "listing.txt", "result.json", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(artifactDir, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
	manifestBytes, err := os.ReadFile(filepath.Join(artifactDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest artifactManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Kind != "run" || manifest.SessionID != "session-1" || manifest.JobID != "job-1" {
		t.Fatalf("manifest = %#v", manifest)
	}
	var body runResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.ArtifactDir != filepath.Clean(artifactDir) {
		t.Fatalf("artifactDir = %q, want %q", body.ArtifactDir, artifactDir)
	}
}

func TestRunFailureStillWritesArtifacts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"failed","jobConditionCode":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("ERROR: failed run\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	artifactDir := t.TempDir()
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "test-token", "--session-id", "session-1",
		"--artifact-dir", artifactDir, "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, stdout = %s", stdout)
	}
	if _, statErr := os.Stat(filepath.Join(artifactDir, "manifest.json")); statErr != nil {
		t.Fatalf("failed run did not write manifest: %v", statErr)
	}
	var body runResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.OK || body.Status != statusFailed {
		t.Fatalf("result = %#v, want failed status", body)
	}
	if len(body.Diagnostics) == 0 || body.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("result = %#v, want preserved diagnostics and complete log evidence", body)
	}
}
