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

func TestBatchCollectsExpectedFileWithHash(t *testing.T) {
	deleted := false
	downloaded := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/batch/fileSets/fs-1/files/program.sas":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs/job-1/output":
			_, _ = w.Write([]byte(`{"output":["done"],"errors":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/tlf.rtf":
			downloaded = true
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("{\\rtf1\\ansi synthetic TLF}"))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	artifactDir := filepath.Join(t.TempDir(), "run-1")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir, "--expect-file", "output/tlf.rtf")
	if err != nil {
		t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
	}
	if !downloaded {
		t.Fatal("expected file was not downloaded")
	}
	if !deleted {
		t.Fatal("file set was not cleaned up after successful collection")
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.Deliverables.complete() || result.Deliverables.Files[0].SHA256 == "" {
		t.Fatalf("deliverables = %#v, want collected file with hash", result.Deliverables)
	}
	target := filepath.Join(artifactDir, "files", "output", "tlf.rtf")
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read collected file: %v", err)
	}
	if string(content) != "{\\rtf1\\ansi synthetic TLF}" {
		t.Fatalf("collected content = %q", content)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "manifest.json")); err != nil {
		t.Fatalf("batch manifest missing: %v", err)
	}
}

func TestBatchMissingExpectedFileKeepsFileSetAndSeparatesExecution(t *testing.T) {
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/batch/fileSets/fs-1/files/program.sas":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs/job-1/output":
			_, _ = w.Write([]byte(`{"output":["done"],"errors":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/missing.pdf":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	artifactDir := filepath.Join(t.TempDir(), "run-2")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir, "--expect-file", "missing.pdf")
	if err == nil {
		t.Fatalf("batch run error = nil, want missing deliverable failure; stdout=%s", stdout)
	}
	if deleted {
		t.Fatal("file set was deleted before expected files were all collected")
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.Status != statusSucceeded {
		t.Fatalf("status = %q, want SAS execution succeeded", result.Status)
	}
	if result.OK || result.ErrorCode != "deliverables.incomplete" {
		t.Fatalf("result = %#v, want deliverable failure separate from execution", result)
	}
	if result.Deliverables.Files[0].Status != deliverableMissing {
		t.Fatalf("deliverable = %#v, want missing", result.Deliverables.Files[0])
	}
}

func TestWorkflowCheckFindsMissingFileAndOutputEscape(t *testing.T) {
	dir := t.TempDir()
	workflowPath := filepath.Join(dir, "workflow.yaml")
	if err := os.WriteFile(workflowPath, []byte(`version: 1
steps:
  - name: missing
    file: absent.sas
    log: ../escape.log
`), 0o600); err != nil {
		t.Fatalf("write workflow: %v", err)
	}
	stdout, _, err := executeCLI("workflow", "check", "--file", workflowPath, "-o", "json")
	if err == nil {
		t.Fatalf("workflow check error = nil, want issues; stdout=%s", stdout)
	}
	var result workflowCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || len(result.Issues) < 2 {
		t.Fatalf("result = %#v, want missing file and escaping output", result)
	}
	joined := stdout
	if !strings.Contains(joined, "absent.sas") || !strings.Contains(joined, "escapes the allowed directory") {
		t.Fatalf("stdout = %s, want both issues", stdout)
	}
}

func TestCodeAndFileAreMutuallyExclusive(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "p.sas")
	if err := os.WriteFile(program, []byte("data _null_; run;"), 0o600); err != nil {
		t.Fatalf("write program: %v", err)
	}
	for _, args := range [][]string{
		{"run", "--base-url", "https://example.invalid", "--access-token", "t", "--code", "x", "--file", program},
		{"jobs", "--base-url", "https://example.invalid", "--access-token", "t", "submit", "--code", "x", "--file", program},
		{"batch", "--base-url", "https://example.invalid", "--access-token", "t", "run", "--code", "x", "--file", program},
	} {
		stdout, _, err := executeCLI(args...)
		if err == nil {
			t.Fatalf("%v error = nil, want usage failure; stdout=%s", args, stdout)
		}
		if !strings.Contains(stdout, "not both") && !strings.Contains(stdout, "exactly one") {
			t.Fatalf("%v stdout = %s, want mutual exclusion error", args, stdout)
		}
	}
}
