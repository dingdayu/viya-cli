package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowLocalDeliveryWriteFailureIsAccurate(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "write")
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/deliver"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: delivery-failure
root: /pubdata/project/deliver
steps:
  - id: write
    program: write.sas
    outputs:
      - name: report
        path: tfl/report.pdf
        deliver: local
`)
	artifactDir := filepath.Join(t.TempDir(), "delivery-run")
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) {
		makeWorkflowOutputWriter(localRoot, serverRoot)(task, code, session)
		// Block the local delivery directory after the artifact directory is
		// prepared but before verified bytes are written.
		_ = os.WriteFile(filepath.Join(artifactDir, "deliverables"), []byte("blocked"), 0o600)
	}})
	defer server.Close()
	stdout, _, err := executeCLI("workflow", "run", "--file", workflowPath, "-o", "json",
		"--mount", "root="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("local delivery write failure unexpectedly succeeded: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || len(result.Tasks) != 1 || len(result.Tasks[0].Outputs) != 1 {
		t.Fatalf("result = %#v", result)
	}
	task := result.Tasks[0]
	output := task.Outputs[0]
	if task.Status != statusFailed || task.ErrorCode != "plan.delivery_failed" ||
		output.Status != deliverableUnreadable || output.DeliveryStatus != "failed" || output.Error == "" {
		t.Fatalf("task/output = %#v / %#v", task, output)
	}
}

func TestPlanLocalMountVerifyOnlyIsVerifiedWithoutDeliveryCopy(t *testing.T) {
	dir := t.TempDir()
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/verify"
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: a;\n")
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: verify-only
storage:
  - name: shared
    serverRoot: /pubdata/project/verify
`)
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: verify-only
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    outputs:
      - name: report
        storage: shared
        path: tfl/report.pdf
        verify: bytes
`)
	artifactDir := filepath.Join(t.TempDir(), "verify-run")
	server, _ := newPlanMock(t, planMockOptions{OnJob: makeWorkflowOutputWriter(localRoot, serverRoot)})
	defer server.Close()
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--mount", "shared="+localRoot,
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	output := result.Tasks[0].Outputs[0]
	if output.Status != planDeliverableVerified || output.DeliveryStatus != "" || output.DeliveryPath != "" ||
		output.SourceSessionID == "" || output.SourceJobID == "" {
		t.Fatalf("verify-only output = %#v", output)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "deliverables")); !os.IsNotExist(err) {
		t.Fatalf("verify-only run created a local delivery directory: %v", err)
	}
}

func TestWorkflowRecoveryLocalDeliveryAndChangedHashPreservesObservations(t *testing.T) {
	dir := t.TempDir()
	writeWorkflowPrograms(t, dir, "write")
	localRoot := t.TempDir()
	serverRoot := "/pubdata/project/recover"
	workflowPath := filepath.Join(dir, "workflow.yaml")
	writeFileForTest(t, workflowPath, `kind: sas-workflow
version: 1
name: recover-delivery
root: /pubdata/project/recover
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
	var runResult planRunResult
	if err := json.Unmarshal([]byte(stdout), &runResult); err != nil {
		t.Fatal(err)
	}
	originalSHA := runResult.Tasks[0].Outputs[0].SHA256
	_, submissionsBefore, _ := state.count()

	// Same-machine recovery re-reads the original path/resource without a POST
	// and writes a local delivery copy exclusively into the new artifact dir.
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	stdout, _, err = executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--mount", "root="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("recovery error = %v; stdout=%s", err, stdout)
	}
	var recovered recoverResult
	if err := json.Unmarshal([]byte(stdout), &recovered); err != nil {
		t.Fatal(err)
	}
	if !recovered.OK || recovered.Kind != "sas-workflow" || len(recovered.Tasks) != 1 || len(recovered.Tasks[0].Outputs) != 1 {
		t.Fatalf("recovery = %#v", recovered)
	}
	recoveredOut := recovered.Tasks[0].Outputs[0]
	if recoveredOut.Status != planDeliverableVerified || recoveredOut.DeliveryStatus != "saved" ||
		recoveredOut.DeliveryPath == "" || recoveredOut.DeliveryPath != recoveredOut.RecoveredPath ||
		recoveredOut.SHA256 != originalSHA || recoveredOut.SourceJobID == "" || recoveredOut.SourceSessionID == "" {
		t.Fatalf("recovered output = %#v", recoveredOut)
	}
	content, err := os.ReadFile(filepath.Join(recoveryDir, filepath.FromSlash(recoveredOut.DeliveryPath)))
	if err != nil || len(content) == 0 {
		t.Fatalf("recovered delivery file: %v", err)
	}

	// Change the NAS bytes; recovery keeps both observations and refuses to
	// attribute the new bytes to the original job or save them as delivery.
	var changedPath string
	_ = filepath.Walk(localRoot, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, ".pdf") {
			changedPath = path
		}
		return nil
	})
	if changedPath == "" {
		t.Fatalf("could not find run output PDF under %s", localRoot)
	}
	newBytes := []byte("%PDF-1.4\n% changed\nstartxref\n0\n%%EOF\n")
	if err := os.WriteFile(changedPath, newBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	newSHA := sha256HexBytes(newBytes)
	recoveryDir2 := filepath.Join(t.TempDir(), "recovery2")
	stdout, _, err = executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir2,
		"--mount", "root="+localRoot, "--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err == nil {
		t.Fatalf("changed-byte recovery reported success: %s", stdout)
	}
	var changed recoverResult
	if err := json.Unmarshal([]byte(stdout), &changed); err != nil {
		t.Fatal(err)
	}
	changedOut := changed.Tasks[0].Outputs[0]
	if changedOut.Status != deliverableChanged || changedOut.HashCheck != "mismatch" ||
		changedOut.OriginalSHA256 != originalSHA || changedOut.SHA256 != originalSHA ||
		changedOut.ObservedSHA256 != newSHA || changedOut.DeliveryStatus == "saved" ||
		!strings.Contains(changedOut.Error, "changed") {
		t.Fatalf("changed output = %#v", changedOut)
	}
	_, submissionsAfter, _ := state.count()
	if len(submissionsAfter) != len(submissionsBefore) {
		t.Fatalf("recovery submitted jobs: before=%v after=%v", submissionsBefore, submissionsAfter)
	}
}
