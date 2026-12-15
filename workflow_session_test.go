package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type workflowSessionMock struct {
	mu              sync.Mutex
	createdSessions int
	deletedSessions int
	createdJobs     int
	deletedIDs      map[string]struct{}
}

func newWorkflowSessionServer(t *testing.T, mock *workflowSessionMock) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts/ctx-1":
			_, _ = w.Write([]byte(`{"id":"ctx-1","name":"ctx one"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/external-session":
			_, _ = w.Write([]byte(`{"id":"external-session","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/contexts/ctx-1/sessions":
			mock.createdSessions++
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sessionID := fmt.Sprintf("session-%d", mock.createdSessions)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + sessionID + `","name":"` + body.Name + `"}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/compute/sessions/") && strings.HasSuffix(r.URL.Path, "/jobs"):
			mock.createdJobs++
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			sessionID := parts[2]
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"job-` + body.Name + `","sessionId":"` + sessionID + `"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/") && strings.HasSuffix(r.URL.Path, "/state"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("completed"))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/") && !strings.HasSuffix(r.URL.Path, "/log") && !strings.HasSuffix(r.URL.Path, "/listing"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			_, _ = w.Write([]byte(`{"id":"` + parts[4] + `","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: step log\n"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("step listing\n"))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			mock.deletedSessions++
			if mock.deletedIDs == nil {
				mock.deletedIDs = map[string]struct{}{}
			}
			mock.deletedIDs[strings.TrimPrefix(r.URL.Path, "/compute/sessions/")] = struct{}{}
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.RequestURI)
		}
	}))
}

func writeWorkflowFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "workflow.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write workflow: %v", err)
	}
	return path
}

func TestWorkflowSharedSessionSerializesParallelGroup(t *testing.T) {
	mock := &workflowSessionMock{}
	server := newWorkflowSessionServer(t, mock)
	defer server.Close()

	workflowPath := writeWorkflowFile(t, `version: 1
name: shared-demo
contextId: ctx-1
sessionMode: shared
maxParallel: 4
steps:
  - name: prepare
    code: "data _null_; run;"
  - parallel:
      maxParallel: 4
      steps:
        - name: branch-a
          code: "data _null_; run;"
        - name: branch-b
          code: "data _null_; run;"
`)
	stdout, _, err := executeCLI("workflow", "--base-url", server.URL, "--access-token", "test-token", "-o", "json", "run", "--file", workflowPath)
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	if mock.createdSessions != 1 {
		t.Fatalf("createdSessions = %d, want 1", mock.createdSessions)
	}
	if mock.createdJobs != 3 {
		t.Fatalf("createdJobs = %d, want 3", mock.createdJobs)
	}
	if mock.deletedSessions != 1 {
		t.Fatalf("deletedSessions = %d, want 1", mock.deletedSessions)
	}
	for _, want := range []string{`"kind": "parallel"`, `sessionId`, `maxParallel is ignored`} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %s, want %q", stdout, want)
		}
	}
	var body workflowRunResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if len(body.Sessions) != 1 || body.Sessions[0].Deleted != true {
		t.Fatalf("sessions = %#v, want one deleted session", body.Sessions)
	}
	for _, step := range body.Steps[1].Children {
		if step.SessionID != body.SessionID {
			t.Fatalf("step session = %q, want shared %q", step.SessionID, body.SessionID)
		}
	}
}

func TestWorkflowIsolatedSessionModeUsesFreshSessionPerSerialStep(t *testing.T) {
	mock := &workflowSessionMock{}
	server := newWorkflowSessionServer(t, mock)
	defer server.Close()

	workflowPath := writeWorkflowFile(t, `version: 1
name: isolated-demo
contextId: ctx-1
sessionMode: isolated
steps:
  - name: first
    code: "data _null_; run;"
  - name: second
    code: "data _null_; run;"
`)
	stdout, _, err := executeCLI("workflow", "--base-url", server.URL, "--access-token", "test-token", "-o", "json", "run", "--file", workflowPath)
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	// isolated mode creates one session per step and no unused anchor session.
	if mock.createdSessions != 2 {
		t.Fatalf("createdSessions = %d, want 2", mock.createdSessions)
	}
	if mock.deletedSessions != 2 {
		t.Fatalf("deletedSessions = %d, want 2", mock.deletedSessions)
	}
	var body workflowRunResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.Steps[0].SessionID == body.Steps[1].SessionID {
		t.Fatalf("serial steps shared session %q in isolated mode", body.Steps[0].SessionID)
	}
}

func TestWorkflowAdoptedSessionIsNeverDeleted(t *testing.T) {
	mock := &workflowSessionMock{}
	server := newWorkflowSessionServer(t, mock)
	defer server.Close()

	workflowPath := writeWorkflowFile(t, `version: 1
contextId: ctx-1
steps:
  - name: serial
    code: "data _null_; run;"
  - - name: branch-a
      code: "data _null_; run;"
    - name: branch-b
      code: "data _null_; run;"
`)
	stdout, _, err := executeCLI("workflow", "--base-url", server.URL, "--access-token", "test-token", "--session-id", "external-session", "-o", "json", "run", "--file", workflowPath)
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	// Only the two parallel branches create new sessions.
	if mock.createdSessions != 2 {
		t.Fatalf("createdSessions = %d, want 2", mock.createdSessions)
	}
	if _, deleted := mock.deletedIDs["external-session"]; deleted {
		t.Fatal("caller-provided session was deleted")
	}
	if mock.deletedSessions != 2 {
		t.Fatalf("deletedSessions = %d, want 2", mock.deletedSessions)
	}
	if !strings.Contains(stdout, `"external": true`) {
		t.Fatalf("stdout = %s, want external session marker", stdout)
	}
}

func TestWorkflowArtifactDirWritesPlanResultAndSteps(t *testing.T) {
	mock := &workflowSessionMock{}
	server := newWorkflowSessionServer(t, mock)
	defer server.Close()

	workflowPath := writeWorkflowFile(t, `version: 1
name: artifact-demo
contextId: ctx-1
steps:
  - name: first step
    code: "data _null_; run;"
`)
	artifactDir := t.TempDir()
	stdout, _, err := executeCLI("workflow", "--base-url", server.URL, "--access-token", "test-token", "-o", "json", "run", "--file", workflowPath, "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("executeCLI() error = %v, stdout = %s", err, stdout)
	}
	for _, name := range []string{"manifest.json", "result.json", "plan.yaml", filepath.Join("steps", "01-first-step", "program.sas"), filepath.Join("steps", "01-first-step", "log.txt"), filepath.Join("steps", "01-first-step", "result.json")} {
		if _, err := os.Stat(filepath.Join(artifactDir, name)); err != nil {
			t.Fatalf("missing artifact %s: %v", name, err)
		}
	}
	manifestBytes, err := os.ReadFile(filepath.Join(artifactDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest workflowArtifactManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Kind != "workflow" || manifest.PlanSHA256 == "" || len(manifest.Steps) != 1 {
		t.Fatalf("manifest = %#v, want workflow kind, plan hash, and one step", manifest)
	}
	if manifest.Steps[0].ProgramSHA256 == "" || manifest.Steps[0].LogSHA256 == "" {
		t.Fatalf("step = %#v, want hashes", manifest.Steps[0])
	}
	var body workflowRunResult
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if body.ArtifactDir != filepath.Clean(artifactDir) {
		t.Fatalf("artifactDir = %q, want %q", body.ArtifactDir, artifactDir)
	}
}

func TestWorkflowAggregatesQCOffAsNotRun(t *testing.T) {
	summary := aggregateWorkflowQC([]workflowNodeResult{{
		Kind:   "step",
		Status: statusSucceeded,
		QC:     qcSummary{Policy: qcPolicyOff, Status: qcNotRun},
	}})
	if summary.Status != qcNotRun {
		t.Fatalf("status = %q, want not_run for qc off", summary.Status)
	}
}

func TestWorkflowAggregatesSkippedBranchAsIncomplete(t *testing.T) {
	summary := aggregateWorkflowQC([]workflowNodeResult{{
		Kind: "parallel",
		Children: []workflowNodeResult{
			{Kind: "step", Name: "ran", Status: statusSucceeded, QC: qcSummary{Policy: qcPolicyErrors, Status: qcPassed}},
			{Kind: "step", Name: "skipped"},
		},
	}})
	if summary.Status != qcIncomplete {
		t.Fatalf("status = %q, want incomplete when a branch did not run", summary.Status)
	}
	status := aggregateWorkflowStatus([]workflowNodeResult{{
		Kind: "parallel",
		Children: []workflowNodeResult{
			{Kind: "step", Name: "ran", Status: statusSucceeded},
			{Kind: "step", Name: "skipped"},
		},
	}})
	if status != statusUnknown {
		t.Fatalf("status = %q, want unknown when a branch did not run", status)
	}
}

func TestWorkflowValidateRejectsUnknownSessionMode(t *testing.T) {
	workflowPath := writeWorkflowFile(t, `version: 1
sessionMode: sometimes
steps:
  - name: one
    code: "data _null_; run;"
`)
	stdout, _, err := executeCLI("workflow", "validate", "--file", workflowPath, "-o", "json")
	if err == nil {
		t.Fatalf("validate() error = nil, stdout = %s", stdout)
	}
	if !strings.Contains(stdout, "session mode") {
		t.Fatalf("stdout = %s, want session mode error", stdout)
	}
}

func TestWorkflowValidateRejectsSharedParallelConcurrency(t *testing.T) {
	workflowPath := writeWorkflowFile(t, `version: 1
steps:
  - parallel:
      maxParallel: 2
      sessionMode: shared
      steps:
        - name: a
          code: "data _null_; run;"
        - name: b
          code: "data _null_; run;"
`)
	stdout, _, err := executeCLI("workflow", "validate", "--file", workflowPath, "-o", "json")
	if err == nil {
		t.Fatalf("validate() error = nil, stdout = %s", stdout)
	}
	if !strings.Contains(stdout, "maxParallel 1") {
		t.Fatalf("stdout = %s, want shared/maxParallel error", stdout)
	}
}
