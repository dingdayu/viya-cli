package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionCleanupDryRunFalseWithoutApplyDoesNotDelete(t *testing.T) {
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = true
		}
		t.Fatalf("cleanup contacted the server before authorization: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	stdout, _, err := executeCLI("session", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"cleanup", "--filter-name", "viya-cli-", "--dry-run=false")
	if err == nil {
		t.Fatalf("cleanup error = nil, want --apply requirement; stdout=%s", stdout)
	}
	if deleted {
		t.Fatal("cleanup deleted a session without --apply")
	}
	if !strings.Contains(stdout, "--dry-run=false alone does not delete") {
		t.Fatalf("stdout = %s, want explicit --apply requirement", stdout)
	}
}

func TestSessionEvidenceRecoversJobWithoutResubmitting(t *testing.T) {
	created := false
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			created = true
			t.Fatalf("session evidence created a job")
		case r.Method == http.MethodDelete:
			deleted = true
			t.Fatalf("session evidence deleted a session")
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/s-1/jobs/j-1":
			_, _ = w.Write([]byte(`{"id":"j-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/s-1/jobs/j-1/log":
			_, _ = w.Write([]byte(`{"count":1,"start":0,"limit":1000,"items":[{"type":"line","line":"NOTE: recovered"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/s-1/jobs/j-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("listing"))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	stdout, _, err := executeCLI("session", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"evidence", "--session-id", "s-1", "--job-id", "j-1", "--artifact-dir", dir)
	if err != nil {
		t.Fatalf("session evidence error = %v; stdout=%s", err, stdout)
	}
	if created || deleted {
		t.Fatalf("created=%t deleted=%t, want read-only recovery", created, deleted)
	}
	if _, err := os.Stat(filepath.Join(dir, "log.txt")); err != nil {
		t.Fatalf("recovered log missing: %v", err)
	}
	var result sessionEvidenceResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.OK || !result.JobConditionKnown || result.SYSCC == nil || *result.SYSCC != 0 || result.Log != "" {
		t.Fatalf("result = %#v, want bounded successful recovery", result)
	}
}

func TestSessionCleanupSkipsAnotherUsersSessionAndRechecksBeforeDelete(t *testing.T) {
	deleted := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/identities/users/@currentUser":
			_, _ = w.Write([]byte(`{"id":"alice","name":"Alice"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions":
			_, _ = w.Write([]byte(`{"count":2,"items":[
				{"id":"s-other","name":"viya-cli-other","state":"idle","owner":"bob"},
				{"id":"s-race","name":"viya-cli-race","state":"idle","owner":"alice"}
			]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/s-race":
			_, _ = w.Write([]byte(`{"id":"s-race","name":"viya-cli-race","state":"running","owner":"alice"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			deleted[strings.TrimPrefix(r.URL.Path, "/compute/sessions/")] = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("session", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"cleanup", "--filter-name", "viya-cli-", "--apply")
	if err == nil {
		t.Fatalf("cleanup error = nil, want skipped-session failure; stdout=%s", stdout)
	}
	if len(deleted) != 0 {
		t.Fatalf("deleted = %#v, want no deletions", deleted)
	}
	var result sessionCleanupResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if len(result.Deleted) != 0 || len(result.Skipped) != 2 {
		t.Fatalf("result = %#v, want both sessions skipped", result)
	}
	if !strings.Contains(strings.Join([]string{result.Skipped[0].Error, result.Skipped[1].Error}, " "), "owned by") ||
		!strings.Contains(strings.Join([]string{result.Skipped[0].Error, result.Skipped[1].Error}, " "), "active") {
		t.Fatalf("skipped = %#v, want owner and state reasons", result.Skipped)
	}
}
