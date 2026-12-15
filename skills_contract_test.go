package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSkillsInstallIdenticalContentDoesNotRewriteFiles(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := executeCLI("skills", "install", "--dir", dir); err != nil {
		t.Fatalf("first install error = %v", err)
	}
	path := filepath.Join(dir, "clinical-stats", "SKILL.md")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat skill: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	stdout, _, err := executeCLI("skills", "install", "--dir", dir)
	if err != nil {
		t.Fatalf("second install error = %v; stdout=%s", err, stdout)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat skill after second install: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("identical reinstall rewrote SKILL.md: before=%s after=%s", before.ModTime(), after.ModTime())
	}
	if !strings.Contains(stdout, "no files changed") {
		t.Fatalf("stdout = %s, want no-files-changed report", stdout)
	}
}

func TestSkillsInstallRejectsMultipleTargets(t *testing.T) {
	stdout, _, err := executeCLI("skills", "install", "--project", "--dir", t.TempDir())
	if err == nil {
		t.Fatalf("skills install error = nil, want multiple-target rejection; stdout=%s", stdout)
	}
	if !strings.Contains(err.Error(), "exactly one install target") {
		t.Fatalf("error = %v, want target conflict", err)
	}
}
