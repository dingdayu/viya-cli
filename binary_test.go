package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildCLIBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	name := "viya-cli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", binary, ".")
	cmd.Dir = "."
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed: %v\n%s", err, output)
	}
	return binary
}

func runBinary(t *testing.T, binary string, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), env...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return out.String(), errOut.String(), exitErr.ExitCode()
		}
		t.Fatalf("run binary: %v", err)
	}
	return out.String(), errOut.String(), 0
}

func decodeSingleJSON(t *testing.T, stdout string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(stdout))
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON: %v; stdout=%s", err, stdout)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("stdout contains more than one JSON result: %v; stdout=%s", err, stdout)
	}
	return value
}

func TestBinaryExitCodesAndSingleJSONResult(t *testing.T) {
	binary := buildCLIBinary(t)
	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"VIYA_BASE_URL=",
		"VIYA_ACCESS_TOKEN=",
		"VIYA_CLIENT_SECRET=",
		"VIYA_USERNAME=",
		"VIYA_PASSWORD=",
		"SAS_CLI_PROFILE=",
		"VIYA_PROFILE=",
		"SAS_PROFILE=",
	}

	stdout, _, code := runBinary(t, binary, env, "--version")
	if code != 0 || !strings.Contains(stdout, "viya-cli") {
		t.Fatalf("--version code=%d stdout=%q", code, stdout)
	}

	stdout, stderr, code := runBinary(t, binary, env, "run", "--code", "data _null_; run;", "-o", "json")
	if code != 3 {
		t.Fatalf("missing-auth run exit code = %d, want 3; stdout=%s stderr=%s", code, stdout, stderr)
	}
	result := decodeSingleJSON(t, stdout)
	if result["ok"] != false || result["errorCode"] != "auth.failed" {
		t.Fatalf("result = %#v, want auth.failed", result)
	}
	if strings.Contains(stdout, "\n{") {
		t.Fatalf("stdout contains multiple JSON documents: %s", stdout)
	}

	stdout, _, code = runBinary(t, binary, env, "run", "-o", "json")
	if code != 2 {
		t.Fatalf("usage run exit code = %d, want 2; stdout=%s", code, stdout)
	}
	result = decodeSingleJSON(t, stdout)
	if result["ok"] != false || result["errorCode"] != "usage.invalid_input" {
		t.Fatalf("result = %#v, want usage.invalid_input", result)
	}
}

func TestBinarySkillsInstallAndConflict(t *testing.T) {
	binary := buildCLIBinary(t)
	target := t.TempDir()
	env := []string{"HOME=" + t.TempDir()}

	stdout, stderr, code := runBinary(t, binary, env, "skills", "install", "--dir", target)
	if code != 0 {
		t.Fatalf("skills install exit code = %d, stdout=%s stderr=%s", code, stdout, stderr)
	}
	skill := filepath.Join(target, "clinical-stats", "SKILL.md")
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("installed skill missing: %v", err)
	}
	if err := os.WriteFile(skill, []byte("locally modified\n"), 0o600); err != nil {
		t.Fatalf("modify skill: %v", err)
	}
	_, stderr, code = runBinary(t, binary, env, "skills", "install", "--dir", target)
	if code == 0 || !strings.Contains(stderr, "modified file") {
		t.Fatalf("conflicting reinstall code=%d stderr=%s, want refusal", code, stderr)
	}
}
