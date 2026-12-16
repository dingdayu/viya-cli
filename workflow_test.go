package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

var outputPathMacroPattern = regexp.MustCompile(`%let VIYA_OUTPUT_PATH_([A-Z0-9_]+)=%nrstr\(([^;]+)\);`)

func makeWorkflowOutputWriter(localRoot, serverRoot string) func(task, code, session string) {
	return func(task, code, session string) {
		matches := outputPathMacroPattern.FindAllStringSubmatch(code, -1)
		for _, match := range matches {
			serverPath := strings.TrimSpace(match[2])
			if !strings.HasPrefix(serverPath, serverRoot+"/") {
				continue
			}
			rel := strings.TrimPrefix(serverPath, serverRoot+"/")
			target := filepath.Join(localRoot, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				panic(err)
			}
			var content []byte
			switch strings.ToLower(filepath.Ext(serverPath)) {
			case ".pdf":
				content = []byte("%PDF-1.4\nstartxref\n0\n%%EOF\n")
			case ".rtf":
				content = []byte(`{\rtf1\ansi synthetic}`)
			default:
				content = []byte("subject,value\n01,1\n")
			}
			if err := os.WriteFile(target, content, 0o600); err != nil {
				panic(err)
			}
		}
	}
}

func (s *planMockState) codeForTask(task string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, code := range s.jobCode {
		if s.jobTask[id] == task {
			return code
		}
	}
	return ""
}

func writeWorkflowPrograms(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		writeFileForTest(t, filepath.Join(dir, name+".sas"), "%put NOTE: "+name+";\n")
	}
}

func TestWorkflowSingleFileSerialFanoutJoinAndLocalDelivery(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "prepare", "listing", "qc")
	localRoot := t.TempDir()
	writeFileForTest(t, filepath.Join(localRoot, "raw", "ae.csv"), "subject,value\n01,1\n")
	serverRoot := "/pubdata/project/wf-demo"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `# yaml-language-server: $schema=../workflow.schema.json
kind: sas-workflow
version: 1
name: wf-demo
study:
  protocol: SYN-001
  sapVersion: "1.0"
  tflVersion: "1.0"
  denominatorSource: raw/ae.csv
root: /pubdata/project/wf-demo
maxParallel: 2
defaults:
  qc: errors
inputs:
  - name: raw_ae
    path: raw/ae.csv
    snapshot: "2026-01-01"
    format: csv
steps:
  - id: prepare
    name: Prepare analysis and table
    program: prepare.sas
    outputs:
      - name: analysis
        path: work/analysis.csv
        role: intermediate
      - name: table
        path: tfl/table.pdf
        deliver: local
  - id: listing
    program: listing.sas
    inputs:
      - name: analysis
        from: prepare.analysis
    outputs:
      - name: listing
        path: tfl/listing.rtf
        deliver: local
  - id: qc
    program: qc.sas
    depends: [listing]
    inputs:
      - name: analysis
        from: prepare.analysis
    outputs:
      - name: qc
        path: tfl/qc.csv
acceptance:
  required:
    - prepare.table
    - listing.listing
    - qc.qc
`)
	server, state := newPlanMock(t, planMockOptions{OnJob: makeWorkflowOutputWriter(localRoot, serverRoot)})
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "workflow-run")
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("workflow run error = %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "workflowRun", stdout)
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode result: %v; stdout=%s", err, stdout)
	}
	if !result.OK || result.Kind != "sas-workflow" || result.Status != statusSucceeded {
		t.Fatalf("result = %#v", result)
	}
	if result.Workflow == nil || result.Workflow.Root != serverRoot || result.Workflow.Study == nil ||
		result.Workflow.Study.Protocol != "SYN-001" || len(result.Workflow.Inputs) != 1 ||
		result.Workflow.Inputs[0].ServerPath != serverRoot+"/raw/ae.csv" {
		t.Fatalf("workflow summary = %#v", result.Workflow)
	}
	if len(result.Tasks) != 3 {
		t.Fatalf("tasks = %#v", result.Tasks)
	}
	if result.Deliverables.Status != deliverableCollected || result.Deliverables.Expected != 3 || result.Deliverables.Collected != 3 {
		t.Fatalf("deliverables = %#v", result.Deliverables)
	}
	// prepare.table and listing.listing were delivered locally; qc.qc was
	// verify-only and must not be reported as a local delivery.
	delivered := 0
	for _, task := range result.Tasks {
		for _, output := range task.Outputs {
			if output.Deliver == "local" {
				delivered++
				if output.Status != planDeliverableVerified || output.DeliveryStatus != "saved" || output.DeliveryPath == "" ||
					output.SourceJobID == "" || output.SourceSessionID == "" || output.Bytes == 0 || output.SHA256 == "" {
					t.Fatalf("local delivery output = %#v", output)
				}
				content, readErr := os.ReadFile(filepath.Join(artifactDir, filepath.FromSlash(output.DeliveryPath)))
				if readErr != nil || len(content) == 0 {
					t.Fatalf("delivery file %s: len=%d err=%v", output.DeliveryPath, len(content), readErr)
				}
			} else if output.Status == planDeliverableVerified && output.DeliveryStatus != "" {
				t.Fatalf("verify-only output reported delivery status: %#v", output)
			}
		}
	}
	if delivered != 2 {
		t.Fatalf("delivered outputs = %d, want 2", delivered)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "workflow.yaml")); err != nil {
		t.Fatalf("workflow copy missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "project.yaml")); !os.IsNotExist(err) {
		t.Fatalf("single-file workflow must not synthesize project.yaml: %v", err)
	}
	// status bindings for upstream conditions and global snapshot input
	// are SAS-side values, never local paths.
	qcCode := state.codeForTask("qc")
	if !strings.Contains(qcCode, "VIYA_STEP_PREPARE_EXECUTION=%nrstr(succeeded)") ||
		!strings.Contains(qcCode, "VIYA_STEP_PREPARE_GATE=%nrstr(passed)") ||
		!strings.Contains(qcCode, "VIYA_STEP_PREPARE_ARTIFACTS=%nrstr(satisfied)") ||
		!strings.Contains(qcCode, "VIYA_STEP_LISTING_EXECUTION=%nrstr(succeeded)") ||
		!strings.Contains(qcCode, "VIYA_INPUT_RAW_AE=%nrstr("+serverRoot+"/raw/ae.csv)") {
		t.Fatalf("qc program missing workflow bindings or status values:\n%s", qcCode)
	}
	for _, task := range result.Tasks {
		if strings.Contains(state.codeForTask(task.ID), localRoot) {
			t.Fatalf("task %s contains local client path:\n%s", task.ID, state.codeForTask(task.ID))
		}
	}
}

func TestWorkflowDiagnosticBranchAndConditionStatusBindings(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "prepare", "diagnose", "after", "independent")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: diagnostic
root: /pubdata/project/diag
steps:
  - id: prepare
    program: prepare.sas
    outputs:
      - name: data
        path: work/data.csv
        verify: reference
  - id: diagnose
    program: diagnose.sas
    depends: [prepare.Failed]
  - id: after
    program: after.sas
    depends: [prepare]
  - id: independent
    program: independent.sas
`)
	server, state := newPlanMock(t, planMockOptions{FailTask: func(task string) bool { return task == "prepare" }})
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "diag-run")
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("workflow run unexpectedly succeeded: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode result: %v; stdout=%s", err, stdout)
	}
	if result.OK || result.Status != statusFailed {
		t.Fatalf("result = %#v", result)
	}
	byID := map[string]planTaskResult{}
	for _, task := range result.Tasks {
		byID[task.ID] = task
	}
	if byID["prepare"].Status != statusFailed || byID["prepare"].ErrorCode == "" {
		t.Fatalf("prepare = %#v", byID["prepare"])
	}
	if byID["diagnose"].Status != statusSucceeded || byID["diagnose"].ErrorCode != "" {
		t.Fatalf("diagnose = %#v", byID["diagnose"])
	}
	if byID["independent"].Status != statusSucceeded {
		t.Fatalf("independent = %#v", byID["independent"])
	}
	after := byID["after"]
	if after.Status != statusBlocked || after.ErrorCode != "workflow.condition_unmet" || len(after.BlockedBy) == 0 {
		t.Fatalf("after = %#v", after)
	}
	diagnoseCode := state.codeForTask("diagnose")
	if !strings.Contains(diagnoseCode, "VIYA_STEP_PREPARE_EXECUTION=%nrstr(succeeded)") ||
		!strings.Contains(diagnoseCode, "VIYA_STEP_PREPARE_GATE=%nrstr(failed)") ||
		!strings.Contains(diagnoseCode, "VIYA_STEP_PREPARE_ARTIFACTS=%nrstr(incomplete)") {
		t.Fatalf("diagnostic program missing upstream status bindings:\n%s", diagnoseCode)
	}
	_, submissions, _ := state.count()
	joined := strings.Join(submissions, ",")
	if strings.Contains(joined, "after") {
		t.Fatalf("blocked step was submitted: %v", submissions)
	}
	for _, want := range []string{"prepare", "diagnose", "independent"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected submission %s in %v", want, submissions)
		}
	}
	// Original failure remains visible even though diagnose and independent succeeded.
	if result.ErrorCode != "plan.task_failed" {
		t.Fatalf("result error = %#v", result)
	}
}

func TestWorkflowSharedSessionClearsStaleStatusBindings(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "first", "second", "third")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: shared-bindings
root: /pubdata/project/shared
steps:
  - id: first
    program: first.sas
    session: shared-group
    outputs:
      - name: data
        path: work/data.csv
        verify: reference
  - id: second
    program: second.sas
    depends: [first]
    session: shared-group
  - id: third
    program: third.sas
    depends: [second]
    session: shared-group
`)
	server, state := newPlanMock(t, planMockOptions{ProbeValue: func(task, key string) int { return 1 }})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "shared-run"))
	if err != nil {
		t.Fatalf("workflow run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	byID := map[string]planTaskResult{}
	for _, task := range result.Tasks {
		byID[task.ID] = task
	}
	secondCode := state.codeForTask("second")
	if !strings.Contains(secondCode, "VIYA_STEP_FIRST_EXECUTION=%nrstr(succeeded)") ||
		!strings.Contains(secondCode, "VIYA_STEP_FIRST_GATE=%nrstr(passed)") ||
		!strings.Contains(secondCode, "VIYA_STEP_FIRST_ARTIFACTS=%nrstr(satisfied)") {
		t.Fatalf("second bindings missing:\n%s", secondCode)
	}
	thirdCode := state.codeForTask("third")
	if !strings.Contains(thirdCode, "%let VIYA_STEP_FIRST_EXECUTION=;") ||
		!strings.Contains(thirdCode, "%let VIYA_STEP_FIRST_GATE=;") ||
		!strings.Contains(thirdCode, "%let VIYA_STEP_SECOND_EXECUTION=%nrstr(succeeded)") {
		t.Fatalf("third did not reset stale shared-session bindings:\n%s", thirdCode)
	}
	_ = byID
	_, submissions, _ := state.count()
	if strings.Join(submissions, ",") != "first,second,third" {
		t.Fatalf("submissions = %v", submissions)
	}
}

func TestWorkflowTargetSelectionAndPreflightZeroRequests(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "prepare", "qc", "independent")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: target-select
root: /pubdata/project/target
steps:
  - id: prepare
    program: prepare.sas
  - id: qc
    program: qc.sas
    depends: [prepare]
  - id: independent
    program: independent.sas
`)
	combined := t.TempDir()
	outputs := filepath.Join(combined, "out")
	helper := makeWorkflowOutputWriter(combined, "/pubdata/project/target")
	server, state := newPlanMock(t, planMockOptions{OnJob: helper})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "check", "--file", workflowPath, "--target", "qc", "-o", "json")
	if err != nil {
		t.Fatalf("check target error = %v; stdout=%s", err, stdout)
	}
	validateResultJSON(t, loadResultSchema(t), "workflowCheck", stdout)
	var check planCheckResult
	if err := json.Unmarshal([]byte(stdout), &check); err != nil {
		t.Fatal(err)
	}
	if !check.OK || check.Kind != "sas-workflow" || check.Workflow == nil || check.Workflow.Target != "qc" ||
		strings.Join(check.Workflow.Selected, ",") != "prepare,qc" || len(check.Tasks) != 2 {
		t.Fatalf("check = %#v", check)
	}
	// Invalid target is a preflight error with zero remote requests.
	stdout, _, err = executeCLI("workflow", "run", "--file", workflowPath, "--target", "missing", "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "bad"))
	if err == nil {
		t.Fatalf("invalid target unexpectedly succeeded: %s", stdout)
	}
	requests, submissions, _ := state.count()
	if requests != 0 || len(submissions) != 0 {
		t.Fatalf("invalid target made requests=%d submissions=%v", requests, submissions)
	}
	_ = outputs
}

func TestWorkflowRejectsInvalidSchemaDependenciesAndOldFormat(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "a")
	cases := []struct {
		name string
		body string
		want string
	}{
		{"old-compute-plan", "kind: compute-plan\nversion: 1\nname: old\ntasks: []\n", "unsupported workflow kind"},
		{"old-shape", "version: 1\nname: old\nsteps:\n  - file: a.sas\n", "parse workflow"},
		{"id-dot", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /pubdata/demo\nsteps:\n  - id: pre.pare\n    program: a.sas\n", "no dots or separators"},
		{"unknown-dep", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /pubdata/demo\nsteps:\n  - id: a\n    program: a.sas\n    depends: [missing]\n", "unknown step"},
		{"bad-condition", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /pubdata/demo\nsteps:\n  - id: a\n    program: a.sas\n  - id: b\n    program: a.sas\n    depends: [a.Sometimes]\n", "unsupported condition"},
		{"unknown-from", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /pubdata/demo\nsteps:\n  - id: a\n    program: a.sas\n    inputs:\n      - name: x\n        from: missing.out\n", "unknown step"},
		{"fixed-deliver", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /pubdata/demo\nsteps:\n  - id: a\n    program: a.sas\n    outputs:\n      - name: out\n        path: out/a.pdf\n        allocation: fixed\n        deliver: local\n", "deliver: local requires"},
		{"unknown-target", "kind: sas-workflow\nversion: 1\nname: bad\nroot: /pubdata/demo\nsteps:\n  - id: a\n    program: a.sas\n", "unknown workflow target"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".yaml")
			writeFileForTest(t, path, tc.body)
			args := []string{"workflow", "check", "--file", path, "-o", "json"}
			if tc.name == "unknown-target" {
				args = append(args, "--target", "missing")
			}
			stdout, _, err := executeCLI(args...)
			if err == nil {
				t.Fatalf("check accepted invalid workflow: %s", stdout)
			}
			if !strings.Contains(stdout, tc.want) {
				t.Fatalf("stdout missing %q:\n%s", tc.want, stdout)
			}
		})
	}
}

func TestWorkflowHelpDoesNotMentionOfficialOrchestrators(t *testing.T) {
	stdout, _, err := executeCLI("workflow", "--help")
	if err != nil {
		t.Fatalf("workflow --help error = %v", err)
	}
	for _, forbidden := range []string{"Job Flow", "Studio Flow", "Argo"} {
		if strings.Contains(stdout, forbidden) {
			t.Fatalf("workflow help mentions %q:\n%s", forbidden, stdout)
		}
	}
	for _, want := range []string{"workflow check", "workflow run", "--file"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("workflow help missing %q:\n%s", want, stdout)
		}
	}
}

func TestWorkflowRunDirectoryPreparationCodeAndFailure(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "write")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: dir-prep
root: /pubdata/project/dir
steps:
  - id: write
    program: write.sas
    outputs:
      - name: report
        path: tfl/nested/report.pdf
        verify: reference
      - name: external
        path: external/report.pdf
        allocation: fixed
        verify: reference
`)
	server, _ := newPlanMock(t, planMockOptions{LogOverride: func(task, code string) (string, bool) {
		if task != "write" {
			return "", false
		}
		if !strings.Contains(code, "options dlcreatedir;") ||
			!strings.Contains(code, "libname _vcli '/pubdata/project/dir/tfl';") ||
			!strings.Contains(code, "libname _vcli '/pubdata/project/dir/tfl/nested';") ||
			!strings.Contains(code, "fileexist('/pubdata/project/dir/tfl/nested')") {
			t.Errorf("directory preparation code missing expected statements:\n%s", code)
		}
		if strings.Contains(code, "libname _vcli '/pubdata/project/dir/external") ||
			strings.Contains(code, "fileexist('/pubdata/project/dir/external") {
			t.Errorf("fixed allocation path was prepared or rewritten:\n%s", code)
		}
		return "ERROR: VIYA_CLI_DIR_PREPARE_FAILED path=/pubdata/project/dir/tfl/nested\n", true
	}})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "dir-run"))
	if err == nil {
		t.Fatalf("directory prep failure unexpectedly succeeded: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Tasks) != 1 || result.Tasks[0].ErrorCode != "plan.directory_prepare_failed" ||
		!strings.Contains(result.Tasks[0].Error, "/pubdata/project/dir/tfl/nested") {
		t.Fatalf("task result = %#v", result.Tasks)
	}
}

func TestWorkflowMissingRequiredArtifactBlocksConsumerAndIndependentContinues(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "prepare", "consumer", "independent")
	localRoot := t.TempDir() // intentionally empty: simulated SAS writes nothing
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: missing-input
root: /pubdata/project/missing
steps:
  - id: prepare
    program: prepare.sas
    outputs:
      - name: analysis
        path: work/analysis.csv
        role: intermediate
        verify: reference
  - id: consumer
    program: consumer.sas
    inputs:
      - name: analysis
        from: prepare.analysis
  - id: independent
    program: independent.sas
`)
	server, state := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "missing-run"))
	if err == nil {
		t.Fatalf("missing artifact workflow unexpectedly succeeded: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	byID := map[string]planTaskResult{}
	for _, task := range result.Tasks {
		byID[task.ID] = task
	}
	if byID["prepare"].Status != statusFailed || byID["prepare"].ErrorCode != "plan.artifact_missing" {
		t.Fatalf("prepare = %#v", byID["prepare"])
	}
	consumer := byID["consumer"]
	if consumer.Status != statusBlocked || consumer.ErrorCode != "workflow.input_missing" || len(consumer.BlockedInputs) == 0 {
		t.Fatalf("consumer = %#v", consumer)
	}
	if byID["independent"].Status != statusSucceeded {
		t.Fatalf("independent = %#v", byID["independent"])
	}
	if result.OK || result.Status != statusFailed {
		t.Fatalf("result = %#v", result)
	}
	_, submissions, _ := state.count()
	seen := map[string]bool{}
	for _, submitted := range submissions {
		seen[submitted] = true
		if submitted == "consumer" {
			t.Fatalf("blocked consumer was submitted: %v", submissions)
		}
	}
	if !seen["prepare"] || !seen["independent"] {
		t.Fatalf("submissions = %v, want prepare and independent", submissions)
	}
}

func TestWorkflowExampleChecksOfflineAndShowsConditions(t *testing.T) {
	examplesRoot, err := filepath.Abs("examples")
	if err != nil {
		t.Fatal(err)
	}
	stdout, _, err := executeCLI("workflow", "check", "--file", "examples/workflow.yaml", "-o", "json",
		"--mount", "root="+examplesRoot)
	if err != nil {
		t.Fatalf("example workflow check error = %v; stdout=%s", err, stdout)
	}
	var result planCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Kind != "sas-workflow" || result.Workflow == nil ||
		len(result.Workflow.Inputs) != 2 || len(result.Workflow.Acceptance) != 3 || len(result.Tasks) != 4 {
		t.Fatalf("example check = %#v", result)
	}
	for _, input := range result.Workflow.Inputs {
		if input.Status != "present" || !input.LocalMapped || !input.LocalExists {
			t.Fatalf("example input = %#v, want present on mounted synthetic fixtures", input)
		}
	}
	for _, task := range result.Tasks {
		if task.SuccessCondition == "" {
			t.Fatalf("task %s missing success condition", task.ID)
		}
		if task.ID == "qc" && (len(task.Conditions) != 2 || len(task.StatusBindings) != 6) {
			t.Fatalf("qc dependencies/bindings = %#v / %#v", task.Conditions, task.StatusBindings)
		}
	}
	textOut, _, err := executeCLI("workflow", "check", "--file", "examples/workflow.yaml",
		"--mount", "root="+examplesRoot)
	if err != nil {
		t.Fatalf("example text check error = %v", err)
	}
	for _, want := range []string{"workflow \"synthetic-single-file-delivery\"", "input snapshot raw_visits", "acceptance required:", "depends:", "success:"} {
		if !strings.Contains(textOut, want) {
			t.Fatalf("text check missing %q:\n%s", want, textOut)
		}
	}
}

func TestWorkflowWarningGateAllowsOrFailsByExplicitPolicy(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "warn")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: warning-gate
root: /pubdata/project/warn
steps:
  - id: warn
    program: warn.sas
`)
	server, _ := newPlanMock(t, planMockOptions{LogOverride: func(task, code string) (string, bool) {
		return "NOTE: synthetic\nWARNING: synthetic warning\n", true
	}})
	defer server.Close()
	// qc: errors records the warning without failing the log gate.
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "warn-errors"))
	if err != nil {
		t.Fatalf("qc errors warning run error = %v; stdout=%s", err, stdout)
	}
	var allowed planRunResult
	if err := json.Unmarshal([]byte(stdout), &allowed); err != nil {
		t.Fatal(err)
	}
	if !allowed.OK || allowed.Status != statusWarning || allowed.Tasks[0].QC.Status != qcPassed || allowed.Tasks[0].Status != statusWarning {
		t.Fatalf("warning under qc errors = %#v", allowed)
	}
	// qc: warnings makes the same warning a failed step and workflow.
	stdout, _, err = executeCLI("workflow", "run", "--file", workflowPath, "-o", "json", "--qc", "warnings",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "warn-warnings"))
	if err == nil {
		t.Fatalf("qc warnings warning run unexpectedly passed: %s", stdout)
	}
	var failed planRunResult
	if err := json.Unmarshal([]byte(stdout), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.OK || failed.QC.Status != qcFailed || failed.Tasks[0].QC.Status != qcFailed ||
		failed.Tasks[0].LogGateStatus != qcFailed || failed.Tasks[0].ErrorCode != "plan.task_failed" {
		t.Fatalf("warning under qc warnings = %#v", failed)
	}
	if failed.Tasks[0].Status == statusSucceeded {
		t.Fatalf("warning under qc warnings was reported succeeded: %#v", failed.Tasks[0])
	}
}

func TestWorkflowExecutionFailureAndSubmissionUnknownAreDistinguishable(t *testing.T) {
	t.Run("execution-failed-with-diagnostic-branch", func(t *testing.T) {
		dir := t.TempDir()
		writeWorkflowPrograms(t, dir, "prepare", "diagnose", "consumer")
		workflowPath := filepath.Join(dir, "workflow.yaml")
		writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: execution-failure
root: /pubdata/project/fail
steps:
  - id: prepare
    program: prepare.sas
  - id: diagnose
    program: diagnose.sas
    depends: [prepare.Failed]
  - id: consumer
    program: consumer.sas
    depends: [prepare]
`)
		server, state := newPlanMock(t, planMockOptions{StateTask: func(task string) string {
			if task == "prepare" {
				return "failed"
			}
			return "completed"
		}})
		defer server.Close()
		stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
			"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "exec-fail"))
		if err == nil {
			t.Fatalf("execution failure workflow unexpectedly passed: %s", stdout)
		}
		var result planRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		byID := map[string]planTaskResult{}
		for _, task := range result.Tasks {
			byID[task.ID] = task
		}
		if byID["prepare"].Status != statusFailed || byID["prepare"].ExecutionStatus != statusFailed ||
			byID["prepare"].ErrorCode != "plan.task_failed" {
			t.Fatalf("prepare = %#v", byID["prepare"])
		}
		if byID["diagnose"].Status != statusSucceeded || byID["consumer"].ErrorCode != "workflow.condition_unmet" {
			t.Fatalf("diagnose/consumer = %#v / %#v", byID["diagnose"], byID["consumer"])
		}
		diagnoseCode := state.codeForTask("diagnose")
		if !strings.Contains(diagnoseCode, "VIYA_STEP_PREPARE_EXECUTION=%nrstr(failed)") {
			t.Fatalf("diagnose missing execution binding:\n%s", diagnoseCode)
		}
		if result.OK || result.Status != statusFailed {
			t.Fatalf("result = %#v", result)
		}
	})
	t.Run("submission-unknown-no-retry", func(t *testing.T) {
		dir := t.TempDir()
		writeWorkflowPrograms(t, dir, "a")
		workflowPath := filepath.Join(dir, "workflow.yaml")
		writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: submission-unknown
root: /pubdata/project/unknown
steps:
  - id: a
    program: a.sas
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
				_, _ = fmt.Fprintf(w, `{"message":"temporary service failure"}`)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		defer server.Close()
		artifactDir := filepath.Join(t.TempDir(), "unknown-run")
		stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
			"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
		if err == nil {
			t.Fatalf("submission unknown workflow unexpectedly succeeded: %s", stdout)
		}
		var result planRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Tasks) != 1 || result.Tasks[0].Status != statusUnknown ||
			result.Tasks[0].SubmissionStatus != submissionUnknown ||
			result.Tasks[0].ErrorCode != "plan.submission_unknown" || result.SubmissionStatus != submissionUnknown {
			t.Fatalf("submission unknown result = %#v tasks=%#v", result, result.Tasks)
		}
		if jobPosts.Load() != 1 {
			t.Fatalf("job POST count = %d, want 1 (no retry)", jobPosts.Load())
		}
	})
}

func TestWorkflowMappedMissingInputSnapshotFailsPreflightWithZeroJobs(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "qc")
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: missing-snapshot
root: /pubdata/project/snapshot
inputs:
  - name: raw_visits
    path: raw/missing.csv
steps:
  - id: qc
    program: qc.sas
`)
	server, state := newPlanMock(t, planMockOptions{})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+t.TempDir(),
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "missing-snapshot"))
	if err == nil || !strings.Contains(stdout, "declared input snapshot raw_visits is missing") {
		t.Fatalf("missing snapshot run error = %v; stdout=%s", err, stdout)
	}
	requests, submissions, _ := state.count()
	if requests != 0 || len(submissions) != 0 {
		t.Fatalf("missing snapshot made requests=%d submissions=%v", requests, submissions)
	}
}
