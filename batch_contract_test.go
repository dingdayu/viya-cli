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

func TestBatchCollectRecoversFilesWithoutResubmittingJob(t *testing.T) {
	submitted := false
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			submitted = true
			t.Fatalf("batch collect resubmitted a job")
		case r.Method == http.MethodDelete:
			deleted = true
			t.Fatalf("batch collect deleted a file set")
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"program.log","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/program.log":
			_, _ = w.Write([]byte("NOTE: recovered synthetic SAS log\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf":
			_, _ = w.Write([]byte("{\\rtf1 recovered}"))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--expect-file", "ae.rtf")
	if err != nil {
		t.Fatalf("batch collect error = %v; stdout=%s", err, stdout)
	}
	if submitted || deleted {
		t.Fatalf("submitted=%t deleted=%t, want read-only recovery", submitted, deleted)
	}
	content, err := os.ReadFile(filepath.Join(dir, "files", "ae.rtf"))
	if err != nil || string(content) != "{\\rtf1 recovered}" {
		t.Fatalf("collected file = %q err=%v", content, err)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.OK || result.Deliverables.Status != deliverableCollected || len(result.Deliverables.Files) != 1 || result.Deliverables.Files[0].SHA256 == "" {
		t.Fatalf("result = %#v, want collected recovery with hash", result)
	}
	if !strings.HasPrefix(result.SourceVerification, "verified:") {
		t.Fatalf("source verification = %q, want verified job/file-set association", result.SourceVerification)
	}
}

func TestBatchCollectRejectsWrongJobFileSetAndPreservesSASLog(t *testing.T) {
	t.Run("wrong-file-set", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1" {
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-other","state":"completed","returnCode":0}`))
				return
			}
			t.Fatalf("unexpected request %s %s; mismatched job must be rejected before collecting", r.Method, r.URL.Path)
		}))
		defer server.Close()
		dir := t.TempDir()
		stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--expect-file", "ae.rtf")
		if err == nil || !strings.Contains(stdout, "batch.file_set_mismatch") {
			t.Fatalf("collect error = %v stdout=%s, want file-set mismatch rejection", err, stdout)
		}
	})
	t.Run("preserve-log", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"output/program.log","state":"completed","returnCode":0}`))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/ae.rtf":
				_, _ = w.Write([]byte("{\\rtf1 recovered}"))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/program.log":
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("NOTE: synthetic SAS log\\n"))
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		dir := t.TempDir()
		stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--expect-file", "output/ae.rtf")
		if err != nil {
			t.Fatalf("collect error = %v; stdout=%s", err, stdout)
		}
		var result batchCollectResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if !result.OK || result.LogFile != "output/program.log" || result.Evidence.Log.Status != evidenceComplete || result.Log == nil || result.Log.Path != "log.txt" {
			t.Fatalf("result = %#v", result)
		}
		content, err := os.ReadFile(filepath.Join(dir, "log.txt"))
		if err != nil || !strings.Contains(string(content), "synthetic SAS log") {
			t.Fatalf("preserved log = %q err=%v", content, err)
		}
	})
}

func TestBatchCollectIncompleteReturnsNonZero(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1" {
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"program.log","state":"completed","returnCode":0}`))
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	dir := t.TempDir()
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--expect-file", "ae.rtf")
	if err == nil {
		t.Fatalf("batch collect error = nil, want incomplete delivery; stdout=%s", stdout)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.Deliverables.Status != deliverableIncomplete || result.ErrorCode != "deliverables.incomplete" {
		t.Fatalf("result = %#v, want incomplete delivery", result)
	}
}

func TestBatchRunExpectFileWithoutArtifactDirIsRejectedBeforeSubmit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("batch run contacted Viya before preflight: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--code", "data _null_; run;", "--expect-file", "ae.rtf")
	if err == nil {
		t.Fatalf("batch run error = nil, want preflight failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "--expect-file requires --artifact-dir") {
		t.Fatalf("stdout = %s, want expect-file preflight", stdout)
	}
}

func TestBatchRunMissingReturnCodeIsNotSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--code", "data _null_; run;", "--context-id", "ctx-1")
	if err == nil {
		t.Fatalf("batch run error = nil, want unknown return code; stdout=%s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.ReturnCodeKnown || result.Status != statusUnknown || result.QC.Status != qcIncomplete {
		t.Fatalf("result = %#v, want unknown return code, not success", result)
	}
}
