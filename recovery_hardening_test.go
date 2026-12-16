package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func readRunRecordFile(t *testing.T, path string) runRecord {
	t.Helper()
	record, _, err := loadRunRecord(path)
	if err != nil {
		t.Fatalf("load run record %s: %v", path, err)
	}
	return record
}

func writeRunRecordFile(t *testing.T, path string, record runRecord) {
	t.Helper()
	content, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFileForTest(t, path, string(content))
}

func TestRecoverPlanRunningDoesNotClaimSuccessOrLog(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: running-recover
tasks:
  - id: a
    program: {file: a.sas}
`)
	server, state := newPlanMock(t, planMockOptions{RunningTask: func(string) bool { return true }})
	artifactDir := filepath.Join(t.TempDir(), "run")
	_, _, runErr := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--timeout", "200ms", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir)
	if runErr == nil {
		t.Fatal("running plan run unexpectedly succeeded")
	}
	_, submissionsBefore, deletedBefore := state.count()
	recoveryDir := filepath.Join(t.TempDir(), "recover")
	stdout, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("recovery of running job reported success: %s", stdout)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode: %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "recover", stdout)
	if result.OK || result.Recovered || result.RecoveryStatus != recoverOutcomeStillRunning ||
		result.Status != statusAccepted || result.State != "running" || result.ErrorCode != "recover.still_running" {
		t.Fatalf("running recovery result = %#v", result)
	}
	if len(result.Tasks) != 1 || result.Tasks[0].RecoveryStatus != recoverOutcomeStillRunning ||
		result.Tasks[0].Evidence.Log.Status == evidenceComplete {
		t.Fatalf("running task = %#v", result.Tasks)
	}
	if _, statErr := os.Stat(filepath.Join(recoveryDir, "tasks", "01-a", "log.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("in-progress log was persisted as complete evidence: %v", statErr)
	}
	// The persisted result.json must match the final output contract.
	content, err := os.ReadFile(filepath.Join(recoveryDir, "result.json"))
	if err != nil {
		t.Fatalf("result.json missing: %v", err)
	}
	var persisted recoverResult
	if err := json.Unmarshal(content, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.OK || persisted.Status != statusAccepted || persisted.RecoveryStatus != recoverOutcomeStillRunning {
		t.Fatalf("persisted result.json = %#v", persisted)
	}
	requests, submissionsAfter, deletedAfter := state.count()
	if requests == 0 || len(submissionsAfter) != len(submissionsBefore) || deletedAfter != deletedBefore {
		t.Fatalf("recovery wrote remotely: requests=%d submissions=%v deleted=%d", requests, submissionsAfter, deletedAfter)
	}
}

func TestRecoverPlanPersistsLogsAndHonorsIncludeOutput(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: logs-recover
tasks:
  - id: a
    program: {file: a.sas}
`)
	server, _ := newPlanMock(t, planMockOptions{})
	artifactDir := filepath.Join(t.TempDir(), "run")
	if stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir); err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, stdout)
	}
	defaultDir := filepath.Join(t.TempDir(), "recover-default")
	stdout, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", defaultDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("default recovery error = %v; stdout=%s", err, stdout)
	}
	if strings.Contains(stdout, "NOTE: synthetic task completed") {
		t.Fatalf("default recovery JSON included raw log: %s", stdout)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.RecoveryStatus != recoverOutcomeQuerySucceeded || len(result.Tasks) != 1 {
		t.Fatalf("recovery result = %#v", result)
	}
	task := result.Tasks[0]
	if task.LogPath == "" || task.LogSHA256 == "" || task.Evidence.Log.Status != evidenceComplete || task.Log != "" {
		t.Fatalf("default task recovery = %#v", task)
	}
	logContent, err := os.ReadFile(filepath.Join(defaultDir, filepath.FromSlash(task.LogPath)))
	if err != nil || !strings.Contains(string(logContent), "NOTE: synthetic task completed") {
		t.Fatalf("persisted task log = %q err=%v", logContent, err)
	}
	if task.LogSHA256 != sha256Hex(string(logContent)) {
		t.Fatalf("task log hash %q != content hash %q", task.LogSHA256, sha256Hex(string(logContent)))
	}
	var persisted recoverResult
	content, err := os.ReadFile(filepath.Join(defaultDir, "result.json"))
	if err != nil {
		t.Fatalf("result.json missing: %v", err)
	}
	if err := json.Unmarshal(content, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.OK != result.OK || persisted.Status != result.Status || persisted.RecoveryStatus != result.RecoveryStatus {
		t.Fatalf("persisted result differs from CLI output: %#v vs %#v", persisted, result)
	}
	if strings.Contains(string(content), "NOTE: synthetic task completed") {
		t.Fatalf("default result.json contains raw log: %s", content)
	}

	includeDir := filepath.Join(t.TempDir(), "recover-include")
	included, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", includeDir,
		"--include-output", "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("include-output recovery error = %v; stdout=%s", err, included)
	}
	var withOutput recoverResult
	if err := json.Unmarshal([]byte(included), &withOutput); err != nil {
		t.Fatal(err)
	}
	if len(withOutput.Tasks) != 1 || !strings.Contains(withOutput.Tasks[0].Log, "NOTE: synthetic task completed") {
		t.Fatalf("--include-output task log = %#v", withOutput.Tasks)
	}
	if _, err := os.Stat(filepath.Join(includeDir, filepath.FromSlash(withOutput.Tasks[0].LogPath))); err != nil {
		t.Fatalf("include-output log file missing: %v", err)
	}
}

func TestRecoverComputeSYSCC8AndLegacyPolicy(t *testing.T) {
	server, _ := newPlanMock(t, planMockOptions{
		ConditionCode: func(string) int { return 8 },
	})
	artifactDir := filepath.Join(t.TempDir(), "run")
	_, _, runErr := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", artifactDir, "--code", "data _null_; put 'NOTE: plain note'; run;")
	if runErr == nil {
		t.Fatal("SYSCC=8 run unexpectedly succeeded")
	}
	record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
	if record.QCPolicy != qcPolicyErrors || !record.JobConditionKnown || record.JobConditionCode != 8 {
		t.Fatalf("run record policy/syscc = %#v", record)
	}
	recoveryDir := filepath.Join(t.TempDir(), "recover")
	stdout, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		// Execution failed but evidence is complete: recovery result is delivered with Exit code 1.
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode: %v; stdout=%s", err, stdout)
	}
	if result.Status != statusFailed || result.Recovered != true || result.OK ||
		result.RecoveryStatus != recoverOutcomeExecutionFailedEvidenceComplete {
		t.Fatalf("SYSCC=8 recovery = %#v", result)
	}
	if result.QC.Policy != qcPolicyErrors || result.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("SYSCC=8 QC/evidence = %#v", result)
	}

	// Legacy record without QC policy must not fabricate QC, but SYSCC=8 still
	// prevents a false succeeded status.
	legacy := record
	legacy.QCPolicy = ""
	legacyPath := filepath.Join(t.TempDir(), "legacy-run-record.json")
	writeRunRecordFile(t, legacyPath, legacy)
	legacyOut, _, legacyErr := executeCLI("recover", "--run-record", legacyPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t")
	if legacyErr == nil {
		t.Fatalf("legacy SYSCC=8 recovery reported success: %s", legacyOut)
	}
	var legacyResult recoverResult
	if err := json.Unmarshal([]byte(legacyOut), &legacyResult); err != nil {
		t.Fatal(err)
	}
	if legacyResult.Status != statusFailed || legacyResult.QC.Policy != "not_recorded" || legacyResult.QC.Status != qcNotRun {
		t.Fatalf("legacy recovery fabricated QC or success: %#v", legacyResult)
	}
	if !strings.Contains(strings.Join(legacyResult.Limitations, " "), "QC policy") {
		t.Fatalf("legacy limitations = %#v", legacyResult.Limitations)
	}
}

func TestRecoverPlanSYSCC8AndLegacyPolicy(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: syscc-plan
tasks:
  - id: a
    program: {file: a.sas}
`)
	server, _ := newPlanMock(t, planMockOptions{ConditionCode: func(string) int { return 8 }})
	artifactDir := filepath.Join(t.TempDir(), "run")
	_, _, _ = executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	recoveryDir := filepath.Join(t.TempDir(), "recover")
	stdout, _, _ := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	var result recoverResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode: %v; stdout=%s", err, stdout)
	}
	if result.Status != statusFailed || len(result.Tasks) != 1 || result.Tasks[0].Status != statusFailed ||
		result.RecoveryStatus != recoverOutcomeExecutionFailedEvidenceComplete || result.OK {
		t.Fatalf("plan SYSCC=8 recovery = %#v", result)
	}
	if result.Tasks[0].QC.Policy != qcPolicyErrors || result.Tasks[0].JobConditionCode != 8 {
		t.Fatalf("plan task QC/SYSCC = %#v", result.Tasks[0])
	}
	record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
	record.QCPolicy = ""
	for index := range record.Tasks {
		record.Tasks[index].QCPolicy = ""
	}
	legacyPath := filepath.Join(t.TempDir(), "legacy-plan-record.json")
	writeRunRecordFile(t, legacyPath, record)
	legacyOut, _, _ := executeCLI("recover", "--run-record", legacyPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t")
	var legacy recoverResult
	if err := json.Unmarshal([]byte(legacyOut), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Status != statusFailed || len(legacy.Tasks) != 1 || legacy.Tasks[0].Status != statusFailed {
		t.Fatalf("legacy plan recovery turned SYSCC=8 into %#v", legacy)
	}
	if legacy.Tasks[0].QC.Policy != "not_recorded" || legacy.Tasks[0].QC.Status != qcNotRun {
		t.Fatalf("legacy plan fabricated QC: %#v", legacy.Tasks[0])
	}
}

func TestRecoverPlanNASFileChangedPreservesOriginalAndFirstReadIsDistinct(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "project.yaml"), `kind: clinical-project
version: 1
name: nas-recover
storage:
  - name: shared
    serverRoot: /pubdata/project/nas
`)
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: nas-recover
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    outputs:
      - name: result
        storage: shared
        path: out/result.pdf
        verify: bytes
`)
	mount1 := t.TempDir()
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) {
		dirValue := testMacroValue(t, code, "VIYA_OUTPUT_DIR")
		local := strings.TrimPrefix(dirValue, "/pubdata/project/nas/")
		writeFileForTest(t, filepath.Join(mount1, filepath.FromSlash(local), "result.pdf"), "%PDF-1.4\nstartxref\n0\n%%EOF\n")
	}})
	artifactDir := filepath.Join(t.TempDir(), "run")
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir, "--mount", "shared="+mount1)
	if err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, stdout)
	}
	var runResultValue planRunResult
	if err := json.Unmarshal([]byte(stdout), &runResultValue); err != nil {
		t.Fatal(err)
	}
	originalSHA := runResultValue.Tasks[0].Outputs[0].SHA256
	if originalSHA == "" {
		t.Fatalf("run did not record original output SHA: %#v", runResultValue.Tasks[0].Outputs)
	}
	// Copy to a new mount, then replace the file with different valid bytes.
	mount2 := t.TempDir()
	copyTree(t, mount1, mount2)
	serverPath := runResultValue.Tasks[0].Outputs[0].ServerPath
	relative := strings.TrimPrefix(serverPath, "/pubdata/project/nas/")
	changedPath := filepath.Join(mount2, filepath.FromSlash(relative))
	writeFileForTest(t, changedPath, "%PDF-1.4\n% changed bytes\nstartxref\n0\n%%EOF\n")
	newSHA := sha256HexBytes(mustRead(t, changedPath))
	recoveryDir := filepath.Join(t.TempDir(), "recover-changed")
	changedOut, _, changedErr := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json", "--mount", "shared="+mount2)
	if changedErr == nil {
		t.Fatalf("changed NAS file recovery reported success: %s", changedOut)
	}
	var changed recoverResult
	if err := json.Unmarshal([]byte(changedOut), &changed); err != nil {
		t.Fatal(err)
	}
	validateResultJSON(t, loadResultSchema(t), "recover", changedOut)
	if changed.OK || changed.Recovered || changed.RecoveryStatus != recoverOutcomeIncomplete {
		t.Fatalf("changed NAS result = %#v", changed)
	}
	var output runRecordOutput
	for _, task := range changed.Tasks {
		if len(task.Outputs) > 0 {
			output = task.Outputs[0]
		}
	}
	if output.Status != deliverableChanged || output.HashCheck != "mismatch" ||
		output.OriginalSHA256 != originalSHA || output.SHA256 != originalSHA ||
		output.ObservedSHA256 != newSHA || !strings.Contains(output.Error, "changed") {
		t.Fatalf("changed output = %#v (original=%s new=%s)", output, originalSHA, newSHA)
	}
	if changed.Deliverables.Status != deliverableIncomplete || !strings.Contains(changed.Error, "changed") {
		t.Fatalf("changed deliverables/error = %#v / %q", changed.Deliverables, changed.Error)
	}

	// A legacy record without the original SHA must report a first read, not a
	// match against original evidence, and must preserve an empty original hash.
	record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
	for i := range record.Outputs {
		record.Outputs[i].SHA256 = ""
		record.Outputs[i].OriginalSHA256 = ""
	}
	for ti := range record.Tasks {
		for oi := range record.Tasks[ti].Outputs {
			record.Tasks[ti].Outputs[oi].SHA256 = ""
			record.Tasks[ti].Outputs[oi].OriginalSHA256 = ""
		}
	}
	legacyPath := filepath.Join(t.TempDir(), "legacy-nas-record.json")
	writeRunRecordFile(t, legacyPath, record)
	legacyOut, _, legacyErr := executeCLI("recover", "--run-record", legacyPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--mount", "shared="+mount1)
	if legacyErr == nil {
		t.Fatalf("first-read NAS recovery of verify: bytes passed formal delivery: %s", legacyOut)
	}
	var legacy recoverResult
	if err := json.Unmarshal([]byte(legacyOut), &legacy); err != nil {
		t.Fatal(err)
	}
	var legacyOutput runRecordOutput
	for _, task := range legacy.Tasks {
		if len(task.Outputs) > 0 {
			legacyOutput = task.Outputs[0]
		}
	}
	if legacyOutput.Status != deliverableObserved || legacyOutput.HashCheck != "first_read" ||
		legacyOutput.OriginalSHA256 != "" || legacyOutput.SHA256 != "" || legacyOutput.ObservedSHA256 == "" ||
		legacyOutput.Verification != "first-bytes-read" {
		t.Fatalf("legacy first-read output = %#v", legacyOutput)
	}
	if !strings.Contains(strings.Join(legacy.Limitations, " "), "not verified against original") &&
		!strings.Contains(legacyOutput.Error, "first time") {
		t.Fatalf("legacy first-read was not distinguished: limitations=%v output=%#v", legacy.Limitations, legacyOutput)
	}
}

func TestRecoverRejectsMissingEndpointAndWrongBackendOffline(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("recovery contacted Viya before environment validation: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	base := runRecord{
		SchemaVersion: runRecordSchemaVersion,
		Kind:          "run", Backend: "compute", RunID: "run-1",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		Status:      submissionRemoteTerminated,
		Environment: runEnvironment{Endpoint: server.URL, Backend: "compute"},
		IDs:         runRecordIDs{SessionID: "session-1", JobID: "job-1"},
	}
	missingEndpoint := base
	missingEndpoint.Environment.Endpoint = ""
	missingPath := filepath.Join(t.TempDir(), "missing-endpoint.json")
	writeRunRecordFile(t, missingPath, missingEndpoint)
	out, _, err := executeCLI("recover", "--run-record", missingPath, "--base-url", server.URL,
		"--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("missing endpoint recovery passed: %s", out)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.EnvironmentVerified || result.ErrorCode != "recover.missing_environment" || result.OK {
		t.Fatalf("missing endpoint result = %#v", result)
	}
	wrongBackend := base
	wrongBackend.Backend = "batch"
	wrongPath := filepath.Join(t.TempDir(), "wrong-backend.json")
	writeRunRecordFile(t, wrongPath, wrongBackend)
	out2, _, err := executeCLI("recover", "--run-record", wrongPath, "--base-url", server.URL,
		"--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("wrong backend recovery passed: %s", out2)
	}
	var result2 recoverResult
	if err := json.Unmarshal([]byte(out2), &result2); err != nil {
		t.Fatal(err)
	}
	if result2.EnvironmentVerified || result2.ErrorCode != "recover.invalid_record" || result2.OK {
		t.Fatalf("wrong backend result = %#v", result2)
	}
	if requests.Load() != 0 {
		t.Fatalf("environment validation made %d remote requests", requests.Load())
	}
}

func TestRecoverJobExecutionRunningAndHTMLRejection(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		var logRequests, writes atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				writes.Add(1)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/jobExecution/jobs/job-1" {
				_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
				return
			}
			if strings.Contains(r.URL.Path, "/log") {
				logRequests.Add(1)
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		record := runRecord{
			SchemaVersion: runRecordSchemaVersion, Kind: "job-execute", Backend: "job-execution",
			RunID: "job-run-1", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
			Status: submissionAccepted, QCPolicy: qcPolicyErrors,
			Environment: runEnvironment{Endpoint: server.URL, Backend: "job-execution"},
			IDs:         runRecordIDs{RequestID: "req-1", JobID: "job-1"},
		}
		recordPath := filepath.Join(t.TempDir(), "run-record.json")
		writeRunRecordFile(t, recordPath, record)
		out, _, err := executeCLI("recover", "--run-record", recordPath, "--base-url", server.URL,
			"--access-token", "t", "-o", "json")
		if err == nil {
			t.Fatalf("running job recovery passed: %s", out)
		}
		var result recoverResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		if result.OK || result.Recovered || result.RecoveryStatus != recoverOutcomeStillRunning ||
			result.Status != statusAccepted || result.State != "running" || result.ErrorCode != "recover.still_running" {
			t.Fatalf("running job recovery = %#v", result)
		}
		if logRequests.Load() != 0 {
			t.Fatalf("running job recovery fetched log %d times", logRequests.Load())
		}
		if writes.Load() != 0 {
			t.Fatalf("running job recovery performed write requests: %d", writes.Load())
		}
	})
	t.Run("html-log", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
				_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":1}`))
			case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
				_, _ = w.Write([]byte(`{"id":"job-1","state":"completed"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobs/job-1":
				_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","logLocation":"/files/files/log-1"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/files/files/log-1/content":
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("<!doctype html><html><body>login page</body></html>"))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		artifactDir := filepath.Join(t.TempDir(), "job")
		out, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"execute", "--request-id", "req-1", "--artifact-dir", artifactDir, "--poll-interval", "10ms")
		if err == nil {
			t.Fatalf("job execute accepted HTML as SAS log: %s", out)
		}
		var result jobExecutionActionResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		if result.OK || result.Evidence.Log.Status == evidenceComplete ||
			!strings.Contains(result.Evidence.Log.Error, "HTML") {
			t.Fatalf("HTML job log result = %#v", result)
		}
		if _, statErr := os.Stat(filepath.Join(artifactDir, "job-log.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("HTML log was persisted as job-log.txt: %v", statErr)
		}
		record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
		recordPath := filepath.Join(t.TempDir(), "html-recovery.json")
		writeRunRecordFile(t, recordPath, record)
		recovered, _, recoverErr := executeCLI("recover", "--run-record", recordPath, "-o", "json",
			"--base-url", server.URL, "--access-token", "t")
		if recoverErr == nil {
			t.Fatalf("HTML job log recovery passed: %s", recovered)
		}
		var rec recoverResult
		if err := json.Unmarshal([]byte(recovered), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.OK || rec.Evidence.Log.Status == evidenceComplete || !strings.Contains(rec.Evidence.Log.Error, "HTML") {
			t.Fatalf("HTML recovery result = %#v", rec)
		}
	})
}

func TestSubmitPersistsSubmittingBeforePOSTForAllBackends(t *testing.T) {
	readAtPost := func(t *testing.T, artifactDir string) runRecord {
		t.Helper()
		record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
		return record
	}
	t.Run("run", func(t *testing.T) {
		artifactDir := filepath.Join(t.TempDir(), "run")
		var captured runRecord
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
				_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
				_, _ = w.Write([]byte(`{"id":"session-1"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
				captured = readAtPost(t, artifactDir)
				_, _ = w.Write([]byte(`{"id":"job-1"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("NOTE: ok\n"))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(""))
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/job-1"):
				_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		defer server.Close()
		if out, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"--artifact-dir", artifactDir, "--code", "data _null_; run;"); err != nil {
			t.Fatalf("run error = %v; stdout=%s", err, out)
		}
		if captured.Status != submissionSubmitting || captured.IDs.SessionID != "session-1" || captured.IDs.JobID != "" {
			t.Fatalf("record at POST = %#v", captured)
		}
		final := readAtPost(t, artifactDir)
		if final.IDs.JobID != "job-1" || final.Status != submissionRemoteTerminated || final.QCPolicy != qcPolicyErrors {
			t.Fatalf("final record = %#v", final)
		}
	})
	t.Run("compute-plan", func(t *testing.T) {
		dir := t.TempDir()
		writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
		planPath := filepath.Join(dir, "plan.yaml")
		writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: submitting-plan
tasks:
  - id: a
    program: {file: a.sas}
`)
		artifactDir := filepath.Join(t.TempDir(), "plan")
		var captured runRecord
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
				_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
				_, _ = w.Write([]byte(`{"id":"session-1"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
				captured = readAtPost(t, artifactDir)
				_, _ = w.Write([]byte(`{"id":"job-1"}`))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("NOTE: ok\n"))
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(""))
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/job-1"):
				_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		defer server.Close()
		if out, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
			"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir); err != nil {
			t.Fatalf("plan run error = %v; stdout=%s", err, out)
		}
		if captured.Status != submissionSubmitting || len(captured.Tasks) != 1 ||
			captured.Tasks[0].SubmissionStatus != submissionSubmitting || captured.Tasks[0].SessionID != "session-1" ||
			captured.Tasks[0].JobID != "" {
			t.Fatalf("plan record at POST = %#v", captured)
		}
		final := readAtPost(t, artifactDir)
		if len(final.Tasks) != 1 || final.Tasks[0].JobID != "job-1" || final.Status != submissionRemoteTerminated {
			t.Fatalf("final plan record = %#v", final)
		}
	})
	t.Run("batch-run", func(t *testing.T) {
		artifactDir := filepath.Join(t.TempDir(), "batch")
		var captured runRecord
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
				_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
				_, _ = w.Write([]byte(`{"id":"fs-1"}`))
			case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/"):
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
				captured = readAtPost(t, artifactDir)
				_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
			case r.Method == http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		if out, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
			"--artifact-dir", artifactDir); err != nil {
			t.Fatalf("batch run error = %v; stdout=%s", err, out)
		}
		if captured.Status != submissionSubmitting || captured.IDs.FileSetID != "fs-1" || captured.IDs.JobID != "" {
			t.Fatalf("batch record at POST = %#v", captured)
		}
		final := readAtPost(t, artifactDir)
		if final.IDs.FileSetID != "fs-1" || final.IDs.JobID != "job-1" || final.Status != submissionRemoteTerminated {
			t.Fatalf("final batch record = %#v", final)
		}
	})
	t.Run("job-execute", func(t *testing.T) {
		artifactDir := filepath.Join(t.TempDir(), "job")
		var captured runRecord
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
				_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":1}`))
			case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
				captured = readAtPost(t, artifactDir)
				_, _ = w.Write([]byte(`{"id":"job-1","state":"pending","jobRequest":{"id":"req-1","version":1}}`))
			case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobs/job-1":
				_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","logLocation":"/files/files/log-1"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/files/files/log-1/content":
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("NOTE: ok\n"))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		if out, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"execute", "--request-id", "req-1", "--artifact-dir", artifactDir, "--poll-interval", "10ms"); err != nil {
			t.Fatalf("job execute error = %v; stdout=%s", err, out)
		}
		if captured.Status != submissionSubmitting || captured.IDs.RequestID != "req-1" || captured.IDs.JobID != "" {
			t.Fatalf("job record at POST = %#v", captured)
		}
		final := readAtPost(t, artifactDir)
		if final.IDs.JobID != "job-1" || final.IDs.RequestID != "req-1" || final.Status != submissionRemoteTerminated {
			t.Fatalf("final job record = %#v", final)
		}
	})
}

func TestProcessKillAfterPOSTLeavesSubmittingAndRecoveryReportsUnknown(t *testing.T) {
	binary := buildCLIBinary(t)
	artifactDir := filepath.Join(t.TempDir(), "run")
	postSeen := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			once.Do(func() { close(postSeen) })
			<-release
			w.WriteHeader(http.StatusGatewayTimeout)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	cmd := exec.Command(binary, "run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", artifactDir, "--code", "data _null_; run;")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "SAS_CLI_PROFILE=", "VIYA_PROFILE=", "SAS_PROFILE=")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start binary: %v", err)
	}
	select {
	case <-postSeen:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		close(release)
		t.Fatal("server did not receive job POST")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill process: %v", err)
	}
	_ = cmd.Wait()
	close(release)
	record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
	if record.Status != submissionSubmitting || record.IDs.SessionID != "session-1" || record.IDs.JobID != "" {
		t.Fatalf("record after kill in POST window = %#v", record)
	}
	if !strings.Contains(record.NextStep, "viya-cli recover --run-record") || !strings.Contains(record.NextStep, artifactDir) {
		t.Fatalf("nextStep is not an actionable recovery path: %q", record.NextStep)
	}
	requests.Store(0)
	recovered, _, recoverErr := executeCLI("recover", "--run-record", artifactDir, "--base-url", server.URL,
		"--access-token", "t", "-o", "json")
	if recoverErr == nil {
		t.Fatalf("recovery of unknown submitted job reported success: %s", recovered)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(recovered), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Recovered || result.SubmissionStatus != submissionUnknown ||
		result.ErrorCode != "recover.submission_unknown" || !result.EnvironmentVerified {
		t.Fatalf("recovery after killed POST = %#v", result)
	}
	if requests.Load() != 0 {
		t.Fatalf("unknown-state recovery made %d requests; want conservative no-query unknown", requests.Load())
	}
	unchanged := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
	if unchanged.Status != submissionSubmitting || unchanged.IDs.JobID != "" {
		t.Fatalf("read-only recovery modified the original record: %#v", unchanged)
	}
}

func TestSubmitRejectedIsDistinctAndNotRetried(t *testing.T) {
	t.Run("run", func(t *testing.T) {
		var jobPosts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
				_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
				_, _ = w.Write([]byte(`{"id":"session-1"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
				jobPosts.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"invalid request"}`))
			case r.Method == http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		artifactDir := filepath.Join(t.TempDir(), "run")
		out, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"--artifact-dir", artifactDir, "--code", "data _null_; run;")
		if err == nil {
			t.Fatalf("rejected run passed: %s", out)
		}
		var result runResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		if result.SubmissionStatus != submissionRejected || result.ErrorCode != "submit.rejected" || result.JobID != "" {
			t.Fatalf("rejected run result = %#v", result)
		}
		record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
		if record.Status != submissionRejected {
			t.Fatalf("rejected record status = %q", record.Status)
		}
		if jobPosts.Load() != 1 {
			t.Fatalf("job POST count = %d, want 1 (no retry)", jobPosts.Load())
		}
	})
	t.Run("batch", func(t *testing.T) {
		var jobPosts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
				_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
				_, _ = w.Write([]byte(`{"id":"fs-1"}`))
			case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/"):
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
				jobPosts.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"invalid batch request"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		out, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--artifact-dir", filepath.Join(t.TempDir(), "batch"))
		if err == nil {
			t.Fatalf("rejected batch run passed: %s", out)
		}
		var result batchRunResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		if result.SubmissionStatus != submissionRejected || result.ErrorCode != "submit.rejected" {
			t.Fatalf("rejected batch result = %#v", result)
		}
		if jobPosts.Load() != 1 {
			t.Fatalf("batch job POST count = %d, want 1", jobPosts.Load())
		}
	})
	t.Run("job-execute", func(t *testing.T) {
		var jobPosts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
				_, _ = w.Write([]byte(`{"id":"req-1","name":"flow","version":1}`))
			case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
				jobPosts.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"rejected"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		out, _, err := executeCLI("job", "--base-url", server.URL, "--access-token", "t", "-o", "json",
			"execute", "--request-id", "req-1")
		if err == nil {
			t.Fatalf("rejected job execute passed: %s", out)
		}
		var result jobExecutionActionResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		if result.SubmissionStatus != submissionRejected || result.ErrorCode != "submit.rejected" {
			t.Fatalf("rejected job execute result = %#v", result)
		}
		if jobPosts.Load() != 1 {
			t.Fatalf("job POST count = %d, want 1", jobPosts.Load())
		}
	})
}

func TestExistenceProbeParserHardening(t *testing.T) {
	probes := []existenceProbe{{Key: "ANALYSIS", OutputName: "analysis", ServerPath: "/pubdata/x/a.csv"}}
	valid := parseExistenceProbes("NOTE: done\nVIYA_CLI_FILEEXIST ANALYSIS=1\n", probes, true)
	if !valid["ANALYSIS"].Valid || valid["ANALYSIS"].Value != 1 {
		t.Fatalf("valid marker = %#v", valid["ANALYSIS"])
	}
	sourceEcho := "NOTE: done\n123  %put VIYA_CLI_FILEEXIST ANALYSIS=%sysfunc(fileexist(\"/pubdata/x/a.csv\"));\nVIYA_CLI_FILEEXIST ANALYSIS=1\n"
	if got := parseExistenceProbes(sourceEcho, probes, true)["ANALYSIS"]; !got.Valid || got.Value != 1 {
		t.Fatalf("source echo interfered with emitted marker: %#v", got)
	}
	echoOnly := "NOTE: done\n123  %put VIYA_CLI_FILEEXIST ANALYSIS=%sysfunc(fileexist(\"/pubdata/x/a.csv\"));\n"
	if got := parseExistenceProbes(echoOnly, probes, true)["ANALYSIS"]; got.Valid {
		t.Fatalf("source echo alone was trusted: %#v", got)
	}
	duplicate := "NOTE: done\nVIYA_CLI_FILEEXIST ANALYSIS=1\nVIYA_CLI_FILEEXIST ANALYSIS=1\n"
	if got := parseExistenceProbes(duplicate, probes, true)["ANALYSIS"]; got.Valid || !strings.Contains(got.Error, "duplicate") {
		t.Fatalf("duplicate marker = %#v", got)
	}
	conflicting := "NOTE: done\nVIYA_CLI_FILEEXIST ANALYSIS=1\nVIYA_CLI_FILEEXIST ANALYSIS=0\n"
	if got := parseExistenceProbes(conflicting, probes, true)["ANALYSIS"]; got.Valid {
		t.Fatalf("conflicting marker was trusted: %#v", got)
	}
	malformed := "NOTE: done\nVIYA_CLI_FILEEXIST ANALYSIS=2\n"
	if got := parseExistenceProbes(malformed, probes, true)["ANALYSIS"]; got.Valid {
		t.Fatalf("malformed marker was trusted: %#v", got)
	}
	if got := parseExistenceProbes(validLogPlaceholder(valid), probes, false)["ANALYSIS"]; got.Valid || !strings.Contains(got.Error, "not complete") {
		t.Fatalf("marker in incomplete log was trusted: %#v", got)
	}
}

func validLogPlaceholder(_ map[string]existenceProbeResult) string {
	return "NOTE: done\nVIYA_CLI_FILEEXIST ANALYSIS=1\n"
}

func TestNoMountPlanExistenceEchoOrDuplicateBlocksDependent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		logLines  string
		wantError string
	}{
		{"source-echo-only", "123  %put VIYA_CLI_FILEEXIST ANALYSIS=%sysfunc(fileexist(\"/pubdata/project/gate/work/x/analysis.csv\"));\n", "no trusted in-pod existence marker"},
		{"duplicate-marker", "VIYA_CLI_FILEEXIST ANALYSIS=1\nVIYA_CLI_FILEEXIST ANALYSIS=1\n", "duplicate in-pod existence markers"},
		{"conflicting-marker", "VIYA_CLI_FILEEXIST ANALYSIS=1\nVIYA_CLI_FILEEXIST ANALYSIS=0\n", "duplicate in-pod existence markers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFileForTest(t, filepath.Join(dir, "project.yaml"), `kind: clinical-project
version: 1
name: gate
storage:
  - name: shared
    serverRoot: /pubdata/project/gate
`)
			writeFileForTest(t, filepath.Join(dir, "sas", "prepare.sas"), "%put NOTE: prepare;\n")
			writeFileForTest(t, filepath.Join(dir, "sas", "dependent.sas"), "%put NOTE: dependent;\n")
			planPath := filepath.Join(dir, "plan.yaml")
			writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: gate
project: project.yaml
tasks:
  - id: prepare
    program: {file: sas/prepare.sas}
    outputs:
      - name: analysis
        storage: shared
        path: work/analysis.csv
        role: intermediate
        verify: reference
  - id: dependent
    needs: [prepare]
    program: {file: sas/dependent.sas}
    inputs:
      - name: analysis
        from: prepare.analysis
`)
			var mu sync.Mutex
			var submissions []string
			sessionSeq, jobSeq := 0, 0
			jobTask := map[string]string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
					_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
					sessionSeq++
					_, _ = fmt.Fprintf(w, `{"id":"session-%d"}`, sessionSeq)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
					var body struct {
						Variables map[string]any `json:"variables"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					task, _ := body.Variables["VIYA_PLAN_TASK"].(string)
					jobSeq++
					id := fmt.Sprintf("job-%d", jobSeq)
					submissions = append(submissions, task)
					jobTask[id] = task
					_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
					parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/compute/sessions/"), "/")
					task := jobTask[parts[2]]
					w.Header().Set("Content-Type", "text/plain")
					if task == "prepare" {
						_, _ = w.Write([]byte("NOTE: prepare completed\n" + tc.logLines))
					} else {
						_, _ = w.Write([]byte("NOTE: dependent completed\n"))
					}
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
					w.Header().Set("Content-Type", "text/plain")
					_, _ = w.Write([]byte(""))
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/"):
					parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/compute/sessions/"), "/")
					_, _ = fmt.Fprintf(w, `{"id":%q,"state":"completed","jobConditionCode":0}`, parts[2])
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()
			out, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
				"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
			if err == nil {
				t.Fatalf("plan run released dependent despite untrusted existence evidence: %s", out)
			}
			var result planRunResult
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			for _, task := range result.Tasks {
				if task.ID == "prepare" {
					if task.Status != statusFailed || len(task.Outputs) != 1 || task.Outputs[0].HandoffReady ||
						!strings.Contains(task.Outputs[0].Error, tc.wantError) {
						t.Fatalf("prepare task = %#v", task)
					}
				}
				if task.ID == "dependent" && task.Status != statusBlocked {
					t.Fatalf("dependent task = %#v", task)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			for _, task := range submissions {
				if task == "dependent" {
					t.Fatalf("dependent was submitted: %v", submissions)
				}
			}
		})
	}
}

func TestBatchNASPathConflictsFailOffline(t *testing.T) {
	dir := t.TempDir()
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: batch-paths
storage:
  - name: shared
    serverRoot: /pubdata/demo
  - name: tfl
    serverRoot: /pubdata/demo/tfl
  - name: a
    serverRoot: /pubdata/a
  - name: b
    serverRoot: /pubdata/b
raw:
  - name: visits
    storage: shared
    path: raw/visits.csv
    format: csv
`)
	codePath := filepath.Join(dir, "program.sas")
	writeFileForTest(t, codePath, "data _null_; run;\n")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"nested-alias-outputs", []string{"--expect-nas", "shared:tfl/out/a.pdf", "--expect-nas", "tfl:out/a.pdf"}, "duplicate path"},
		{"log-collides-output", []string{"--expect-nas", "tfl:out/a.pdf", "--rem-log-path", "/pubdata/demo/tfl/out/a.pdf"}, "conflict"},
		{"local-mount-alias", []string{"--expect-nas", "a:out/a.pdf", "--expect-nas", "b:out/a.pdf"}, "local path"},
		{"declared-overwrites-raw", []string{"--expect-nas", "shared:raw/visits.csv"}, "conflict"},
		{"prefix-conflict", []string{"--expect-nas", "shared:out", "--expect-nas", "shared:out/a.pdf"}, "prefix"},
		{"nas-program-unsupported", []string{"--program-storage", "shared", "--program-path", "sas/a.sas"}, "not supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				t.Errorf("offline Batch preflight contacted Viya: %s %s", r.Method, r.URL.Path)
			}))
			defer server.Close()
			localAliasRoot := t.TempDir()
			args := []string{"batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
				"run", "--file", codePath, "--context-id", "ctx-1", "--project", projectPath,
				"--mount", "shared=" + t.TempDir(), "--mount", "tfl=" + t.TempDir(),
				"--mount", "a=" + localAliasRoot, "--mount", "b=" + localAliasRoot,
				"--artifact-dir", filepath.Join(t.TempDir(), "art")}
			args = append(args, tc.args...)
			out, _, err := executeCLI(args...)
			if err == nil {
				t.Fatalf("batch conflict case passed preflight: %s", out)
			}
			if !strings.Contains(strings.ToLower(out), strings.ToLower(tc.want)) {
				t.Fatalf("stdout = %s, want %q", out, tc.want)
			}
			if requests.Load() != 0 {
				t.Fatalf("preflight made %d remote requests", requests.Load())
			}
		})
	}
}

func TestRecoverArtifactWriteFailureDoesNotClaimPreservedEvidence(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: artifact-fail
tasks:
  - id: a
    program: {file: a.sas}
`)
	server, _ := newPlanMock(t, planMockOptions{})
	artifactDir := filepath.Join(t.TempDir(), "run")
	if out, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir); err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, out)
	}
	recoveryDir := filepath.Join(t.TempDir(), "recover")
	// Sabotage the task log destination by making log.txt a directory when the
	// recovery GET occurs. The file cannot be persisted and must not be reported
	// as preserved.
	blocker := filepath.Join(recoveryDir, "tasks", "01-a", "log.txt")
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: synthetic task completed\n"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs/job-1"):
			w.Header().Set("Content-Type", "application/json")
			_ = os.MkdirAll(blocker, 0o700)
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	out, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("recovery with artifact write failure passed: %s", out)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	validateResultJSON(t, loadResultSchema(t), "recover", out)
	if result.OK || result.Recovered || result.ArtifactError == "" || result.RecoveryStatus != recoverOutcomeIncomplete {
		t.Fatalf("artifact failure result = %#v", result)
	}
	if len(result.Tasks) != 1 || result.Tasks[0].LogPath != "" || result.Tasks[0].LogSHA256 != "" {
		t.Fatalf("artifact failure still reported task log preserved: %#v", result.Tasks)
	}
}

func TestRecoverBatchRunningDoesNotCollectOrClaimSuccess(t *testing.T) {
	var writes, fileGets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/batch/jobs/job-1" {
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"running"}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/batch/fileSets/") {
			fileGets.Add(1)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	record := runRecord{
		SchemaVersion: runRecordSchemaVersion, Kind: "batch-run", Backend: "batch",
		RunID: "batch-run-1", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		Status: submissionAccepted, FormalDelivery: true, ExpectedFiles: []string{"ae.rtf"}, LogFile: "program.log",
		QCPolicy:    "batch-return-code",
		Environment: runEnvironment{Endpoint: server.URL, Backend: "batch"},
		IDs:         runRecordIDs{FileSetID: "fs-1", JobID: "job-1"},
	}
	recordPath := filepath.Join(t.TempDir(), "run-record.json")
	writeRunRecordFile(t, recordPath, record)
	out, _, err := executeCLI("recover", "--run-record", recordPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "rec"))
	if err == nil {
		t.Fatalf("running Batch recovery passed: %s", out)
	}
	var result recoverResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Recovered || result.RecoveryStatus != recoverOutcomeStillRunning ||
		result.Status != statusAccepted || result.State != "running" || result.ErrorCode != "recover.still_running" {
		t.Fatalf("running Batch recovery = %#v", result)
	}
	if fileGets.Load() != 0 || writes.Load() != 0 {
		t.Fatalf("running Batch recovery collected files or wrote: fileGets=%d writes=%d", fileGets.Load(), writes.Load())
	}
}
