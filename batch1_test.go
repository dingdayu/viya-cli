package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dingdayu/go-viya"
)

func writeOfficialProfileCache(t *testing.T, dir string, value string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(value), 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
}

func authStatusJSON(t *testing.T, args ...string) (authStatusResult, string, error) {
	t.Helper()
	call := append([]string{"auth", "status", "-o", "json"}, args...)
	stdout, _, err := executeCLI(call...)
	var result authStatusResult
	if decodeErr := json.Unmarshal([]byte(stdout), &result); decodeErr != nil {
		t.Fatalf("decode auth status: %v; stdout=%s", decodeErr, stdout)
	}
	return result, stdout, err
}

func TestAuthStatusSelectsOfficialProfilesDeterministically(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{
	  "Default": {"sas-endpoint":"https://default.example","access-token":"default-secret","expiry":"2099-01-01T00:00:00Z"},
	  "other": {"sas-endpoint":"https://other.example","access-token":"other-secret","expiry":"2099-01-01T00:00:00Z"}
	}`)
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	result, stdout, err := authStatusJSON(t, "--sas-config-dir", dir)
	if err != nil {
		t.Fatalf("auth status error = %v; stdout=%s", err, stdout)
	}
	if result.Profile != "Default" || result.Endpoint != "https://default.example" {
		t.Fatalf("result = %#v, want Default profile", result)
	}
	if strings.Contains(stdout, "default-secret") || strings.Contains(stdout, "other-secret") {
		t.Fatalf("auth status leaked a token: %s", stdout)
	}

	result, stdout, err = authStatusJSON(t, "--sas-config-dir", dir, "--profile", "other")
	if err != nil {
		t.Fatalf("auth status --profile error = %v; stdout=%s", err, stdout)
	}
	if result.Profile != "other" || result.Endpoint != "https://other.example" {
		t.Fatalf("result = %#v, want other profile", result)
	}
}

func TestAuthStatusRequiresExplicitChoiceWhenProfilesAreAmbiguous(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{
	  "beta": {"sas-endpoint":"https://beta.example","access-token":"b"},
	  "alpha": {"sas-endpoint":"https://alpha.example","access-token":"a"}
	}`)
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	_, stdout, err := authStatusJSON(t, "--sas-config-dir", dir)
	if err == nil {
		t.Fatalf("auth status error = nil, want ambiguous profile failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "alpha, beta") {
		t.Fatalf("stdout = %s, want sorted profile candidates", stdout)
	}
}

func TestAuthStatusUsesSASCLIProfileEnvironment(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{
	  "Default": {"sas-endpoint":"https://default.example","access-token":"d"},
	  "work": {"sas-endpoint":"https://work.example","access-token":"w"}
	}`)
	t.Setenv("SAS_CLI_PROFILE", "work")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	result, _, err := authStatusJSON(t, "--sas-config-dir", dir)
	if err != nil {
		t.Fatalf("auth status error = %v", err)
	}
	if result.Profile != "work" || result.Endpoint != "https://work.example" {
		t.Fatalf("result = %#v, want SAS_CLI_PROFILE=work", result)
	}
}

func TestLoadCAConfigRejectsInvalidPEMAndKeepsVerification(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.pem")
	if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write bad CA: %v", err)
	}
	if _, err := loadCAConfig(path); err == nil {
		t.Fatal("loadCAConfig() error = nil, want invalid PEM failure")
	}
	cfg, err := loadCAConfig("")
	if err != nil || cfg != nil {
		t.Fatalf("loadCAConfig(empty) = %#v, %v; want nil, nil", cfg, err)
	}
}

func TestWriteOfficialProfileCache(t *testing.T) {
	// Guard the helper itself: auth tests depend on a file that stays read-only.
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{"Default":{"sas-endpoint":"https://x.example"}}`)
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatalf("config.json missing: %v", err)
	}
}

func TestAuthStatusRejectsExpiredCachedToken(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{"Default":{"sas-endpoint":"https://viya.example","access-token":"expired-secret","expiry":"2000-01-01T00:00:00Z"}}`)
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	_, stdout, err := authStatusJSON(t, "--sas-config-dir", dir)
	if err == nil {
		t.Fatalf("auth status error = nil, want expiry failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "expired at") || strings.Contains(stdout, "expired-secret") {
		t.Fatalf("stdout = %s, want actionable redacted expiry error", stdout)
	}
}

func TestAuthStatusRejectsCrossEnvironmentProfileMix(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{"Default":{"sas-endpoint":"https://profile.example","access-token":"profile-secret"}}`)
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	_, stdout, err := authStatusJSON(t, "--sas-config-dir", dir, "--profile", "Default", "--base-url", "https://other.example")
	if err == nil {
		t.Fatalf("auth status error = nil, want cross-environment failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "bound to a different SAS Viya endpoint") || strings.Contains(stdout, "profile-secret") {
		t.Fatalf("stdout = %s, want redacted cross-environment error", stdout)
	}
}

func TestAuthStatusRejectsCorruptCache(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{not-json`)
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	_, stdout, err := authStatusJSON(t, "--sas-config-dir", dir)
	if err == nil {
		t.Fatalf("auth status error = nil, want corrupt cache failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "not valid JSON") || !strings.Contains(stdout, "config.json") {
		t.Fatalf("stdout = %s, want actionable corrupt-cache error", stdout)
	}
}

func TestAuthStatusDoesNotWriteOfficialCache(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{"Default":{"sas-endpoint":"https://viya.example","access-token":"token-value","expiry":"2099-01-01T00:00:00Z"}}`)
	path := filepath.Join(dir, "config.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read before: %v", err)
	}
	beforeInfo, _ := os.Stat(path)

	if _, _, err := executeCLI("auth", "--sas-config-dir", dir, "status"); err != nil {
		t.Fatalf("auth status error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	afterInfo, _ := os.Stat(path)
	if string(before) != string(after) || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Fatal("auth status modified the official sas-viya cache")
	}
}

func TestResolveComputeContextPrefersExplicitNameOverLowerPriorityID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/compute/contexts" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":3,"items":[
			{"id":"id-lower","name":"lower context"},
			{"id":"id-target","name":"clinical stats"},
			{"id":"id-other","name":"other context"}
		]}`))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	client := viya.NewClient(t.Context(), viya.WithBaseURL(u))

	resolved, err := resolveComputeContext(t.Context(), client, contextSelection{
		ID:           "id-lower",
		IDSource:     "profile",
		Name:         "clinical stats",
		NameSource:   "cli",
		NameExplicit: true,
	})
	if err != nil {
		t.Fatalf("resolveComputeContext() error = %v", err)
	}
	if resolved.ID != "id-target" || resolved.Name != "clinical stats" {
		t.Fatalf("resolved = %#v, want explicit name to win", resolved)
	}
}

func TestResolveComputeContextRejectsAmbiguousName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":2,"items":[{"id":"a","name":"dup"},{"id":"b","name":"dup"}]}`))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	client := viya.NewClient(t.Context(), viya.WithBaseURL(u))

	_, err := resolveComputeContext(t.Context(), client, contextSelection{Name: "dup", NameSource: "cli", NameExplicit: true})
	if err == nil {
		t.Fatal("resolveComputeContext() error = nil, want ambiguity failure")
	}
	if !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "(a)") || !strings.Contains(err.Error(), "(b)") {
		t.Fatalf("error = %v, want both candidates listed", err)
	}
}

func TestResolveComputeContextVerifiesExplicitPair(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ctx-1","name":"actual name"}`))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	client := viya.NewClient(t.Context(), viya.WithBaseURL(u))

	_, err := resolveComputeContext(t.Context(), client, contextSelection{
		ID: "ctx-1", IDSource: "cli", IDExplicit: true,
		Name: "stale name", NameSource: "cli", NameExplicit: true,
	})
	if err == nil || !strings.Contains(err.Error(), "actual name") {
		t.Fatalf("error = %v, want ID/name pair mismatch", err)
	}
}

func TestRunUnknownSYSCCIsNotReportedAsZero(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"temporarily unavailable"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "test-token",
		"--session-id", "session-1", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want wait failure; stdout=%s", stdout)
	}
	var body runResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.JobConditionKnown || body.SYSCC != nil {
		t.Fatalf("result = %#v, want unknown SYSCC", body)
	}
	if body.Status != statusUnknown {
		t.Fatalf("status = %q, want unknown", body.Status)
	}
}

func TestRunCollectsWarningFromLastLogPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Query().Get("start") {
			case "", "0":
				items := make([]string, 100)
				for i := range items {
					items[i] = `{"type":"line","line":"NOTE: page one"}`
				}
				_, _ = w.Write([]byte(`{"count":101,"start":0,"limit":100,"items":[` + strings.Join(items, ",") + `]}`))
			case "100":
				_, _ = w.Write([]byte(`{"count":101,"start":100,"limit":100,"items":[{"type":"line","line":"WARNING: last page"}]}`))
			default:
				t.Fatalf("unexpected log start %q", r.URL.Query().Get("start"))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "test-token",
		"--session-id", "session-1", "--fail-on-warning", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want warning gate failure; stdout=%s", stdout)
	}
	var body runResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.Evidence.Log.Status != evidenceComplete || body.Evidence.Log.Lines != 101 {
		t.Fatalf("evidence = %#v, want complete 101-line log", body.Evidence.Log)
	}
	found := false
	for _, diagnostic := range body.Diagnostics {
		if strings.Contains(diagnostic.Message, "last page") {
			found = true
		}
	}
	if !found || body.Status != statusWarning {
		t.Fatalf("result = %#v, want last-page warning diagnostic", body)
	}
}

func TestArtifactPreflightRefusesNonEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stale.txt"), []byte("old"), 0o600); err != nil {
		t.Fatalf("write stale: %v", err)
	}
	stdout, _, err := executeCLI("run", "--base-url", "https://example.invalid", "--access-token", "t",
		"--artifact-dir", dir, "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want artifact preflight failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "not empty") || !strings.Contains(stdout, `"errorCode": "artifact.preflight_failed"`) {
		t.Fatalf("stdout = %s, want non-empty artifact failure", stdout)
	}
}

func TestArtifactPreflightRefusesConcurrentLock(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".viya-cli-run.lock"), []byte("held"), 0o600); err != nil {
		t.Fatalf("write lock: %v", err)
	}
	stdout, _, err := executeCLI("run", "--base-url", "https://example.invalid", "--access-token", "t",
		"--artifact-dir", dir, "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want lock failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "in use by another run") {
		t.Fatalf("stdout = %s, want concurrent-run error", stdout)
	}
}

func TestBatchNonZeroReturnCodeIsFailure(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","returnCode":3}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs/job-1/output":
			_, _ = w.Write([]byte(`{"output":["done"],"errors":[]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "--timeout", "2s", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms")
	if err == nil {
		t.Fatalf("batch run error = nil, want non-zero return code failure; stdout=%s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.Status != statusFailed || !strings.Contains(result.Error, "return code 3") {
		t.Fatalf("result = %#v, want failed return code", result)
	}
}

func TestBatchTimeoutKeepsFileSet(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running","returnCode":0}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "--timeout", "150ms", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "20ms")
	if err == nil {
		t.Fatalf("batch run error = nil, want timeout; stdout=%s", stdout)
	}
	if deleted {
		t.Fatal("timed-out batch run deleted a file set that may still be in use")
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.FileSetKept || result.FileSetID != "fs-1" || result.Status != statusTimedOut {
		t.Fatalf("result = %#v, want kept file set and timedOut status", result)
	}
}

func writeTempSAS(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "program.sas")
	if err := os.WriteFile(path, []byte("data _null_; run;"), 0o600); err != nil {
		t.Fatalf("write SAS: %v", err)
	}
	return path
}

func TestBatchRunAcceptedIsNotCompleted(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			time.Sleep(10 * time.Millisecond)
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending","returnCode":0}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--wait=false")
	if err != nil {
		t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.Accepted || result.Status != statusAccepted || result.State == "completed" {
		t.Fatalf("result = %#v, want accepted, not completed", result)
	}
}
