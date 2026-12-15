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

func TestJobsExecuteUsesDeployedRequestPath(t *testing.T) {
	var sawInlineSubmit bool
	var sawRequestSubmit bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
			_, _ = w.Write([]byte(`{"id":"req-1","name":"ADAE Flow","version":3,"modifiedTimeStamp":"2026-02-03T04:05:06Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
			sawRequestSubmit = true
			if r.ContentLength > 0 {
				t.Fatalf("request submit body length = %d, want empty", r.ContentLength)
			}
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending","jobRequest":{"id":"req-1","version":3}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobs":
			sawInlineSubmit = true
			_, _ = w.Write([]byte(`{"id":"inline"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","logLocation":"/files/files/log-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/files/files/log-1/content":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: deployed flow completed\n"))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("jobs", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"execute", "--request-id", "req-1", "--poll-interval", "10ms")
	if err != nil {
		t.Fatalf("jobs execute error = %v; stdout=%s", err, stdout)
	}
	if sawInlineSubmit {
		t.Fatal("jobs execute submitted inline code instead of the deployed request")
	}
	if !sawRequestSubmit {
		t.Fatal("jobs execute did not call the request jobs endpoint")
	}
	var result jobExecutionActionResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.RequestID != "req-1" || result.RequestVersion != 3 || result.JobID != "job-1" {
		t.Fatalf("result = %#v, want request metadata and job", result)
	}
	if result.RequestModifiedTime == "" || result.Status != statusSucceeded {
		t.Fatalf("result = %#v, want modified time and success", result)
	}
}

func TestJobsExecuteDoesNotSubmitWhenRequestIsMissing(t *testing.T) {
	submitted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/jobExecution/jobRequests/missing" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
			return
		}
		if r.URL.Path == "/jobExecution/jobRequests/missing/jobs" {
			submitted = true
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	stdout, _, err := executeCLI("jobs", "--base-url", server.URL, "--access-token", "t",
		"execute", "--request-id", "missing")
	if err == nil {
		t.Fatalf("jobs execute error = nil, want missing request failure; stdout=%s", stdout)
	}
	if submitted {
		t.Fatal("missing request was submitted")
	}
}

func TestStudioExportCodeRejectsEmptyCodeWithoutWriting(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/studioDevelopment/code" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":"   "}`))
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	out := filepath.Join(t.TempDir(), "generated.sas")
	stdout, _, err := executeCLI("studio", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"export-code", "--source", "content", "--path", "/Users/me/flow.flw", "--out", out)
	if err == nil {
		t.Fatalf("studio export error = nil, want empty-code failure; stdout=%s", stdout)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatal("studio export wrote an empty review file")
	}
	if !strings.Contains(stdout, "studio.empty_code") {
		t.Fatalf("stdout = %s, want empty-code error code", stdout)
	}
}

func TestStudioExportCodeWritesFileWithoutExecuting(t *testing.T) {
	executed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/studioDevelopment/code":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":"data _null_; put 'review'; run;"}`))
		case strings.Contains(r.URL.Path, "/compute/sessions") && strings.HasSuffix(r.URL.Path, "/jobs"):
			executed = true
			t.Fatalf("studio export executed a Compute job")
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	out := filepath.Join(t.TempDir(), "generated.sas")
	stdout, _, err := executeCLI("studio", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"export-code", "--source", "content", "--path", "/Users/me/flow.flw",
		"--media-type", "application/vnd.sas.dataflow", "--out", out)
	if err != nil {
		t.Fatalf("studio export error = %v; stdout=%s", err, stdout)
	}
	if executed {
		t.Fatal("studio export executed generated code")
	}
	content, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read generated code: %v", err)
	}
	if !strings.Contains(string(content), "review") {
		t.Fatalf("generated code = %q", content)
	}
	var result studioExportResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.Executed || result.SHA256 == "" {
		t.Fatalf("result = %#v, want not executed and hashed", result)
	}

	// A second export to the same path must fail rather than overwrite.
	if _, _, err := executeCLI("studio", "--base-url", server.URL, "--access-token", "t",
		"export-code", "--source", "content", "--path", "/Users/me/flow.flw", "--out", out); err == nil {
		t.Fatal("studio export overwrote an existing file without --force")
	}
}
