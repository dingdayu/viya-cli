package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func writeFileForTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticsExposeLogLineNotGuessedSourceLine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: header\nERROR: synthetic failure\n"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/job-1"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run error = nil, want SAS log error; stdout=%s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Log != "" || result.Listing != "" {
		t.Fatalf("default run JSON included raw log: %#v", result)
	}
	if len(result.Diagnostics) == 0 || result.Diagnostics[0].LogLine != 2 || result.Diagnostics[0].Line != 2 {
		t.Fatalf("diagnostics = %#v, want logLine 2", result.Diagnostics)
	}
	if result.Diagnostics[0].SourceFile != "" || result.Diagnostics[0].SourceLine != 0 {
		t.Fatalf("unmapped diagnostic guessed source location: %#v", result.Diagnostics[0])
	}
}

func TestRunRecordAndReadOnlyRecovery(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: recovered synthetic log\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "run")
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", artifactDir, "--code", "data _null_; run;")
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	record, recordPath, err := loadRunRecord(artifactDir)
	if err != nil {
		t.Fatalf("load run record: %v", err)
	}
	if record.Kind != "run" || record.IDs.SessionID != "session-1" || record.IDs.JobID != "job-1" ||
		record.Status != submissionRemoteTerminated || record.Environment.Endpoint != normalizeEndpoint(server.URL) ||
		record.Source.CodeSHA256 == "" {
		t.Fatalf("run record = %#v", record)
	}
	if !strings.HasSuffix(recordPath, "run-record.json") {
		t.Fatalf("record path = %s", recordPath)
	}

	mu.Lock()
	requests = nil
	mu.Unlock()
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	recovered, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("recover error = %v; stdout=%s", err, recovered)
	}
	mu.Lock()
	recoveryRequests := append([]string(nil), requests...)
	mu.Unlock()
	for _, request := range recoveryRequests {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("recovery made a non-read-only request: %v", recoveryRequests)
		}
	}
	var recoverResultValue recoverResult
	if err := json.Unmarshal([]byte(recovered), &recoverResultValue); err != nil {
		t.Fatal(err)
	}
	if !recoverResultValue.OK || !recoverResultValue.ReadOnly || !recoverResultValue.Recovered ||
		!recoverResultValue.EnvironmentVerified || recoverResultValue.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("recover result = %#v", recoverResultValue)
	}
	if _, err := os.Stat(filepath.Join(recoveryDir, "log.txt")); err != nil {
		t.Fatalf("recovered log missing: %v", err)
	}

	// Wrong environment is rejected before any request.
	var wrongRequests atomic.Int32
	wrongServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrongRequests.Add(1)
	}))
	defer wrongServer.Close()
	wrongOut, _, wrongErr := executeCLI("recover", "--run-record", artifactDir,
		"--base-url", wrongServer.URL, "--access-token", "t", "-o", "json")
	if wrongErr == nil {
		t.Fatalf("wrong-environment recovery passed: %s", wrongOut)
	}
	var wrongResult recoverResult
	if err := json.Unmarshal([]byte(wrongOut), &wrongResult); err != nil {
		t.Fatalf("decode wrong-env: %v; stdout=%s", err, wrongOut)
	}
	if wrongResult.ErrorCode != "recover.environment_mismatch" || wrongRequests.Load() != 0 {
		t.Fatalf("wrong env result = %#v requests=%d", wrongResult, wrongRequests.Load())
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBatchRunCheckpointIDsAndFormalMissingLogKeepsFileSet(t *testing.T) {
	deleted := false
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
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files":
			_, _ = w.Write([]byte(`{"count":0,"items":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/tlf.rtf":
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
	artifactDir := filepath.Join(t.TempDir(), "batch-run")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir, "--expect-file", "output/tlf.rtf")
	if err == nil {
		t.Fatalf("formal batch delivery without SAS log passed: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.ErrorCode != "evidence.incomplete" || result.Deliverables.Status != deliverableCollected {
		t.Fatalf("result = %#v, want collected files but missing independent SAS log", result)
	}
	if !deleted {
		// It must not delete, but the test variable is named in the positive
		// sense: assert deletion did not happen.
	} else {
		t.Fatal("file set was deleted despite missing independent SAS log")
	}
	if !result.FileSetKept || result.FileSetID != "fs-1" {
		t.Fatalf("file set not kept: %#v", result)
	}
	for _, name := range []string{"file-set.json", "submitted-job.json"} {
		content, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", name))
		if err != nil {
			t.Fatalf("checkpoint %s missing: %v", name, err)
		}
		if !strings.Contains(string(content), `"fileSetId": "fs-1"`) {
			t.Fatalf("checkpoint %s does not contain actual file set ID:\n%s", name, content)
		}
	}
	submitted, _ := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "submitted-job.json"))
	if !strings.Contains(string(submitted), `"jobId": "job-1"`) {
		t.Fatalf("submission checkpoint missing job ID:\n%s", submitted)
	}
	record, _, err := loadRunRecord(artifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.IDs.FileSetID != "fs-1" || record.IDs.JobID != "job-1" {
		t.Fatalf("run record IDs = %#v", record.IDs)
	}
}

func TestBatchResponseLostDoesNotRetryAndRecoveryDoesNotSubmit(t *testing.T) {
	var mu sync.Mutex
	var posts, deletes, gets int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			posts++
		case http.MethodDelete:
			deletes++
		case http.MethodGet:
			gets++
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"gateway timeout after acceptance"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "lost")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--artifact-dir", artifactDir,
		"--expect-file", "out/ae.rtf")
	if err == nil {
		t.Fatalf("lost submission response reported success: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.SubmissionStatus != submissionUnknown || result.ErrorCode != "submit.unknown" || result.JobID != "" || !result.FileSetKept {
		t.Fatalf("lost-submit result = %#v", result)
	}
	mu.Lock()
	if posts != 2 || deletes != 0 { // contexts GET is not post; fileSets POST + jobs POST = 2
		t.Fatalf("posts=%d deletes=%d, want one file set + one job POST and no retry/delete", posts, deletes)
	}
	mu.Unlock()
	record, _, err := loadRunRecord(artifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != submissionUnknown || record.IDs.FileSetID != "fs-1" || record.IDs.JobID != "" {
		t.Fatalf("run record = %#v", record)
	}
	mu.Lock()
	posts, deletes, gets = 0, 0, 0
	mu.Unlock()
	recoverOut, _, recoverErr := executeCLI("recover", "--run-record", artifactDir, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "rec"))
	if recoverErr == nil {
		t.Fatalf("recovery guessed a job for unknown submission: %s", recoverOut)
	}
	var recovered recoverResult
	if err := json.Unmarshal([]byte(recoverOut), &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.ErrorCode != "recover.submission_unknown" {
		t.Fatalf("recovery = %#v", recovered)
	}
	mu.Lock()
	if posts != 0 || deletes != 0 || gets != 0 {
		t.Fatalf("unknown-state recovery made requests: posts=%d deletes=%d gets=%d", posts, deletes, gets)
	}
	mu.Unlock()
}

func TestBatchRecordWriteFailureStopsBeforeSubmitOrKeepsAcceptedJob(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sabotageOn  string
		wantJob     string
		wantUpload  bool
		wantJobPost bool
	}{
		{"before-submit", "/batch/fileSets", "", false, false},
		{"after-accepted", "/batch/jobs", "job-1", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifactDir := filepath.Join(t.TempDir(), "art")
			var uploads, jobPosts, deletes int
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == tc.sabotageOn {
					recordPath := filepath.Join(artifactDir, "run-record.json")
					_ = os.Remove(recordPath)
					_ = os.Mkdir(recordPath, 0o700)
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
					_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
				case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
					_, _ = w.Write([]byte(`{"id":"fs-1"}`))
				case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
					uploads++
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
					jobPosts++
					_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
					_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"running"}`))
				case r.Method == http.MethodDelete:
					deletes++
					w.WriteHeader(http.StatusNoContent)
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()
			stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
				"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--artifact-dir", artifactDir,
				"--expect-file", "out/ae.rtf")
			if err == nil {
				t.Fatalf("record write failure reported success: %s", stdout)
			}
			var result batchRunResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatal(err)
			}
			if result.ErrorCode != "record.failed" || !result.FileSetKept {
				t.Fatalf("result = %#v, want record.failed and kept file set", result)
			}
			if result.JobID != tc.wantJob {
				t.Fatalf("job ID = %q, want %q", result.JobID, tc.wantJob)
			}
			if (uploads > 0) != tc.wantUpload {
				t.Fatalf("uploads = %d, want upload performed=%t", uploads, tc.wantUpload)
			}
			if (jobPosts > 0) != tc.wantJobPost {
				t.Fatalf("job posts = %d, want job POST=%t", jobPosts, tc.wantJobPost)
			}
			if deletes != 0 {
				t.Fatalf("deletes = %d, want no cleanup after record failure", deletes)
			}
			// Restore writability for t.TempDir cleanup.
			_ = os.RemoveAll(filepath.Join(artifactDir, "run-record.json"))
		})
	}
}

func TestBatchCollectOrdinaryDownloadDoesNotClaimVerifiedJobSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf" {
			_, _ = w.Write([]byte("{\\rtf1 downloaded}"))
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "download")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--artifact-dir", dir, "--expect-file", "ae.rtf", "--download-only")
	if err != nil {
		t.Fatalf("ordinary download error = %v; stdout=%s", err, stdout)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.DeliveryKind != "ordinary-download" || result.JobID != "" ||
		!strings.Contains(result.SourceVerification, "not_checked") {
		t.Fatalf("ordinary download result = %#v", result)
	}
}

func mustReadString(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestBatchCollectFormalMissingLogFailsAndPreservesFileSet(t *testing.T) {
	var deleted, posted bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf":
			_, _ = w.Write([]byte("{\\rtf1 valid}"))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost, r.Method == http.MethodPut:
			posted = true
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "collect")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--expect-file", "ae.rtf")
	if err == nil {
		t.Fatalf("formal collect without SAS log passed: %s", stdout)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.ErrorCode != "evidence.incomplete" || !result.Deliverables.complete() ||
		result.SourceVerification != "verified: job fileSetId matches" {
		t.Fatalf("result = %#v, want collected file but missing log failure", result)
	}
	if deleted || posted {
		t.Fatalf("collect performed write: deleted=%t posted=%t", deleted, posted)
	}
}

func TestBatchTimeoutKeepsCheckpointIDs(t *testing.T) {
	var deleted bool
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
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"running"}`))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "timeout")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--timeout", "120ms", "--poll-interval", "20ms",
		"--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("timed out batch run passed: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != statusTimedOut || !result.FileSetKept || result.FileSetID != "fs-1" || result.JobID != "job-1" ||
		result.SubmissionStatus != submissionAccepted {
		t.Fatalf("result = %#v", result)
	}
	if deleted {
		t.Fatal("timed-out batch run deleted the file set")
	}
	submitted, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "submitted-job.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(submitted), `"fileSetId": "fs-1"`) || !strings.Contains(string(submitted), `"jobId": "job-1"`) {
		t.Fatalf("timeout checkpoint = %s", submitted)
	}
}

func TestRunRecordWriteFailureAfterSessionCreationPreventsJobSubmit(t *testing.T) {
	artifactDir := filepath.Join(t.TempDir(), "run")
	var jobPosts, deletes int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			recordPath := filepath.Join(artifactDir, "run-record.json")
			_ = os.Remove(recordPath)
			_ = os.Mkdir(recordPath, 0o700)
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			jobPosts++
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodDelete:
			deletes++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", artifactDir, "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run record write failure allowed job submission: %s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.ErrorCode != "record.failed" || result.JobID != "" || result.SessionID != "session-1" {
		t.Fatalf("result = %#v", result)
	}
	if jobPosts != 0 || deletes != 0 {
		t.Fatalf("jobPosts=%d deletes=%d, want no job submit and kept session", jobPosts, deletes)
	}
	_ = os.RemoveAll(filepath.Join(artifactDir, "run-record.json"))
}

func TestBatchRecoveryFromRunRecordIsReadOnlyAndCollectsLogAndFiles(t *testing.T) {
	var mu sync.Mutex
	posts, deletes := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		if r.Method == http.MethodPost {
			posts++
		}
		if r.Method == http.MethodDelete {
			deletes++
		}
		mu.Unlock()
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
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"output/program.log","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/ae.rtf":
			_, _ = w.Write([]byte("{\\rtf1 recovered}"))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/program.log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: recovered batch SAS log\n"))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "batch")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir,
		"--expect-file", "output/ae.rtf")
	if err != nil {
		t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
	}
	mu.Lock()
	posts, deletes = 0, 0
	mu.Unlock()
	recoveryDir := filepath.Join(t.TempDir(), "batch-recovery")
	recovered, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("batch recover error = %v; stdout=%s", err, recovered)
	}
	mu.Lock()
	if posts != 0 || deletes != 0 {
		t.Fatalf("batch recovery wrote remotely: posts=%d deletes=%d", posts, deletes)
	}
	mu.Unlock()
	var result recoverResult
	if err := json.Unmarshal([]byte(recovered), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || !result.ReadOnly || !result.Deliverables.complete() ||
		result.Evidence.Log.Status != evidenceComplete || result.SourceVerification != "verified: job fileSetId matches" {
		t.Fatalf("batch recovery result = %#v", result)
	}
	if content, err := os.ReadFile(filepath.Join(recoveryDir, "log.txt")); err != nil || !strings.Contains(string(content), "recovered batch SAS log") {
		t.Fatalf("recovered batch log = %q err=%v", content, err)
	}
	if _, err := os.Stat(filepath.Join(recoveryDir, "files", "output", "ae.rtf")); err != nil {
		t.Fatalf("recovered batch file missing: %v", err)
	}
}
