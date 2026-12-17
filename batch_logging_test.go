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

func TestBatchDefaultLogDiscoveryCollectsFormalDelivery(t *testing.T) {
	var deleted bool
	var mu sync.Mutex
	var requestBody map[string]any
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
			mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&requestBody)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files":
			_, _ = w.Write([]byte(`{"count":3,"items":[{"name":"program.sas"},{"name":"program.log"},{"name":"output/ae.rtf"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/program.log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: naturally produced Batch SAS log\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/ae.rtf":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("{\\rtf1\\ansi default log discovery}"))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "run")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir, "--expect-file", "output/ae.rtf")
	if err != nil {
		t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.LogFile != "program.log" || result.Log == nil || result.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("result = %#v, want discovered file-set SAS log", result)
	}
	if result.LogDiscovery == nil || result.LogDiscovery.Status != "selected" ||
		result.LogDiscovery.Channel != "batch-file-set" || !result.LogDiscovery.ByteVerified {
		t.Fatalf("log discovery = %#v", result.LogDiscovery)
	}
	content, err := os.ReadFile(filepath.Join(artifactDir, "log.txt"))
	if err != nil || !strings.Contains(string(content), "naturally produced") {
		t.Fatalf("log.txt = %q err=%v", content, err)
	}
	if !deleted {
		t.Fatal("successful formal delivery did not clean up the file set")
	}
	mu.Lock()
	body := requestBody
	mu.Unlock()
	if body["version"] != float64(1) {
		t.Fatalf("request version = %#v, want 1", body["version"])
	}
	for _, field := range []string{"logFile", "listFile", "outputDir"} {
		if value, ok := body[field]; ok && value != "" {
			t.Fatalf("v1 request carried v2 field %s=%#v", field, value)
		}
	}
}

func TestBatchDefaultLogDiscoveryAmbiguousFailsFormalAndKeepsFileSet(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"count":3,"items":[{"name":"program.log"},{"name":"other.log"},{"name":"output/ae.rtf"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/ae.rtf":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("{\\rtf1\\ansi ambiguous log}"))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "run")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--code", "data _null_; run;", "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir, "--expect-file", "output/ae.rtf")
	if err == nil {
		t.Fatalf("ambiguous log passed formal delivery: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.ErrorCode != "evidence.incomplete" || !result.FileSetKept || deleted {
		t.Fatalf("result = %#v deleted=%t, want formal missing-log failure with kept file set", result, deleted)
	}
	if result.LogDiscovery == nil || result.LogDiscovery.Status != "ambiguous" || len(result.LogDiscovery.Candidates) != 2 {
		t.Fatalf("log discovery = %#v", result.LogDiscovery)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "log.txt")); !os.IsNotExist(err) {
		t.Fatalf("ambiguous log was written to log.txt: %v", err)
	}
}

func TestBatchCollectLogFileSelectsExistingFileSetLogOnly(t *testing.T) {
	var mu sync.Mutex
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		if r.Method != http.MethodGet {
			writes++
		}
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/program.log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: existing file-set log\n"))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "collect")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--log-file", "program.log")
	if err != nil {
		t.Fatalf("collect error = %v; stdout=%s", err, stdout)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.LogFile != "program.log" || result.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("result = %#v", result)
	}
	if result.LogDiscovery == nil || result.LogDiscovery.Channel != "batch-file-set" || result.LogDiscovery.Source != "explicit-log-file" {
		t.Fatalf("log discovery = %#v", result.LogDiscovery)
	}
	content, err := os.ReadFile(filepath.Join(dir, "log.txt"))
	if err != nil || !strings.Contains(string(content), "existing file-set log") {
		t.Fatalf("log.txt = %q err=%v", content, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 0 {
		t.Fatalf("collect wrote remotely %d times", writes)
	}
}

func TestBatchCollectRejectsPodOrNASLogFileSelection(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Fatalf("preflight rejection contacted Viya: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	for _, value := range []string{"/pubdata/demo/program.log", "shared:out/program.log"} {
		_, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"collect", "--file-set", "fs-1", "--artifact-dir", t.TempDir(), "--log-file", value)
		if err == nil {
			t.Fatalf("collect --log-file %q was accepted", value)
		}
	}
	if requests != 0 {
		t.Fatalf("preflight made %d requests", requests)
	}
}

func TestBatchRemLogPathV1V2AndCollectionChannels(t *testing.T) {
	t.Run("absolute-no-mount-reference-only", func(t *testing.T) {
		var mu sync.Mutex
		var body map[string]any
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
				mu.Lock()
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Unlock()
				_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
			case r.Method == http.MethodDelete:
				deleted = true
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"run", "--code", "data _null_; run;", "--context-id", "ctx-1", "--poll-interval", "10ms",
			"--artifact-dir", filepath.Join(t.TempDir(), "run"),
			"--rem-log-path", "/pubdata/any/program.log")
		if err != nil {
			t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
		}
		var result batchRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if !result.OK || result.Evidence.Log.Status != evidenceReference || result.LogFile != "/pubdata/any/program.log" {
			t.Fatalf("result = %#v, want reference-only Pod log", result)
		}
		if result.LogDiscovery == nil || result.LogDiscovery.Status != "reference_only" ||
			result.LogDiscovery.Channel != "reference-only" || result.LogDiscovery.ByteVerified {
			t.Fatalf("log discovery = %#v", result.LogDiscovery)
		}
		if deleted {
			t.Fatal("file set deleted although only a reference log was recorded")
		}
		mu.Lock()
		requestBody := body
		mu.Unlock()
		if requestBody["version"] != float64(2) || requestBody["logFile"] != "/pubdata/any/program.log" {
			t.Fatalf("request body = %#v", requestBody)
		}
		if requestBody["listFile"] != "" || requestBody["outputDir"] != "" {
			t.Fatalf("unexpected v2 extra fields: %#v", requestBody)
		}
	})

	t.Run("absolute-mapped-local-collected", func(t *testing.T) {
		localRoot := t.TempDir()
		outDir := filepath.Join(localRoot, "out")
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFileForTest(t, filepath.Join(outDir, "program.log"), "NOTE: mapped Pod log\n")
		projectPath := filepath.Join(t.TempDir(), "project.yaml")
		writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: mapped-log
storage:
  - name: shared
    serverRoot: /pubdata/demo
`)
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
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/ae.rtf":
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write([]byte("{\\rtf1\\ansi mapped log}"))
			case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
				deleted = true
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		artifactDir := filepath.Join(t.TempDir(), "run")
		stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"run", "--code", "data _null_; run;", "--context-id", "ctx-1", "--poll-interval", "10ms",
			"--artifact-dir", artifactDir, "--expect-file", "output/ae.rtf",
			"--rem-log-path", "/pubdata/demo/out/program.log",
			"--project", projectPath, "--mount", "shared="+localRoot)
		if err != nil {
			t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
		}
		var result batchRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if !result.OK || result.Evidence.Log.Status != evidenceComplete || !deleted {
			t.Fatalf("result = %#v deleted=%t", result, deleted)
		}
		if result.LogDiscovery == nil || result.LogDiscovery.Channel != "mapped-local" || !result.LogDiscovery.ByteVerified {
			t.Fatalf("log discovery = %#v", result.LogDiscovery)
		}
		content, err := os.ReadFile(filepath.Join(artifactDir, "log.txt"))
		if err != nil || !strings.Contains(string(content), "mapped Pod log") {
			t.Fatalf("log.txt = %q err=%v", content, err)
		}
	})

	t.Run("bare-rem-path-relative-to-output-dir", func(t *testing.T) {
		var body map[string]any
		listed := false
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
				_ = json.NewDecoder(r.Body).Decode(&body)
				_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files":
				listed = true
				_, _ = w.Write([]byte(`{"count":1,"items":[{"name":"program.sas"}]}`))
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"run", "--code", "data _null_; run;", "--context-id", "ctx-1", "--poll-interval", "10ms",
			"--artifact-dir", filepath.Join(t.TempDir(), "run"),
			"--rem-log-path", "program.log", "--output-dir", "/pubdata/demo/out")
		if err != nil {
			t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
		}
		var result batchRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if body["version"] != float64(2) || body["logFile"] != "program.log" || body["outputDir"] != "/pubdata/demo/out" {
			t.Fatalf("request body = %#v", body)
		}
		if !listed {
			t.Fatal("bare rem-log-path did not check the verified file set metadata")
		}
		if result.LogDiscovery == nil || result.LogDiscovery.Status != "reference_only" ||
			result.LogDiscovery.Path != "/pubdata/demo/out/program.log" || result.LogDiscovery.Channel != "reference-only" {
			t.Fatalf("log discovery = %#v", result.LogDiscovery)
		}
	})
}

func TestBatchAdapterValidationRejectsV2FieldsInV1BeforeNetwork(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Fatalf("invalid request contacted Viya: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	cases := []struct {
		name string
		args []string
	}{
		{"run-v1-rem-path", []string{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "run", "--code", "data _null_; run;", "--batch-adapter", "rest-v1", "--rem-log-path", "/pubdata/log/program.log"}},
		{"submit-v1-rem-path", []string{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--batch-adapter", "rest-v1", "--rem-log-path", "/pubdata/log/program.log"}},
		{"submit-invalid-relative-dir", []string{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--rem-log-path", "out/program.log"}},
		{"submit-trust-evil-rem-path", []string{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--rem-log-path", "/pubdata/../etc/passwd"}},
		{"submit-v1-output-dir", []string{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--batch-adapter", "rest-v1", "--output-dir", "/pubdata/out"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := executeCLI(tc.args...)
			if err == nil {
				t.Fatal("invalid request was accepted")
			}
		})
	}
	if requests != 0 {
		t.Fatalf("invalid requests made %d network requests", requests)
	}
}

func TestBatchSubmitRequestVersionsAndV2Shape(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/batch/jobs" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"job-1","state":"pending"}`))
	}))
	defer server.Close()
	for _, args := range [][]string{
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1"},
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--rem-log-path", "/pubdata/log/program.log"},
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--output-dir", "/pubdata/out", "--list-file", "p.lst"},
	} {
		if stdout, _, err := executeCLI(args...); err != nil {
			t.Fatalf("%v error = %v stdout=%s", args, err, stdout)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("bodies = %#v", bodies)
	}
	if bodies[0]["version"] != float64(1) {
		t.Fatalf("v1 body = %#v", bodies[0])
	}
	for _, field := range []string{"logFile", "listFile", "outputDir"} {
		if value, ok := bodies[0][field]; ok && value != "" {
			t.Fatalf("v1 body carried v2 field %s=%#v", field, value)
		}
	}
	if bodies[1]["version"] != float64(2) || bodies[1]["logFile"] != "/pubdata/log/program.log" {
		t.Fatalf("v2 body = %#v", bodies[1])
	}
	if bodies[1]["listFile"] != "" || bodies[1]["outputDir"] != "" {
		t.Fatalf("unexpected v2 body fields: %#v", bodies[1])
	}
	if bodies[2]["version"] != float64(2) || bodies[2]["outputDir"] != "/pubdata/out" || bodies[2]["listFile"] != "p.lst" {
		t.Fatalf("v2 native output body = %#v", bodies[2])
	}
}

func TestCandidateSDKVersionedBatchMediaTypes(t *testing.T) {
	if !sdkTypeSupportsBatchReceipt() {
		t.Skip("linked go-viya SDK does not expose CreateBatchJobWithReceipt; validate under candidate go.work")
	}
	var mu sync.Mutex
	var contentTypes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/batch/jobs" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		mu.Lock()
		contentTypes = append(contentTypes, r.Header.Get("Content-Type"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"job-1","state":"pending"}`))
	}))
	defer server.Close()
	for _, args := range [][]string{
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1"},
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "submit", "--file-set", "fs-1", "--program", "p.sas", "--context-id", "ctx-1", "--rem-log-path", "/pubdata/log/program.log"},
	} {
		if stdout, _, err := executeCLI(args...); err != nil {
			t.Fatalf("%v error = %v stdout=%s", args, err, stdout)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(contentTypes) != 2 {
		t.Fatalf("content types = %#v", contentTypes)
	}
	if !strings.Contains(contentTypes[0], "version=1") || !strings.Contains(contentTypes[1], "version=2") {
		t.Fatalf("content types = %#v, want versioned v1/v2 media types", contentTypes)
	}
}

func TestBatchLogNASFlagIsHiddenAndNewSurfacesRejectIt(t *testing.T) {
	runHelp, _, err := executeCLI("batch", "run", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(runHelp, "--log-nas") || strings.Contains(runHelp, "--log-file") {
		t.Fatalf("batch run help still exposes removed log flags:\n%s", runHelp)
	}
	if !strings.Contains(runHelp, "--rem-log-path") {
		t.Fatalf("batch run help is missing --rem-log-path:\n%s", runHelp)
	}
	collectHelp, _, err := executeCLI("batch", "collect", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(collectHelp, "--log-nas") {
		t.Fatalf("batch collect help still exposes --log-nas:\n%s", collectHelp)
	}
	if !strings.Contains(collectHelp, "--log-file") {
		t.Fatalf("batch collect help is missing --log-file:\n%s", collectHelp)
	}
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Fatalf("rejected legacy flag contacted Viya")
	}))
	defer server.Close()
	for _, args := range [][]string{
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "run", "--code", "x", "--log-nas", "shared:out/program.log"},
		{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json", "collect", "--file-set", "fs-1", "--log-nas", "shared:out/program.log"},
	} {
		_, _, err := executeCLI(args...)
		if err == nil {
			t.Fatalf("legacy --log-nas was accepted: %v", args)
		}
	}
	if requests != 0 {
		t.Fatalf("legacy flag rejection made %d requests", requests)
	}
}

func TestLegacyBatchNASLogRunRecordRecoversReadOnly(t *testing.T) {
	var mu sync.Mutex
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		if r.Method != http.MethodGet {
			writes++
		}
		mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1" {
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	localRoot := t.TempDir()
	writeFileForTest(t, filepath.Join(localRoot, "out", "program.log"), "NOTE: historical NAS log\n")
	record := runRecord{
		SchemaVersion: runRecordSchemaVersion, Kind: "batch-run", Backend: "batch",
		RunID: "legacy-batch", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		Status: submissionAccepted, LogFile: "shared:out/program.log", QCPolicy: "batch-return-code",
		Environment: runEnvironment{Endpoint: server.URL, Backend: "batch"},
		IDs:         runRecordIDs{FileSetID: "fs-1", JobID: "job-1"},
		LogNAS: &runRecordOutput{
			Name: "out/program.log", Storage: "shared", StorageRoot: "/pubdata/demo",
			DeclaredPath: "out/program.log", Path: "out/program.log",
			ServerPath: "/pubdata/demo/out/program.log", Role: "log",
		},
	}
	recordPath := filepath.Join(t.TempDir(), "run-record.json")
	writeRunRecordFile(t, recordPath, record)
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err := executeCLI("recover", "--run-record", recordPath, "--artifact-dir", recoveryDir,
		"--mount", "shared="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("legacy recovery error = %v; stdout=%s", err, stdout)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || !result.ReadOnly || result.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("legacy recovery = %#v", result)
	}
	content, err := os.ReadFile(filepath.Join(recoveryDir, "log.txt"))
	if err != nil || !strings.Contains(string(content), "historical NAS log") {
		t.Fatalf("recovered log = %q err=%v", content, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 0 {
		t.Fatalf("legacy recovery wrote remotely %d times", writes)
	}
}
