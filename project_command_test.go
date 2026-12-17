package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSYSCCBitFlags(t *testing.T) {
	cases := map[int]string{
		0:  "",
		1:  "warning",
		2:  "warning",
		4:  "warning",
		5:  "warning",
		8:  "error",
		12: "error",
		16: "error",
	}
	for code, want := range cases {
		if got := sysccSeverity(code); got != want {
			t.Fatalf("sysccSeverity(%d) = %q, want %q", code, got, want)
		}
	}

	log := evidencePart{Status: evidenceComplete}
	gate := evaluateComputeGate("completed", nil, log, true, 4, qcPolicyErrors)
	if gate.Status != statusWarning || gate.QC.Status != qcPassed {
		t.Fatalf("SYSCC=4 gate = %#v, want warning status and passing QC", gate)
	}
	gate = evaluateComputeGate("completed", nil, log, true, 8, qcPolicyErrors)
	if gate.Status != statusFailed {
		t.Fatalf("SYSCC=8 gate = %#v, want failure", gate)
	}
}

func TestPrintLogAppearsOnFailure(t *testing.T) {
	var out bytes.Buffer
	result := runResult{
		OK:        false,
		Status:    statusFailed,
		ErrorCode: "qc.sas_error",
		Error:     "SAS log contains ERROR diagnostics",
		Log:       "NOTE: start\nERROR: synthetic bad option\nNOTE: stop\n",
		QC:        qcSummary{Policy: qcPolicyErrors, Status: qcFailed, Errors: 1},
	}
	if err := writeRunText(&out, result); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "ERROR: synthetic bad option") {
		t.Fatalf("failure text did not include the collected log:\n%s", text)
	}
	if !strings.Contains(text, "status: failed") {
		t.Fatalf("failure text lost the bounded summary:\n%s", text)
	}
}

func TestVACommandReplacesReports(t *testing.T) {
	stdout, _, err := executeCLI("va", "--help")
	if err != nil {
		t.Fatalf("va help error = %v", err)
	}
	if !strings.Contains(stdout, "SAS Visual Analytics reports") {
		t.Fatalf("va help does not name Visual Analytics reports:\n%s", stdout)
	}
	if !strings.Contains(stdout, "preview") || !strings.Contains(stdout, "plan") {
		t.Fatalf("va help lost preview/plan:\n%s", stdout)
	}
	if _, _, err := executeCLI("reports", "--help"); err == nil {
		t.Fatal("the old reports command is still registered")
	}
}

func TestProjectCheckOfflineAndMounts(t *testing.T) {
	stdout, _, err := executeCLI("project", "check", "--file", "examples/project.yaml", "-o", "json")
	if err != nil {
		t.Fatalf("project check error = %v; stdout=%s", err, stdout)
	}
	var result projectCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Name != "synthetic-cm000-00000" {
		t.Fatalf("result = %#v", result)
	}
	for _, storage := range result.Storage {
		if storage.Mapped {
			t.Fatalf("storage %s was mapped without --mount: %#v", storage.Name, storage)
		}
	}
	if !strings.Contains(result.Raw[0].ServerPath, "/pubdata/project/cm000/00000/demo/raw/") {
		t.Fatalf("raw reference was not resolved: %#v", result.Raw[0])
	}
	if result.Review.Independent != true {
		t.Fatalf("review = %#v", result.Review)
	}

	local := t.TempDir()
	mounted, _, err := executeCLI("project", "check", "--file", "examples/project.yaml", "-o", "json", "--mount", "shared="+local)
	if err != nil {
		t.Fatalf("mounted check error = %v; stdout=%s", err, mounted)
	}
	var mapped projectCheckResult
	if err := json.Unmarshal([]byte(mounted), &mapped); err != nil {
		t.Fatal(err)
	}
	if !mapped.Storage[0].Mapped || mapped.Storage[0].LocalRoot != filepath.Clean(local) {
		t.Fatalf("storage mapping = %#v, want %s", mapped.Storage[0], local)
	}
}

func TestProjectCheckRejectsMachineConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.yaml")
	content := `kind: clinical-project
version: 1
name: bad
storage:
  - name: shared
    serverRoot: /pubdata/project/x
mount: K:/project/x
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := executeCLI("project", "check", "--file", path, "-o", "json")
	if err == nil {
		t.Fatalf("machine config accepted: %s", stdout)
	}
	if !strings.Contains(stdout, "mount") {
		t.Fatalf("error does not name the rejected field: %s", stdout)
	}
}
