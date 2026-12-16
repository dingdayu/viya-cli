package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func requestedComputeFilePath(r *http.Request) string {
	segment := strings.TrimPrefix(r.URL.Path, "/compute/sessions/")
	if index := strings.Index(segment, "/files/"); index >= 0 {
		segment = segment[index+len("/files/"):]
	}
	segment = strings.TrimSuffix(segment, "/content")
	decoded := strings.ReplaceAll(segment, "~fs~", "/")
	if decoded == "" {
		return "/"
	}
	if !strings.HasPrefix(decoded, "/") {
		decoded = "/" + decoded
	}
	return path.Clean(decoded)
}

func TestValidateComputeFileIdentitySupportsFullPathAndParentName(t *testing.T) {
	requested := "/pubdata/demo/out/run-1/table.pdf"
	for _, tc := range []struct {
		name string
		path string
		file string
		ok   bool
	}{
		{"full path", requested, "table.pdf", true},
		{"full path without name", requested, "", true},
		{"parent and name", "/pubdata/demo/out/run-1", "table.pdf", true},
		{"wrong parent", "/pubdata/demo/out/other", "table.pdf", false},
		{"wrong name", "/pubdata/demo/out/run-1", "other.pdf", false},
		{"name traversal", "/pubdata/demo/out/run-1", "../table.pdf", false},
		{"name separator", "/pubdata/demo/out/run-1", "sub/table.pdf", false},
		{"name backslash", "/pubdata/demo/out/run-1", `sub\table.pdf`, false},
		{"relative path", "demo/out/run-1", "table.pdf", false},
		{"dot path", "/pubdata/demo/../demo/out/run-1", "table.pdf", false},
		{"empty path", "", "table.pdf", false},
		{"unsafe path", "/pubdata/demo/\x00/run-1", "table.pdf", false},
		{"full path wrong name", requested, "other.pdf", false},
	} {
		err := validateComputeFileIdentity(requested, tc.path, tc.file)
		if tc.ok && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%s: error = nil, want rejection", tc.name)
		}
	}
	if err := validateComputeFileIdentity("/table.pdf", "/", "table.pdf"); err != nil {
		t.Fatalf("root parent: unexpected error %v", err)
	}
}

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
			requested := requestedComputeFilePath(r)
			// Real deployments report the parent directory in path and the
			// single file name in name even with expandPath=true.
			_, _ = fmt.Fprintf(w, `{"version":1,"isDirectory":false,"readOnly":true,"name":%q,"path":%q,"size":%d}`, path.Base(requested), path.Dir(requested), len(pdf))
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
			requested := requestedComputeFilePath(r)
			_, _ = fmt.Fprintf(w, `{"version":1,"isDirectory":false,"readOnly":true,"name":%q,"path":%q,"size":%d}`, path.Base(requested), path.Dir(requested), len(pdf))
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
			Role:       "deliverable", Verify: "bytes", Allocation: "run", Deliver: "local",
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
	if output.DeliveryStatus != "saved" || output.DeliveryPath != output.RecoveredPath {
		t.Fatalf("output delivery = %#v", output)
	}
	content, err := os.ReadFile(filepath.Join(recoveryDir, filepath.FromSlash(output.RecoveredPath)))
	if err != nil || string(content) != string(pdf) {
		t.Fatalf("recovered output = %q err=%v", content, err)
	}

	// Verify-only recovery reads the original resource and checks the hash but
	// must not save a local delivery package or call it downloaded.
	record.Outputs[0].Deliver = ""
	record.Outputs[0].DeliveryPath = ""
	recordPath = filepath.Join(t.TempDir(), "run-record.json")
	writeRunRecordFile(t, recordPath, record)
	verifyDir := filepath.Join(t.TempDir(), "recovery-verify")
	stdout, _, err = executeCLI("recover", "--run-record", recordPath, "--artifact-dir", verifyDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("verify-only recover error = %v; stdout=%s", err, stdout)
	}
	var verifyResult recoverResult
	if err := json.Unmarshal([]byte(stdout), &verifyResult); err != nil {
		t.Fatal(err)
	}
	verifyOutput := verifyResult.Tasks[0].Outputs[0]
	if verifyOutput.Status != planDeliverableVerified || verifyOutput.DeliveryStatus != "" ||
		verifyOutput.RecoveredPath != "" || verifyOutput.DeliveryPath != "" {
		t.Fatalf("verify-only recovered output = %#v", verifyOutput)
	}
	if _, statErr := os.Stat(filepath.Join(verifyDir, "outputs")); !os.IsNotExist(statErr) {
		t.Fatalf("verify-only recovery wrote outputs directory: %v", statErr)
	}
}
