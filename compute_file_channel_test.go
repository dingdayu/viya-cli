package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeFileReadChannelVerifiesPlanOutputWithoutMount(t *testing.T) {
	if !sdkTypeSupportsComputeFileRead() {
		t.Skip("linked go-viya SDK does not expose Compute file reads; validate this contract under the candidate go.work")
	}
	pdf := []byte("%PDF-1.4\nstartxref\n0\n%%EOF\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: compute file channel ok\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/compute/sessions/session-1/files/") && strings.HasSuffix(r.URL.Path, "/content"):
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(pdf)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/compute/sessions/session-1/files/"):
			w.Header().Set("Content-Type", "application/vnd.sas.compute.file.properties+json")
			// Leave path empty so the contract test is independent of path
			// escaping; scope/clean-path checks still run client-side.
			_, _ = fmt.Fprintf(w, `{"version":1,"isDirectory":false,"readOnly":true,"name":"table.pdf","path":"","size":%d}`, len(pdf))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: compute-file-channel
storage:
  - name: shared
    serverRoot: /pubdata/demo
`)
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, "kind: compute-plan\nversion: 1\nname: channel\nproject: "+projectPath+"\ntasks:\n  - id: table\n    program: {file: table.sas}\n    outputs:\n      - name: table\n        storage: shared\n        path: out/table.pdf\n        verify: bytes\n")
	writeFileForTest(t, filepath.Join(dir, "table.sas"), "%put NOTE: table;\n")
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
	if err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || len(result.Tasks) != 1 || len(result.Tasks[0].Outputs) != 1 {
		t.Fatalf("result = %#v", result)
	}
	output := result.Tasks[0].Outputs[0]
	if output.Status != planDeliverableVerified || output.Source != "compute-file-session" ||
		output.Verification != "compute-file-sha256-and-format" ||
		output.SHA256 != sha256HexBytes(pdf) || !output.HandoffReady {
		t.Fatalf("output = %#v", output)
	}
}

func TestRecoverPlanOutputUsesComputeFileChannelWithoutMount(t *testing.T) {
	if !sdkTypeSupportsComputeFileRead() {
		t.Skip("linked go-viya SDK does not expose Compute file reads; validate this contract under the candidate go.work")
	}
	pdf := []byte("%PDF-1.4\nstartxref\n0\n%%EOF\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: recovered ok\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/compute/sessions/session-1/files/") && strings.HasSuffix(r.URL.Path, "/content"):
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(pdf)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/compute/sessions/session-1/files/"):
			w.Header().Set("Content-Type", "application/vnd.sas.compute.file.properties+json")
			_, _ = fmt.Fprintf(w, `{"version":1,"isDirectory":false,"readOnly":true,"name":"table.pdf","path":"","size":%d}`, len(pdf))
		default:
			t.Fatalf("unexpected request %s %s (recovery must be read-only)", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	record := runRecord{
		SchemaVersion: runRecordSchemaVersion, Kind: "compute-plan", Backend: "compute",
		RunID: "plan-channel", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		Status: submissionRemoteTerminated, QCPolicy: "errors",
		Environment: runEnvironment{Endpoint: server.URL, Backend: "compute"},
		IDs:         runRecordIDs{SessionID: "session-1", JobID: "job-1"},
		Tasks: []runRecordTask{{
			ID: "table", SessionID: "session-1", JobID: "job-1", State: "completed",
			Status: statusSucceeded, SubmissionStatus: submissionRemoteTerminated,
			QCPolicy: "errors", JobConditionKnown: true,
		}},
		Outputs: []runRecordOutput{{
			TaskID: "table", Name: "table", Storage: "shared", StorageRoot: "/pubdata/demo",
			DeclaredPath: "out/table.pdf", Path: "out/run-1/table.pdf",
			ServerPath: "/pubdata/demo/out/run-1/table.pdf",
			Role:       "deliverable", Verify: "bytes", Allocation: "run",
			Status: planDeliverableVerified, SHA256: sha256HexBytes(pdf),
		}},
	}
	recordPath := filepath.Join(t.TempDir(), "run-record.json")
	writeRunRecordFile(t, recordPath, record)
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err := executeCLI("recover", "--run-record", recordPath, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("recover error = %v; stdout=%s", err, stdout)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || !result.ReadOnly || len(result.Tasks) != 1 || len(result.Tasks[0].Outputs) != 1 {
		t.Fatalf("result = %#v", result)
	}
	output := result.Tasks[0].Outputs[0]
	if output.Status != planDeliverableVerified || output.Source != "compute-file-session" ||
		output.SHA256 != sha256HexBytes(pdf) || output.RecoveredPath == "" {
		t.Fatalf("output = %#v", output)
	}
	content, err := os.ReadFile(filepath.Join(recoveryDir, filepath.FromSlash(output.RecoveredPath)))
	if err != nil || string(content) != string(pdf) {
		t.Fatalf("recovered output = %q err=%v", content, err)
	}
}
