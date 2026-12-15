package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestBatchRunUploadsSubmitsWaitsAndCleansUp(t *testing.T) {
	var mu sync.Mutex
	uploaded := ""
	deletedFileSet := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"batch-ctx","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			var body struct {
				ContextID string `json:"contextId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.ContextID != "batch-ctx" {
				t.Fatalf("file set context = %q, want batch-ctx", body.ContextID)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"fs-1","contextId":"batch-ctx"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/batch/fileSets/fs-1/files/program.sas":
			uploaded = r.Header.Get("Content-Type")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			var body struct {
				FileSetID       string `json:"fileSetId"`
				SASProgramName  string `json:"sasProgramName"`
				Version         int    `json:"version"`
				LauncherOptions struct {
					BatchContextID string `json:"batchContextId"`
					JobName        string `json:"jobName"`
				} `json:"launcherOptions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode job request: %v", err)
			}
			if body.FileSetID != "fs-1" || body.SASProgramName != "program.sas" || body.Version != 1 {
				t.Fatalf("job request = %#v", body)
			}
			if body.LauncherOptions.BatchContextID != "batch-ctx" || body.LauncherOptions.JobName != "program.sas" {
				t.Fatalf("launcher options = %#v", body.LauncherOptions)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"batch-job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/batch-job-1":
			_, _ = w.Write([]byte(`{"id":"batch-job-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs/batch-job-1/output":
			_, _ = w.Write([]byte(`{"output":["hello from batch"],"errors":[],"version":1}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			deletedFileSet = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "test-token", "-o", "json",
		"run", "--code", "data _null_; put 'hello'; run;", "--program", "program.sas", "--include-output")
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	if uploaded != "application/octet-stream" {
		t.Fatalf("upload content type = %q", uploaded)
	}
	if !deletedFileSet {
		t.Fatal("file set was not deleted")
	}
	var body batchRunResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !body.OK || body.JobID != "batch-job-1" || body.FileSetID != "fs-1" {
		t.Fatalf("result = %#v", body)
	}
	if len(body.Output) != 1 || body.Output[0] != "hello from batch" {
		t.Fatalf("output = %#v", body.Output)
	}
}

func TestBatchRunKeepFileSetSkipsCleanup(t *testing.T) {
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"batch-ctx","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			_, _ = w.Write([]byte(`{"id":"batch-job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/batch-job-1":
			_, _ = w.Write([]byte(`{"id":"batch-job-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs/batch-job-1/output":
			_, _ = w.Write([]byte(`{"output":[],"errors":[],"version":1}`))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
	}))
	defer server.Close()

	_, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "test-token",
		"run", "--code", "data _null_; run;", "--keep-file-set")
	if err != nil {
		t.Fatalf("executeCLI() error = %v", err)
	}
	if deleted {
		t.Fatal("file set was deleted despite --keep-file-set")
	}
}

func TestBatchSubmitRequiresFileSetAndProgram(t *testing.T) {
	stdout, _, err := executeCLI("batch", "submit", "--file-set", "", "-o", "json")
	if err == nil {
		t.Fatalf("submit() error = nil, stdout = %s", stdout)
	}
	if !strings.Contains(stdout, "--file-set is required") {
		t.Fatalf("stdout = %s, want file-set error", stdout)
	}
}

func TestBatchContextsGetByName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/batch/contexts/@item" {
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
		if got := r.URL.Query().Get("name"); got != "SAS Batch" {
			t.Fatalf("name query = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"batch-ctx","name":"SAS Batch","state":"running"}`))
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "test-token", "contexts", "--name", "SAS Batch")
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	if !strings.Contains(stdout, "batch-ctx") || !strings.Contains(stdout, "SAS Batch") {
		t.Fatalf("stdout = %s, want batch context table", stdout)
	}
}
