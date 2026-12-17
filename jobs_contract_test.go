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

func TestJobsExecuteMissingJobIDIsNotAccepted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
			_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"execute", "--request-id", "req-1")
	if err == nil {
		t.Fatalf("jobs execute error = nil, want missing job ID failure; stdout=%s", stdout)
	}
	var result jobExecutionActionResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.Status == statusAccepted || result.ErrorCode != "submit.missing_job_id" {
		t.Fatalf("result = %#v, want missing job ID failure, not accepted", result)
	}
}

func TestJobsExecuteWaitTimeoutIsNotAccepted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
			_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending","jobRequest":{"id":"req-1","version":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	artifactDir := t.TempDir()
	stdout, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "--timeout", "80ms", "-o", "json",
		"execute", "--request-id", "req-1", "--poll-interval", "10ms", "--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("jobs execute error = nil, want wait timeout; stdout=%s", stdout)
	}
	var result jobExecutionActionResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.Status == statusAccepted || result.JobID != "job-1" || result.ErrorCode != "execute.wait_failed" {
		t.Fatalf("result = %#v, want wait failure with preserved job ID", result)
	}
	if !result.Accepted {
		t.Fatalf("result = %#v, want accepted true once a remote job ID exists", result)
	}
	checkpoint, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "submitted-job.json"))
	if err != nil || !strings.Contains(string(checkpoint), "job-1") || !strings.Contains(string(checkpoint), "req-1") {
		t.Fatalf("submission checkpoint = %q err=%v", checkpoint, err)
	}
	if result.Status != statusTimedOut {
		t.Fatalf("status = %q, want timedOut", result.Status)
	}
	if !strings.Contains(strings.Join(result.Warnings, " "), "may still be running") {
		t.Fatalf("warnings = %#v, want remote-still-running warning", result.Warnings)
	}
}

func TestJobsExecuteRequestVersionMismatchIsNotVerified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
			_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":3}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending","jobRequest":{"id":"req-1","version":4}}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"execute", "--request-id", "req-1")
	if err == nil {
		t.Fatalf("jobs execute error = nil, want version mismatch; stdout=%s", stdout)
	}
	var result jobExecutionActionResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.ErrorCode != "request.version_mismatch" || result.RequestVersionSource != "job-response" {
		t.Fatalf("result = %#v, want version mismatch", result)
	}
}

func TestJobsExecuteWithoutRequestSnapshotMarksMetadataSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
			_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","logLocation":"/files/files/log-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/files/files/log-1/content":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: done\n"))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"execute", "--request-id", "req-1", "--poll-interval", "10ms")
	if err != nil {
		t.Fatalf("jobs execute error = %v; stdout=%s", err, stdout)
	}
	var result jobExecutionActionResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.RequestVersionSource != "pre-submit-read" || !strings.Contains(strings.Join(result.Warnings, " "), "no jobRequest snapshot") {
		t.Fatalf("result = %#v, want pre-submit metadata source warning", result)
	}
	if result.Status != statusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
}
