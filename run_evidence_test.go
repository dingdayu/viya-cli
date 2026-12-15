package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dingdayu/go-viya"
)

func newEvidenceClient(t *testing.T, server *httptest.Server) *viya.Client {
	t.Helper()
	baseURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	return viya.NewClient(t.Context(), viya.WithBaseURL(baseURL))
}

func TestRunStrictFailsWhenCompletedOmitsJobConditionCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"count":1,"start":0,"limit":1000,"items":[{"type":"error","line":"SAS stopped processing."}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "--session-id", "session-1", "--qc", "strict", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want QC failure; stdout=%s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.JobConditionKnown || result.SYSCC != nil {
		t.Fatalf("result = %#v, want unknown SYSCC", result)
	}
	if result.Status != statusFailed || result.QC.Status != qcFailed {
		t.Fatalf("result = %#v, want failed execution and QC", result)
	}
	if len(result.Diagnostics) == 0 || result.Diagnostics[0].Severity != "error" || !strings.Contains(result.Diagnostics[0].Message, "SAS stopped") {
		t.Fatalf("diagnostics = %#v, want typed error line without ERROR prefix", result.Diagnostics)
	}
}

func TestRunStrictFailsWithUnknownSYSCCEvenWhenLogIsClean(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			_, _ = w.Write([]byte(`{"count":1,"start":0,"limit":1000,"items":[{"type":"line","line":"NOTE: done"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "--session-id", "session-1", "--qc", "strict", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want strict QC failure; stdout=%s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.Status != statusSucceeded || result.QC.Status != qcFailed {
		t.Fatalf("result = %#v, want execution succeeded but strict QC failed on unknown SYSCC", result)
	}
	if !strings.Contains(strings.Join(result.QC.Messages, " "), "SYSCC is unknown") {
		t.Fatalf("qc messages = %#v", result.QC.Messages)
	}
}

func TestRunTypedWarningWithoutPrefixIsCollected(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"count":1,"start":0,"limit":1000,"items":[{"type":"warning","line":"A value was converted."}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "--session-id", "session-1", "--qc", "warnings", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run() error = nil, want warning QC failure; stdout=%s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	if result.Status != statusWarning || result.QC.Status != qcFailed {
		t.Fatalf("result = %#v, want typed warning diagnostic", result)
	}
}

func TestCollectComputeOutputRejectsChangingPageCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if got := r.URL.Query().Get("start"); got == "" || got == "0" {
			_, _ = w.Write([]byte(`{"count":3,"start":0,"limit":2,"items":[{"type":"line","line":"one"},{"type":"line","line":"two"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"count":2,"start":2,"limit":2,"items":[{"type":"line","line":"three"}]}`))
	}))
	defer server.Close()

	_, part, _, _ := collectComputeOutput(t.Context(), newEvidenceClient(t, server), "s", "j", "log")
	if part.Status != evidencePartial || !strings.Contains(part.Error, "count changed from 3 to 2") {
		t.Fatalf("part = %#v, want changing-count partial", part)
	}
}

func TestEvaluateComputeGateRemoteWarningPolicy(t *testing.T) {
	log := evidencePart{Status: evidenceComplete}
	diagnostics := []sasDiagnostic{}
	errorsGate := evaluateComputeGate("completed", diagnostics, log, true, 1, qcPolicyErrors)
	if errorsGate.Status != statusWarning || errorsGate.QC.Status != qcPassed || errorsGate.QC.Warnings != 1 {
		t.Fatalf("errors gate = %#v, want warning status and passing QC under errors", errorsGate)
	}
	warningsGate := evaluateComputeGate("completed", diagnostics, log, true, 1, qcPolicyWarnings)
	if warningsGate.QC.Status != qcFailed {
		t.Fatalf("warnings gate = %#v, want SYSCC warning to fail warnings policy", warningsGate)
	}
	strictUnknown := evaluateComputeGate("completed", diagnostics, log, false, 0, qcPolicyStrict)
	if strictUnknown.QC.Status != qcFailed {
		t.Fatalf("strict unknown gate = %#v, want failure", strictUnknown)
	}
}

func TestCollectComputeOutputMarksDuplicatePagePartial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if got := r.URL.Query().Get("start"); got == "" || got == "0" {
			_, _ = w.Write([]byte(`{"count":4,"start":0,"limit":2,"items":[{"type":"line","line":"one"},{"type":"line","line":"two"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"count":4,"start":2,"limit":2,"items":[{"type":"line","line":"one"},{"type":"line","line":"two"}]}`))
	}))
	defer server.Close()

	_, part, _, _ := collectComputeOutput(t.Context(), newEvidenceClient(t, server), "s", "j", "log")
	if part.Status != evidencePartial || !strings.Contains(part.Error, "repeats") {
		t.Fatalf("part = %#v, want duplicate-page partial", part)
	}
}

func TestCollectComputeOutputMarksMisalignedPagePartial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if got := r.URL.Query().Get("start"); got == "" || got == "0" {
			_, _ = w.Write([]byte(`{"count":4,"start":0,"limit":2,"items":[{"type":"line","line":"one"},{"type":"line","line":"two"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"count":4,"start":1,"limit":2,"items":[{"type":"line","line":"three"},{"type":"line","line":"four"}]}`))
	}))
	defer server.Close()

	text, part, _, _ := collectComputeOutput(t.Context(), newEvidenceClient(t, server), "s", "j", "log")
	if part.Status != evidencePartial || !strings.Contains(part.Error, "expected 2") || !strings.Contains(text, "one") {
		t.Fatalf("text=%q part=%#v, want misaligned partial with preserved lines", text, part)
	}
}

func TestCollectComputeOutputMarksShortPagePartialWhenCountDisagrees(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":5,"start":0,"limit":3,"items":[{"type":"line","line":"one"},{"type":"line","line":"two"}]}`))
	}))
	defer server.Close()

	_, part, _, _ := collectComputeOutput(t.Context(), newEvidenceClient(t, server), "s", "j", "log")
	if part.Status != evidencePartial {
		t.Fatalf("part = %#v, want partial for short page and count 5", part)
	}
}

func TestCollectComputeOutputEmptyResponseIsEmptyNotComplete(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/log") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	_, part, _, err := collectComputeOutput(t.Context(), newEvidenceClient(t, server), "s", "j", "log")
	if err != nil {
		t.Fatalf("collectComputeOutput() error = %v", err)
	}
	if part.Status != evidenceEmpty {
		t.Fatalf("part = %#v, want empty not complete", part)
	}
}

func TestCollectComputeOutputRejectsHTMLFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><body>login</body></html>`))
	}))
	defer server.Close()

	_, part, _, err := collectComputeOutput(t.Context(), newEvidenceClient(t, server), "s", "j", "log")
	if err == nil {
		t.Fatal("collectComputeOutput() error = nil, want unsupported media type")
	}
	if part.Status != evidenceMissing || !strings.Contains(part.Error, "unexpected media type") {
		t.Fatalf("part = %#v, want missing unsupported media", part)
	}
}

func TestCollectComputeOutputInterruptedAfterFirstPageIsPartial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if got := r.URL.Query().Get("start"); got == "" || got == "0" {
			_, _ = w.Write([]byte(`{"count":4,"start":0,"limit":2,"items":[{"type":"line","line":"one"},{"type":"line","line":"two"}]}`))
			return
		}
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"count":4,"start":2,"limit":2,"items":[{"type":"line","line":"three"}]}`))
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	text, part, _, _ := collectComputeOutput(ctx, newEvidenceClient(t, server), "s", "j", "log")
	if part.Status != evidencePartial || !strings.Contains(text, "one") {
		t.Fatalf("text=%q part=%#v, want partial evidence with first page preserved", text, part)
	}
}
