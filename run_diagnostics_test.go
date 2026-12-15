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

func TestParseSASDiagnostics(t *testing.T) {
	t.Parallel()

	log := "NOTE: hello\nERROR: bad option\n  WARNING: check this\nNOTE: done\n"
	diagnostics := parseSASDiagnostics(log, false)
	if len(diagnostics) != 2 {
		t.Fatalf("diagnostics = %#v, want error and warning", diagnostics)
	}
	if diagnostics[0].Severity != "error" || diagnostics[0].Line != 2 {
		t.Fatalf("first diagnostic = %#v, want error on line 2", diagnostics[0])
	}
	if diagnostics[1].Severity != "warning" || diagnostics[1].Line != 3 {
		t.Fatalf("second diagnostic = %#v, want warning on line 3", diagnostics[1])
	}

	withNotes := parseSASDiagnostics(log, true)
	if len(withNotes) != 4 {
		t.Fatalf("diagnostics with notes = %#v, want 4", withNotes)
	}
}

func TestWriteSASArtifacts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	result := runResult{
		OK:               true,
		ContextID:        "ctx-1",
		SessionID:        "session-1",
		JobID:            "job-1",
		State:            "completed",
		JobConditionCode: 0,
		Log:              "ERROR: check\n",
		Listing:          "listing\n",
	}
	diagnostics := []sasDiagnostic{{Severity: "error", Line: 1, Message: "ERROR: check"}}

	got, err := writeSASArtifacts(dir, "run", "data _null_; run;", result, diagnostics)
	if err != nil {
		t.Fatalf("writeSASArtifacts() error = %v", err)
	}
	if got != filepath.Clean(dir) {
		t.Fatalf("dir = %q, want %q", got, dir)
	}
	for _, name := range []string{"program.sas", "log.txt", "listing.txt", "result.json", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}

	manifestBytes, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest artifactManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Kind != "run" {
		t.Fatalf("kind = %q, want run", manifest.Kind)
	}
	if manifest.SessionID != "session-1" || manifest.JobID != "job-1" {
		t.Fatalf("manifest IDs = %#v", manifest)
	}
	if manifest.Diagnostics != 1 || manifest.ProgramSHA256 == "" || manifest.LogSHA256 == "" {
		t.Fatalf("manifest = %#v, want hashes and diagnostics", manifest)
	}
}

func TestSkillsInstall(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	stdout, _, err := executeCLI("skills", "install", "--dir", dir)
	if err != nil {
		t.Fatalf("skills install error = %v, stdout = %s", err, stdout)
	}
	target := filepath.Join(dir, "clinical-stats", "SKILL.md")
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read installed skill: %v", err)
	}
	if !strings.Contains(string(content), "Clinical Statistics") {
		t.Fatalf("skill content = %q, want clinical skill", content)
	}
	if !strings.Contains(stdout, "installed clinical-stats") {
		t.Fatalf("stdout = %q, want install message", stdout)
	}
}

func TestRunCommandReturnsDiagnosticsAndArtifacts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Studio"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/contexts/ctx-1/sessions":
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("ERROR: bad option\nWARNING: check this\nNOTE: done\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("listing\n"))
		case r.Method == http.MethodDelete && r.URL.Path == "/compute/sessions/session-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	artifactDir := t.TempDir()
	stdout, _, err := executeCLI("run",
		"--base-url", server.URL,
		"--access-token", "test-token",
		"--artifact-dir", artifactDir,
		"--include-notes",
		"--qc", "off",
		"-o", "json",
		"--code", "data _null_; run;",
	)
	if err == nil {
		t.Fatalf("executeCLI() error = nil, want QC failure for a completed job with a SAS ERROR")
	}

	var body runResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.OK || body.Status != statusFailed || body.State != "completed" {
		t.Fatalf("result = %#v, want completed execution classified failed by QC", body)
	}
	if body.ErrorCode != "qc.sas_error" || body.Phase != "qc" {
		t.Fatalf("errorCode=%q phase=%q, want qc.sas_error/qc", body.ErrorCode, body.Phase)
	}
	if len(body.Diagnostics) != 3 {
		t.Fatalf("diagnostics = %#v, want error/warning/note", body.Diagnostics)
	}
	if body.ArtifactDir != filepath.Clean(artifactDir) {
		t.Fatalf("artifactDir = %q, want %q", body.ArtifactDir, artifactDir)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "manifest.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
}

func TestRunFailOnWarningGate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("WARNING: check this\nNOTE: done\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("run",
		"--base-url", server.URL,
		"--access-token", "test-token",
		"--session-id", "session-1",
		"--fail-on-warning",
		"-o", "json",
		"--code", "data _null_; run;",
	)
	if err == nil {
		t.Fatalf("run() error = nil, stdout = %s", stdout)
	}
	var body runResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.OK || !strings.Contains(body.Error, "warnings") {
		t.Fatalf("result = %#v, want warning gate failure", body)
	}
}
