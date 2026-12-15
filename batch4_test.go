package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func writeReportSpec(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "dashboard.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write report spec: %v", err)
	}
	return path
}

func TestRepositoryWorkflowExampleCheckPasses(t *testing.T) {
	stdout, _, err := executeCLI("workflow", "check", "--file", "examples/workflow.yaml")
	if err != nil {
		t.Fatalf("workflow check error = %v; stdout=%s", err, stdout)
	}
	if !strings.Contains(stdout, "workflow check passed") {
		t.Fatalf("stdout = %s, want passing check", stdout)
	}
}

func TestReportsPlanCheckPerformsReadOnlyPreflight(t *testing.T) {
	var writes int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1":
			_, _ = w.Write([]byte(`{"id":"template-1","name":"Template","parentFolderUri":"/folders/folders/x"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1/content":
			_, _ = w.Write([]byte(`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"ADAE_TEMPLATE"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/folders/folders/x":
			_, _ = w.Write([]byte(`{"id":"x","name":"Target"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/casManagement/servers/cas/caslibs/Public/tables/ADAE_SUMMARY":
			_, _ = w.Write([]byte(`{"name":"ADAE_SUMMARY","caslibName":"Public"}`))
		case r.Method == http.MethodPost, r.Method == http.MethodPut, r.Method == http.MethodDelete:
			writes++
			t.Fatalf("plan --check wrote to Viya: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	spec := writeReportSpec(t, `version: 1
templateReportId: template-1
name: AE Dashboard
targetFolder: /folders/folders/x
originalDataSource:
  server: cas
  library: Public
  table: ADAE_TEMPLATE
dataSource:
  server: cas
  library: Public
  table: ADAE_SUMMARY
`)
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"plan", "--file", spec, "--check")
	if err != nil {
		t.Fatalf("reports plan --check error = %v; stdout=%s", err, stdout)
	}
	if writes != 0 {
		t.Fatalf("plan --check performed %d writes", writes)
	}
	var plan reportPlanResult
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !plan.Checked || plan.CheckStatus != "verified_read_only" || len(plan.Observed) != 1 {
		t.Fatalf("plan = %#v, want verified read-only preflight", plan)
	}
}

func TestReportsPlanDoesNotWrite(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		t.Fatalf("plan made a request: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	spec := writeReportSpec(t, `version: 1
templateReportId: template-1
name: ADAE Dashboard
targetFolder: /folders/folders/x
originalDataSource:
  server: cas-shared-default
  library: Public
  table: ADAE_TEMPLATE
dataSource:
  server: cas-shared-default
  library: Public
  table: ADAE_SUMMARY
parameters:
  P_VALUE: "0.05"
`)
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"plan", "--file", spec)
	if err != nil {
		t.Fatalf("reports plan error = %v; stdout=%s", err, stdout)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatalf("plan made %d requests, want zero", calls)
	}
	if !strings.Contains(stdout, `"mode": "template-copy"`) || !strings.Contains(stdout, "ADAE_SUMMARY") || !strings.Contains(stdout, "changeData") {
		t.Fatalf("stdout = %s, want resolved template plan", stdout)
	}
}

func TestReportsPlanRejectsIgnoredTemplatePagesAndObjects(t *testing.T) {
	spec := writeReportSpec(t, `version: 1
templateReportId: template-1
name: ADAE Dashboard
originalDataSource:
  server: cas
  library: Public
  table: OLD
dataSource:
  server: cas
  library: Public
  table: NEW
pages:
  - name: Page 1
objects:
  - type: barChart
`)
	stdout, _, err := executeCLI("reports", "plan", "--file", spec, "-o", "json")
	if err == nil {
		t.Fatalf("reports plan error = nil, want unsupported template fields; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "template mode ignores pages/objects") {
		t.Fatalf("stdout = %s, want explicit unsupported fields", stdout)
	}
}

func TestReportsCreateFromTemplateDerivesAndVerifiesInOneRequest(t *testing.T) {
	var derived, copyCalled, updateCalled bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1":
			w.Header().Set("ETag", `"template-etag"`)
			_, _ = w.Write([]byte(`{"id":"template-1","name":"Template"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/visualAnalytics/reports/template-1":
			derived = true
			if got, want := r.Header.Get("If-Match"), `"template-etag"`; got != want {
				t.Fatalf("If-Match = %q, want %q", got, want)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode derive: %v", err)
			}
			if body["resultNameConflict"] != "abort" || body["resultReportName"] != "AE Dashboard" {
				t.Fatalf("body = %#v, want abort and target name", body)
			}
			operations, ok := body["operations"].([]any)
			if !ok || len(operations) != 2 {
				t.Fatalf("operations = %#v, want changeData and setParameterValue", body["operations"])
			}
			changeData, ok := operations[0].(map[string]any)["changeData"].(map[string]any)
			if !ok {
				t.Fatalf("first operation = %#v, want changeData", operations[0])
			}
			original := changeData["originalData"].(map[string]any)["cas"].(map[string]any)
			replacement := changeData["replacementData"].(map[string]any)["cas"].(map[string]any)
			if original["table"] != "ADAE_TEMPLATE" || replacement["table"] != "ADAE_SUMMARY" {
				t.Fatalf("changeData = %#v", changeData)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"resultReportId":"new-1","resultReportName":"AE Dashboard","resultFolderUri":"/folders/folders/x"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/visualAnalytics/reports/template-1/copy":
			copyCalled = true
			t.Fatalf("copy endpoint was used instead of atomic derivation")
		case r.Method == http.MethodPut && r.URL.Path == "/visualAnalytics/reports/new-1":
			updateCalled = true
			t.Fatalf("new report was updated after creation")
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1":
			w.Header().Set("ETag", `"e1"`)
			_, _ = w.Write([]byte(`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1/content":
			_, _ = w.Write([]byte(`{"id":"new-1","dataSources":[{"casResource":{"server":"cas-shared-default","library":"Public","table":"ADAE_SUMMARY"}}],"parameters":[{"name":"P_VALUE","value":"0.05"}]}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	spec := writeReportSpec(t, `version: 1
templateReportId: template-1
name: AE Dashboard
targetFolder: /folders/folders/x
originalDataSource:
  server: cas-shared-default
  library: Public
  table: ADAE_TEMPLATE
dataSource:
  server: cas-shared-default
  library: Public
  table: ADAE_SUMMARY
parameters:
  P_VALUE: "0.05"
`)
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"create", "--file", spec)
	if err != nil {
		t.Fatalf("reports create error = %v; stdout=%s", err, stdout)
	}
	if !derived || copyCalled || updateCalled {
		t.Fatalf("derived=%t copyCalled=%t updateCalled=%t, want one atomic derive", derived, copyCalled, updateCalled)
	}
	var result reportCreateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.OK || !result.Verified || result.ReportID != "new-1" || result.BindingStatus != "verified" {
		t.Fatalf("result = %#v, want verified new report", result)
	}
	if len(result.ObservedDataSources) != 1 || result.ObservedDataSources[0].Table != "ADAE_SUMMARY" {
		t.Fatalf("observed = %#v", result.ObservedDataSources)
	}
}

func TestReportsCreateNameConflictFailsWithoutOverwrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1" {
			w.Header().Set("ETag", `"template-etag"`)
			_, _ = w.Write([]byte(`{"id":"template-1","name":"Template"}`))
			return
		}
		if r.URL.Path == "/visualAnalytics/reports/template-1" {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":"exists"}`))
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	spec := writeReportSpec(t, `version: 1
templateReportId: template-1
name: Existing Dashboard
originalDataSource:
  server: cas
  library: Public
  table: OLD
dataSource:
  server: cas
  library: Public
  table: NEW
`)
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"create", "--file", spec)
	if err == nil {
		t.Fatalf("reports create error = nil, want conflict; stdout=%s", stdout)
	}
	var result reportCreateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || !strings.Contains(result.Error, "already exists") {
		t.Fatalf("result = %#v, want name conflict", result)
	}
}

func TestReportsCreateFailsWhenBindingIsNotVerified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1":
			w.Header().Set("ETag", `"template-etag"`)
			_, _ = w.Write([]byte(`{"id":"template-1","name":"Template"}`))
		case r.URL.Path == "/visualAnalytics/reports/template-1":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"resultReportId":"new-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1":
			_, _ = w.Write([]byte(`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/@myFolder"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1/content":
			_, _ = w.Write([]byte(`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"TEMPLATE_TABLE"}}]}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	spec := writeReportSpec(t, `version: 1
templateReportId: template-1
name: AE Dashboard
originalDataSource:
  server: cas
  library: Public
  table: TEMPLATE_TABLE
dataSource:
  server: cas
  library: Public
  table: ADAE_SUMMARY
`)
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"create", "--file", spec)
	if err == nil {
		t.Fatalf("reports create error = nil, want unverified binding failure; stdout=%s", stdout)
	}
	var result reportCreateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.Verified || !strings.Contains(result.Error, "does not bind the requested data source") || !result.Partial {
		t.Fatalf("result = %#v, want binding verification failure and recovery", result)
	}
}

func TestReportsCreateFromScratchUsesLimitedObjects(t *testing.T) {
	var operations []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/visualAnalytics/reports":
			var body struct {
				Operations []map[string]any `json:"operations"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode create: %v", err)
			}
			operations = body.Operations
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"resultReportId":"new-scratch","status":"success"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-scratch":
			_, _ = w.Write([]byte(`{"id":"new-scratch","name":"Scratch Dashboard","parentFolderUri":"/folders/folders/@myFolder"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-scratch/content":
			_, _ = w.Write([]byte(`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"SUMMARY"}}],"objects":[{"type":"barChart"}]}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	spec := writeReportSpec(t, `version: 1
name: Scratch Dashboard
dataSource:
  server: cas
  library: Public
  table: SUMMARY
pages:
  - name: Page 1
objects:
  - type: barChart
    page: Page 1
`)
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"create", "--file", spec)
	if err != nil {
		t.Fatalf("reports create error = %v; stdout=%s", err, stdout)
	}
	var result reportCreateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if !result.Verified || len(operations) < 3 {
		t.Fatalf("result=%#v operations=%#v, want verified from-scratch report", result, operations)
	}
}

func TestReportsPlanRejectsUnsupportedObjectType(t *testing.T) {
	spec := writeReportSpec(t, `version: 1
name: From Scratch
dataSource:
  server: cas
  library: Public
  table: SUMMARY
objects:
  - type: neuralNetwork
`)
	stdout, _, err := executeCLI("reports", "plan", "--file", spec, "-o", "json")
	if err == nil {
		t.Fatalf("reports plan error = nil, want capability boundary; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "outside the verified capability boundary") {
		t.Fatalf("stdout = %s, want explicit capability boundary", stdout)
	}
}

func TestReportsPreviewRejectsFilterWithoutRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("preview made a request despite unsupported filter: %s", r.URL.Path)
	}))
	defer server.Close()

	out := filepath.Join(t.TempDir(), "out.png")
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"preview", "--id", "r-1", "--format", "png", "--filter", "AGE>50", "--out", out)
	if err == nil {
		t.Fatalf("preview error = nil, want unsupported filter; stdout=%s", stdout)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatal("preview wrote a file for an unsupported filter")
	}
}

func TestReportsPreviewFailureDoesNotFallBackToWholeReport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"render failed"}`))
	}))
	defer server.Close()

	out := filepath.Join(t.TempDir(), "out.png")
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"preview", "--id", "r-1", "--format", "png", "--object", "AE Table", "--out", out)
	if err == nil {
		t.Fatalf("preview error = nil, want render failure; stdout=%s", stdout)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatal("preview wrote a file after render failure")
	}
}

func TestReportsPreviewAsyncReturnsPendingJobWithoutFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/visualAnalytics/jobs/job-1")
		w.WriteHeader(http.StatusSeeOther)
	}))
	defer server.Close()

	out := filepath.Join(t.TempDir(), "out.png")
	stdout, _, err := executeCLI("reports", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"preview", "--id", "r-1", "--format", "png", "--out", out)
	if err == nil {
		t.Fatalf("preview error = nil, want pending failure; stdout=%s", stdout)
	}
	var result reportPreviewResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.OK || result.Status != "pending" || result.JobID != "job-1" || result.JobLocation == "" {
		t.Fatalf("result = %#v, want recoverable pending job", result)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatal("pending preview wrote a file and implied completion")
	}
}
