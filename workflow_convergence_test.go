package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/workflow"
)

func TestWorkflowDiagnosticBranchNotTriggeredWhenUpstreamSucceeds(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "ok", "diagnose")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: skip-diagnostic
root: /pubdata/project/skip
steps:
  - id: ok
    program: ok.sas
  - id: diagnose
    program: diagnose.sas
    depends: [ok.Failed]
    outputs:
      - name: diagnostic
        path: tfl/diagnostic.pdf
        verify: reference
`)
	server, state := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Fatalf("workflow run error = %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "workflowRun", stdout)
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Status != statusSucceeded {
		t.Fatalf("result = %#v", result)
	}
	byID := map[string]planTaskResult{}
	for _, task := range result.Tasks {
		byID[task.ID] = task
	}
	if byID["ok"].Status != statusSucceeded {
		t.Fatalf("ok = %#v", byID["ok"])
	}
	diagnose := byID["diagnose"]
	if diagnose.Status != statusSkipped || diagnose.ErrorCode != "workflow.condition_not_triggered" ||
		len(diagnose.NotTriggeredBy) != 1 || diagnose.NotTriggeredBy[0] != "ok.Failed" || diagnose.JobID != "" {
		t.Fatalf("diagnose = %#v", diagnose)
	}
	if result.Deliverables.Status != deliverableNotRequested || result.Deliverables.Expected != 0 {
		t.Fatalf("skipped diagnostic output affected default acceptance: %#v", result.Deliverables)
	}
	_, submissions, _ := state.count()
	if strings.Join(submissions, ",") != "ok" {
		t.Fatalf("submissions = %v, want only ok", submissions)
	}
}

func TestWorkflowUpstreamUnknownDoesNotTriggerFailedBranch(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "a", "diagnose")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: unknown-condition
steps:
  - id: a
    program: a.sas
  - id: diagnose
    program: diagnose.sas
    depends: [a.Failed]
`)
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
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"ambiguous"}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
	if err == nil {
		t.Fatalf("submission unknown unexpectedly succeeded: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	byID := map[string]planTaskResult{}
	for _, task := range result.Tasks {
		byID[task.ID] = task
	}
	if byID["a"].Status != statusUnknown || byID["a"].SubmissionStatus != submissionUnknown {
		t.Fatalf("a = %#v", byID["a"])
	}
	diagnose := byID["diagnose"]
	if diagnose.Status != statusBlocked || diagnose.ErrorCode != "workflow.condition_unmet" ||
		len(diagnose.BlockedBy) != 1 || diagnose.BlockedBy[0] != "a.Failed" || diagnose.JobID != "" {
		t.Fatalf("diagnose = %#v, want blocked unresolved, not triggered as failed", diagnose)
	}
	if result.OK || result.Status != statusUnknown || result.SubmissionStatus != submissionUnknown {
		t.Fatalf("result = %#v", result)
	}
	if jobPosts.Load() != 1 {
		t.Fatalf("job POST count = %d, want 1 (no retry and no blocked submission)", jobPosts.Load())
	}
}

func TestWorkflowAcceptanceExplicitSkippedOutputFails(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "ok", "diagnose")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: skipped-required
root: /pubdata/project/skipped
steps:
  - id: ok
    program: ok.sas
  - id: diagnose
    program: diagnose.sas
    depends: [ok.Failed]
    outputs:
      - name: diagnostic
        path: tfl/diagnostic.pdf
        verify: reference
acceptance:
  required:
    - diagnose.diagnostic
`)
	server, _ := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
	if err == nil {
		t.Fatalf("workflow with skipped explicit required output unexpectedly passed: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.ErrorCode != "deliverables.incomplete" || result.Deliverables.Status != deliverableIncomplete ||
		result.Deliverables.Expected != 1 || result.Deliverables.Missing != 1 || len(result.Deliverables.Files) != 1 {
		t.Fatalf("result = %#v", result)
	}
	if result.Workflow == nil || len(result.Workflow.Acceptance) != 1 || result.Workflow.Acceptance[0] != "diagnose.diagnostic" {
		t.Fatalf("explicit acceptance was silently dropped: %#v", result.Workflow)
	}
	if !strings.Contains(result.Deliverables.Files[0].Error, "skipped") {
		t.Fatalf("missing required output detail = %#v", result.Deliverables.Files[0])
	}
}

func TestWorkflowUntrustedReferenceFailsStepAndBlocksSuccessDependent(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "prepare", "consumer")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: untrusted-reference
root: /pubdata/project/untrusted
steps:
  - id: prepare
    program: prepare.sas
    outputs:
      - name: result
        path: work/result.pdf
        verify: reference
  - id: consumer
    program: consumer.sas
    depends: [prepare]
    inputs:
      - name: result
        from: prepare.result
acceptance:
  required:
    - prepare.result
`)
	server, state := newPlanMock(t, planMockOptions{LogOverride: func(task, code string) (string, bool) {
		return "NOTE: synthetic log without existence marker\n", true
	}})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
	if err == nil {
		t.Fatalf("untrusted reference workflow unexpectedly passed: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	byID := map[string]planTaskResult{}
	for _, task := range result.Tasks {
		byID[task.ID] = task
	}
	prepare := byID["prepare"]
	if prepare.Status != statusFailed || prepare.ErrorCode != "plan.handoff_unverified" ||
		len(prepare.Outputs) != 1 || prepare.Outputs[0].HandoffReady {
		t.Fatalf("prepare = %#v", prepare)
	}
	consumer := byID["consumer"]
	if consumer.Status != statusBlocked || consumer.ErrorCode != "workflow.condition_unmet" || consumer.JobID != "" {
		t.Fatalf("consumer = %#v", consumer)
	}
	if result.OK || result.Deliverables.Status != deliverableIncomplete {
		t.Fatalf("result = %#v", result)
	}
	_, submissions, _ := state.count()
	if strings.Contains(strings.Join(submissions, ","), "consumer") {
		t.Fatalf("consumer was submitted despite untrusted reference: %v", submissions)
	}
}

func TestWorkflowRootlessStatusBindings(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "first", "second")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: rootless-bindings
steps:
  - id: first
    program: first.sas
  - id: second
    program: second.sas
    depends: [first]
`)
	server, state := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Fatalf("rootless workflow error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Status != statusSucceeded {
		t.Fatalf("result = %#v", result)
	}
	code := state.codeForTask("second")
	if !strings.Contains(code, "VIYA_STEP_FIRST_EXECUTION=%nrstr(succeeded)") ||
		!strings.Contains(code, "VIYA_STEP_FIRST_GATE=%nrstr(passed)") ||
		!strings.Contains(code, "VIYA_STEP_FIRST_ARTIFACTS=%nrstr(not_declared)") {
		t.Fatalf("rootless downstream step missing status bindings:\n%s", code)
	}
}

func TestWorkflowPreflightRejectsDuplicateKeysNonStringVariablesAndUnsafeIDs(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "duplicate-program-file",
			body: "kind: sas-workflow\nversion: 1\nname: bad\nsteps:\n  - id: a\n    program:\n      file: a.sas\n      file: b.sas\n",
			want: []string{"duplicate mapping key", "file"},
		},
		{
			name: "non-string-variable",
			body: "kind: sas-workflow\nversion: 1\nname: bad\nsteps:\n  - id: a\n    program: a.sas\n    variables:\n      COUNT: 3\n",
			want: []string{"must be a string"},
		},
		{
			name: "case-colliding-ids",
			body: "kind: sas-workflow\nversion: 1\nname: bad\nsteps:\n  - id: AE\n    program: a.sas\n  - id: ae\n    program: a.sas\n",
			want: []string{"case-insensitive", "VIYA_STEP_AE_EXECUTION"},
		},
		{
			name: "sas-binding-name-too-long",
			body: "kind: sas-workflow\nversion: 1\nname: bad\nsteps:\n  - id: thirteenchars\n    program: a.sas\n",
			want: []string{"maximum 32 characters", "VIYA_STEP_THIRTEENCHARS_EXECUTION"},
		},
		{
			name: "multiple-documents",
			body: "kind: sas-workflow\nversion: 1\nname: bad\nsteps:\n  - id: a\n    program: a.sas\n---\nkind: sas-workflow\nversion: 1\nname: extra\nsteps: []\n",
			want: []string{"exactly one"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: a;\n")
			writeFileForTest(t, filepath.Join(dir, "b.sas"), "%put NOTE: b;\n")
			path := filepath.Join(dir, "workflow.yaml")
			writeFileForTest(t, path, tc.body)
			server, state := newPlanMock(t, planMockOptions{})
			defer server.Close()
			stdout, _, err := executeCLI("workflow", "run", "--file", path, "-o", "json",
				"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
			if err == nil {
				t.Fatalf("invalid workflow accepted: %s", stdout)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout missing %q:\n%s", want, stdout)
				}
			}
			requests, submissions, _ := state.count()
			if requests != 0 || len(submissions) != 0 {
				t.Fatalf("invalid workflow made requests=%d submissions=%v", requests, submissions)
			}
			validateResultJSON(t, loadResultSchema(t), "workflowRun", stdout)
		})
	}
}

func TestWorkflowCommandsRejectUnknownSubcommandsAndUnsupportedKinds(t *testing.T) {
	computeHelp, _, err := executeCLI("compute", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(computeHelp, "plan") {
		t.Fatalf("compute help advertises an unexpected plan subcommand:\n%s", computeHelp)
	}
	if out, _, err := executeCLI("compute", "unknown", "check", "--file", "x.yaml"); err == nil {
		t.Fatalf("unknown compute subcommand still succeeded: %s", out)
	}
	if out, _, err := executeCLI("plan", "--help"); err == nil {
		t.Fatalf("top-level plan command exists: %s", out)
	}
	projectHelp, _, err := executeCLI("project", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^\s+run\s`).MatchString(projectHelp) {
		t.Fatalf("project run command exists:\n%s", projectHelp)
	}
	dir := t.TempDir()
	other := filepath.Join(dir, "other-kind.yaml")
	writeFileForTest(t, other, "kind: other\nversion: 1\nname: old\nsteps: []\n")
	server, state := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", other, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run"))
	if err == nil {
		t.Fatalf("workflow accepted unsupported kind: %s", stdout)
	}
	if !strings.Contains(stdout, "unsupported workflow kind") {
		t.Fatalf("unsupported kind rejection = %s", stdout)
	}
	requests, submissions, _ := state.count()
	if requests != 0 || len(submissions) != 0 {
		t.Fatalf("unsupported kind rejection contacted Viya: requests=%d submissions=%v", requests, submissions)
	}
}

func TestWorkflowTargetScopePersistedAndRecoveryDoesNotNeedOriginalFile(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "prepare", "qc", "independent")
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/target-scope"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: target-scope
root: /pubdata/project/target-scope
steps:
  - id: prepare
    program: prepare.sas
    outputs:
      - name: data
        path: work/data.pdf
        verify: bytes
  - id: qc
    program: qc.sas
    depends: [prepare]
    outputs:
      - name: report
        path: tfl/qc.pdf
        verify: bytes
  - id: independent
    program: independent.sas
    outputs:
      - name: other
        path: tfl/other.pdf
        verify: bytes
acceptance:
  required:
    - prepare.data
    - qc.report
    - independent.other
`)
	artifactDir := filepath.Join(t.TempDir(), "run")
	server, state := newPlanMock(t, planMockOptions{OnJob: makeWorkflowOutputWriter(localRoot, serverRoot)})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "--target", "qc", "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("target workflow run error = %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "workflowRun", stdout)
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Workflow == nil || result.Workflow.Target != "qc" ||
		strings.Join(result.Workflow.Selected, ",") != "prepare,qc" ||
		strings.Join(result.Workflow.DeclaredAcceptance, ",") != "prepare.data,qc.report,independent.other" ||
		strings.Join(result.Workflow.Acceptance, ",") != "prepare.data,qc.report" ||
		result.Deliverables.Expected != 2 || result.Deliverables.Collected != 2 {
		t.Fatalf("target run result = %#v", result)
	}
	record := readRunRecordFile(t, filepath.Join(artifactDir, "run-record.json"))
	if record.WorkflowScope == nil || record.WorkflowScope.Target != "qc" ||
		strings.Join(record.WorkflowScope.SelectedSteps, ",") != "prepare,qc" ||
		strings.Join(record.WorkflowScope.AcceptanceRequired, ",") != "prepare.data,qc.report" ||
		!record.WorkflowScope.AcceptanceExplicit {
		t.Fatalf("run record workflow scope = %#v", record.WorkflowScope)
	}
	_, submissionsBefore, _ := state.count()
	// Recovery on another machine does not require the original YAML.
	if err := os.Remove(workflowPath); err != nil {
		t.Fatal(err)
	}
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err = executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--mount", "root="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("target recovery error = %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "recover", stdout)
	var recovered recoverResult
	if err := json.Unmarshal([]byte(stdout), &recovered); err != nil {
		t.Fatal(err)
	}
	if !recovered.OK || recovered.Status != statusSucceeded || recovered.Deliverables.Expected != 2 ||
		recovered.Deliverables.Collected != 2 || recovered.Deliverables.Status != deliverableCollected {
		t.Fatalf("recovered = %#v", recovered)
	}
	if recovered.WorkflowScope == nil || recovered.WorkflowScope.Target != "qc" ||
		strings.Join(recovered.WorkflowScope.AcceptanceRequired, ",") != "prepare.data,qc.report" {
		t.Fatalf("recovered workflow scope = %#v", recovered.WorkflowScope)
	}
	if !strings.Contains(strings.Join(recovered.Limitations, " "), "workflow file is not present") {
		t.Fatalf("missing workflow identity limitation = %v", recovered.Limitations)
	}
	_, submissionsAfter, _ := state.count()
	if len(submissionsAfter) != len(submissionsBefore) {
		t.Fatalf("recovery submitted work: before=%v after=%v", submissionsBefore, submissionsAfter)
	}
}

func TestWorkflowRecoveryPartialNotStartedIsNotWholeSuccess(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "a", "b")
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/partial"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: partial-recovery
root: /pubdata/project/partial
steps:
  - id: a
    program: a.sas
    outputs:
      - name: a-out
        path: tfl/a.pdf
        verify: bytes
  - id: b
    depends: [a]
    program: b.sas
    outputs:
      - name: b-out
        path: tfl/b.pdf
        verify: bytes
acceptance:
  required:
    - a.a-out
`)
	artifactDir := filepath.Join(t.TempDir(), "run")
	server, state := newPlanMock(t, planMockOptions{OnJob: makeWorkflowOutputWriter(localRoot, serverRoot)})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("setup run error = %v; stdout=%s", err, stdout)
	}
	recordPath := filepath.Join(artifactDir, "run-record.json")
	record := readRunRecordFile(t, recordPath)
	for index := range record.Tasks {
		if record.Tasks[index].ID == "b" {
			record.Tasks[index].Status = statusNotStarted
			record.Tasks[index].SessionID = ""
			record.Tasks[index].JobID = ""
			record.Tasks[index].State = ""
			record.Tasks[index].ErrorCode = "plan.not_dispatched"
			record.Tasks[index].Error = "not dispatched: local run interrupted"
			for outIndex := range record.Tasks[index].Outputs {
				record.Tasks[index].Outputs[outIndex].Status = ""
				record.Tasks[index].Outputs[outIndex].SHA256 = ""
			}
		}
	}
	for index := range record.Outputs {
		if record.Outputs[index].TaskID == "b" {
			record.Outputs[index].Status = ""
			record.Outputs[index].SHA256 = ""
		}
	}
	writeRunRecordFile(t, recordPath, record)
	_, submissionsBefore, _ := state.count()
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err = executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--mount", "root="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("partial workflow recovery reported success: %s", stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "recover", stdout)
	var recovered recoverResult
	if err := json.Unmarshal([]byte(stdout), &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.OK || recovered.Recovered || recovered.Status != statusNotStarted ||
		recovered.RecoveryStatus != recoverOutcomeIncomplete || recovered.ErrorCode != "recover.incomplete" {
		t.Fatalf("partial recovery = %#v", recovered)
	}
	if recovered.Deliverables.Expected != 1 || recovered.Deliverables.Collected != 1 {
		t.Fatalf("recovery acceptance scope = %#v, want only persisted required acceptance", recovered.Deliverables)
	}
	if !strings.Contains(recovered.Error, "b") {
		t.Fatalf("partial recovery error = %q", recovered.Error)
	}
	foundB := false
	for _, task := range recovered.Tasks {
		if task.ID == "b" && task.Status == statusNotStarted && task.RecoveryStatus == recoverOutcomeNotRun {
			foundB = true
		}
	}
	if !foundB {
		t.Fatalf("recovered tasks = %#v", recovered.Tasks)
	}
	_, submissionsAfter, _ := state.count()
	if len(submissionsAfter) != len(submissionsBefore) {
		t.Fatalf("partial recovery submitted jobs: before=%v after=%v", submissionsBefore, submissionsAfter)
	}

	// An older workflow record without persisted scope cannot be promoted to
	// whole-workflow success; it reports the limitation explicitly.
	deleteScope := record
	deleteScope.WorkflowScope = nil
	legacyPath := filepath.Join(t.TempDir(), "legacy-workflow-record.json")
	writeRunRecordFile(t, legacyPath, deleteScope)
	legacyDir := filepath.Join(t.TempDir(), "legacy-recovery")
	legacyOut, _, legacyErr := executeCLI("recover", "--run-record", legacyPath, "--artifact-dir", legacyDir,
		"--mount", "root="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if legacyErr == nil {
		t.Fatalf("workflow record without scope reported success: %s", legacyOut)
	}
	var legacy recoverResult
	if err := json.Unmarshal([]byte(legacyOut), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.OK || legacy.Recovered || legacy.RecoveryStatus != recoverOutcomeIncomplete ||
		!strings.Contains(strings.Join(legacy.Limitations, " "), "does not persist the workflow selection scope") {
		t.Fatalf("legacy workflow recovery = %#v", legacy)
	}
}

func TestWorkflowRecoverySkippedDiagnosticIsNotFakeFailure(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "ok", "diagnose")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: recover-skipped
root: /pubdata/project/recover-skip
steps:
  - id: ok
    program: ok.sas
  - id: diagnose
    program: diagnose.sas
    depends: [ok.Failed]
`)
	artifactDir := filepath.Join(t.TempDir(), "run")
	server, state := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("workflow run error = %v; stdout=%s", err, stdout)
	}
	_, submissionsBefore, _ := state.count()
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err = executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("skipped diagnostic recovery error = %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "recover", stdout)
	var recovered recoverResult
	if err := json.Unmarshal([]byte(stdout), &recovered); err != nil {
		t.Fatal(err)
	}
	if !recovered.OK || recovered.Status != statusSucceeded || recovered.RecoveryStatus != recoverOutcomeQuerySucceeded {
		t.Fatalf("skipped diagnostic recovery = %#v", recovered)
	}
	found := false
	for _, task := range recovered.Tasks {
		if task.ID == "diagnose" {
			found = true
			if task.Status != statusSkipped || task.RecoveryStatus != recoverOutcomeNotTriggered {
				t.Fatalf("diagnose recovery = %#v", task)
			}
		}
	}
	if !found {
		t.Fatalf("diagnose missing from recovery tasks: %#v", recovered.Tasks)
	}
	_, submissionsAfter, _ := state.count()
	if len(submissionsAfter) != len(submissionsBefore) {
		t.Fatalf("skipped recovery submitted work: before=%v after=%v", submissionsBefore, submissionsAfter)
	}
}

func TestWorkflowExampleQCSASWritesResultAndUsesBoundInputs(t *testing.T) {
	_, _, doc, issues, err := workflow.Load("examples/workflow.yaml")
	if err != nil || len(issues) > 0 {
		t.Fatalf("load example: err=%v issues=%v", err, issues)
	}
	if doc.Study == nil || doc.Study.DenominatorSource != "raw/demographics_2026-01-01.xlsx" {
		t.Fatalf("example denominatorSource = %#v", doc.Study)
	}
	qcSource, err := os.ReadFile(filepath.Join("examples", "sas", "qc.sas"))
	if err != nil {
		t.Fatal(err)
	}
	qc := string(qcSource)
	for _, want := range []string{
		"&VIYA_INPUT_TABLE", "&VIYA_INPUT_LISTING",
		"VIYA_OUTPUT_PATH_QC_RESULT",
		"call symputx(\"qc_status\", \"FAIL\")",
		"put \"overall,.,.,&qc_status\";",
		"put \"listing_mismatches,&listing_mismatch,0,&qc_status\";",
		"put \"table_mismatches,&table_mismatch,0,&qc_status\";",
	} {
		if !strings.Contains(qc, want) {
			t.Fatalf("examples/sas/qc.sas missing %q", want)
		}
	}
	// Every VIYA_* macro referenced by qc.sas must be bound by the workflow
	// step inputs/outputs or top-level inputs.
	bound := map[string]bool{
		"VIYA_INPUT_RAW_VISITS": true, "VIYA_INPUT_RAW_DEMOGRAPHICS": true,
		"VIYA_INPUT_TABLE": true, "VIYA_INPUT_LISTING": true,
		"VIYA_INPUT_TABLE_CELLS": true, "VIYA_INPUT_LISTING_CELLS": true,
		"VIYA_OUTPUT_PATH_QC_RESULT": true, "VIYA_OUTPUT_DIR": true,
	}
	refPattern := regexp.MustCompile(`&(VIYA_[A-Z0-9_]+)`)
	for _, match := range refPattern.FindAllStringSubmatch(qc, -1) {
		if !bound[match[1]] {
			t.Fatalf("examples/sas/qc.sas references unbound macro %s", match[1])
		}
	}
	// Ensure the example workflow actually passes the table/listing artifacts
	// into qc so those bindings are real.
	example, err := os.ReadFile("examples/workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	exampleText := string(example)
	for _, want := range []string{
		"from: table.t-14-1-1\n", "from: listing.t-14-1-2\n",
		"from: table.t-14-1-1-cells", "from: listing.t-14-1-2-cells",
	} {
		if !strings.Contains(exampleText, want) {
			t.Fatalf("examples/workflow.yaml missing qc input %q", want)
		}
	}
	// The declared denominator source matches the table denominator basis.
	if !strings.Contains(exampleText, "denominatorSource: raw/demographics_2026-01-01.xlsx") {
		t.Fatalf("examples/workflow.yaml denominatorSource does not match table denominator basis")
	}
}

func TestPlanLocalDeliveryFailureSummaryKeepsVerificationAndDeliveryDistinct(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "write")
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/deliver-summary"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: delivery-summary
root: /pubdata/project/deliver-summary
steps:
  - id: write
    program: write.sas
    outputs:
      - name: report
        path: tfl/report.pdf
        deliver: local
`)
	artifactDir := filepath.Join(t.TempDir(), "run")
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) {
		makeWorkflowOutputWriter(localRoot, serverRoot)(task, code, session)
		_ = os.WriteFile(filepath.Join(artifactDir, "deliverables"), []byte("blocked"), 0o600)
	}})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("delivery failure unexpectedly succeeded: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Deliverables.Status != deliverableIncomplete || len(result.Deliverables.Files) != 1 {
		t.Fatalf("result deliverables = %#v", result.Deliverables)
	}
	file := result.Deliverables.Files[0]
	if file.DeliveryStatus != "failed" || file.DeliveryPath != "" ||
		!strings.Contains(file.Verification, "bytes-verified") || !strings.Contains(file.Verification, "failed") ||
		file.Status == deliverableCollected {
		t.Fatalf("deliverable summary confused verified bytes with saved delivery: %#v", file)
	}
	output := result.Tasks[0].Outputs[0]
	if output.SHA256 == "" || output.DeliveryStatus != "failed" || output.DeliveryPath != "" {
		t.Fatalf("output = %#v", output)
	}
}

func TestWorkflowRecoveryDeliveryWriteFailureReportedWithoutResubmit(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "write")
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/recover-delivery-fail"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: recover-delivery-fail
root: /pubdata/project/recover-delivery-fail
steps:
  - id: write
    program: write.sas
    outputs:
      - name: report
        path: tfl/report.pdf
        deliver: local
`)
	artifactDir := filepath.Join(t.TempDir(), "run")
	server, state := newPlanMock(t, planMockOptions{OnJob: makeWorkflowOutputWriter(localRoot, serverRoot)})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("workflow run error = %v; stdout=%s", err, stdout)
	}
	_, submissionsBefore, _ := state.count()
	// Force the local delivery write to fail during recovery by recording an
	// escaping relative delivery path while leaving the recovery directory new.
	recordPath := filepath.Join(artifactDir, "run-record.json")
	record := readRunRecordFile(t, recordPath)
	for index := range record.Outputs {
		record.Outputs[index].DeliveryPath = "../escape.pdf"
	}
	for ti := range record.Tasks {
		for oi := range record.Tasks[ti].Outputs {
			record.Tasks[ti].Outputs[oi].DeliveryPath = "../escape.pdf"
		}
	}
	writeRunRecordFile(t, recordPath, record)
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err = executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--mount", "root="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("recovery delivery write failure reported success: %s", stdout)
	}
	var recovered recoverResult
	if err := json.Unmarshal([]byte(stdout), &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.OK || recovered.RecoveryStatus != recoverOutcomeIncomplete ||
		recovered.Deliverables.Status != deliverableIncomplete {
		t.Fatalf("recovery = %#v", recovered)
	}
	output := recovered.Tasks[0].Outputs[0]
	if output.DeliveryStatus != "failed" || output.DeliveryPath != "" {
		t.Fatalf("recovery output = %#v", output)
	}
	if !strings.Contains(output.Verification, "failed") || output.Status == deliverableCollected {
		t.Fatalf("recovery delivery failure not distinguished: %#v", output)
	}
	_, submissionsAfter, _ := state.count()
	if len(submissionsAfter) != len(submissionsBefore) {
		t.Fatalf("recovery submitted jobs: before=%v after=%v", submissionsBefore, submissionsAfter)
	}
}

func TestWorkflowDirectoryPreparationChecksWritabilityAndResetsOption(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "write")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: dir-prep-probe
root: /pubdata/project/probe
steps:
  - id: write
    program: write.sas
    outputs:
      - name: report
        path: tfl/report.pdf
        verify: reference
`)
	server, _ := newPlanMock(t, planMockOptions{LogOverride: func(task, code string) (string, bool) {
		if task != "write" {
			return "", false
		}
		for _, want := range []string{
			"options dlcreatedir;", "options nodlcreatedir;",
			"libname _vcli '/pubdata/project/probe/tfl';",
			"%let _vcli_rc_0 = %sysfunc(libref(_vcli));",
			"fileexist('/pubdata/project/probe/tfl')",
			".viya_cli_probe_", "put 'viya-cli directory write probe';",
			"fdelete(", "%symdel ",
		} {
			if !strings.Contains(code, want) {
				t.Errorf("directory preparation missing %q:\n%s", want, code)
			}
		}
		return "NOTE: synthetic completed\nVIYA_CLI_FILEEXIST REPORT=1\n", true
	}})
	defer server.Close()
	if stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "run")); err != nil {
		t.Fatalf("directory prep probe workflow error = %v; stdout=%s", err, stdout)
	}
}

func TestWorkflowOutputDirectoryLockSerializesSharedOutputs(t *testing.T) {
	runner := &planRunner{
		outputs: map[string]map[string]planResolvedOutput{
			"a": {"out": {Allocation: "run", StorageRoot: "/root", ServerPath: "/root/tfl/run-1/a.pdf"}},
			"b": {"out": {Allocation: "run", StorageRoot: "/root", ServerPath: "/root/tfl/run-1/b.pdf"}},
			"c": {"out": {Allocation: "run", StorageRoot: "/root", ServerPath: "/root/work/run-1/c.csv"}},
		},
		outputLocks: map[string]*sync.Mutex{},
	}
	releaseA := runner.lockTaskOutputDirectories(plan.Task{ID: "a"})
	releasedA := false
	defer func() {
		if !releasedA {
			releaseA()
		}
	}()
	acquired := make(chan struct{})
	go func() {
		releaseB := runner.lockTaskOutputDirectories(plan.Task{ID: "b"})
		releaseB()
		close(acquired)
	}()
	select {
	case <-acquired:
		t.Fatal("steps sharing a CLI-managed output directory acquired the directory lock concurrently")
	case <-time.After(100 * time.Millisecond):
	}
	releaseC := runner.lockTaskOutputDirectories(plan.Task{ID: "c"})
	releaseC()
	releaseA()
	releasedA = true
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("waiting step did not acquire the output directory lock after release")
	}
}
