package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillsInstallIncludesReferencesAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	stdout, _, err := executeCLI("skills", "install", "--dir", dir)
	if err != nil {
		t.Fatalf("install error = %v; stdout=%s", err, stdout)
	}
	skill := filepath.Join(dir, "clinical-stats", "SKILL.md")
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("SKILL.md missing: %v", err)
	}
	for _, relative := range []string{"references/commands.md", "references/auth.md", "references/safety.md", "references/dashboard.md"} {
		if _, err := os.Stat(filepath.Join(dir, "clinical-stats", relative)); err != nil {
			t.Fatalf("reference %s missing: %v", relative, err)
		}
	}
	stdout, _, err = executeCLI("skills", "install", "--dir", dir)
	if err != nil {
		t.Fatalf("idempotent reinstall error = %v; stdout=%s", err, stdout)
	}
}

func TestSkillsInstallPreservesModifiedFilesUntilForced(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := executeCLI("skills", "install", "--dir", dir); err != nil {
		t.Fatalf("install error = %v", err)
	}
	skill := filepath.Join(dir, "clinical-stats", "SKILL.md")
	if err := os.WriteFile(skill, []byte("locally modified\n"), 0o600); err != nil {
		t.Fatalf("modify skill: %v", err)
	}
	stdout, _, err := executeCLI("skills", "install", "--dir", dir)
	if err == nil {
		t.Fatalf("reinstall error = nil, want conflict; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "modified file") && !strings.Contains(err.Error(), "modified file") {
		t.Fatalf("install did not report a conflict: stdout=%s err=%v", stdout, err)
	}
	content, _ := os.ReadFile(skill)
	if string(content) != "locally modified\n" {
		t.Fatalf("conflict overwrote local file: %q", content)
	}
	if _, _, err := executeCLI("skills", "install", "--dir", dir, "--force"); err != nil {
		t.Fatalf("forced reinstall error = %v", err)
	}
	content, _ = os.ReadFile(skill)
	if !strings.Contains(string(content), "Clinical Statistics with viya-cli") {
		t.Fatalf("forced reinstall did not restore the embedded skill")
	}
}

func TestSkillsInstallProjectLayoutMatchesOpenCodeDiscovery(t *testing.T) {
	project := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(old) }()

	if _, _, err := executeCLI("skills", "install", "--project"); err != nil {
		t.Fatalf("project install error = %v", err)
	}
	skill := filepath.Join(project, ".opencode", "skills", "clinical-stats", "SKILL.md")
	content, err := os.ReadFile(skill)
	if err != nil {
		t.Fatalf("OpenCode project skill missing at %s: %v", skill, err)
	}
	if !strings.HasPrefix(string(content), "---\nname: clinical-stats") {
		t.Fatalf("skill frontmatter = %q", string(content[:80]))
	}
}

func TestVersionCommandAndFlag(t *testing.T) {
	stdout, _, err := executeCLI("version", "-o", "json")
	if err != nil {
		t.Fatalf("version error = %v", err)
	}
	if !strings.Contains(stdout, `"version"`) || !strings.Contains(stdout, `"platform"`) {
		t.Fatalf("stdout = %s, want version JSON", stdout)
	}
	stdout, _, err = executeCLI("--version")
	if err != nil {
		t.Fatalf("--version error = %v", err)
	}
	if !strings.Contains(stdout, "viya-cli") {
		t.Fatalf("--version stdout = %q", stdout)
	}
}
