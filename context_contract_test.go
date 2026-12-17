package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextSourceRankTreatsPlanAsProject(t *testing.T) {
	if contextSourceRank("plan") != contextSourceProject {
		t.Fatalf("plan source rank = %d, want project rank %d", contextSourceRank("plan"), contextSourceProject)
	}
	if contextSourceRank("project") != contextSourceProject {
		t.Fatalf("project source rank = %d, want %d", contextSourceRank("project"), contextSourceProject)
	}
	if contextSourceRank("cli") <= contextSourceProject {
		t.Fatal("explicit CLI source must outrank plan/project defaults")
	}
	if contextSourceRank("workflow") != contextSourceDiscovered {
		t.Fatal("the removed workflow source must not keep project priority")
	}
}

func TestResolveConfigExplicitContextFlagsBeatEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"Default":{"sas-endpoint":"https://profile.example","access-token":"token"}}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("VIYA_COMPUTE_CONTEXT_ID", "env-id")
	t.Setenv("VIYA_COMPUTE_CONTEXT_NAME", "env-name")
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	resolved, _, err := resolveConfig(cliConfig{
		SASConfigDir:   dir,
		ContextID:      "cli-id",
		ContextIDSet:   true,
		ContextName:    "cli-name",
		ContextNameSet: true,
	})
	if err != nil {
		t.Fatalf("resolveConfig() error = %v", err)
	}
	if resolved.ContextID != "cli-id" || resolved.ContextIDSource != "cli" || resolved.ContextName != "cli-name" || resolved.ContextNameSource != "cli" {
		t.Fatalf("resolved = %#v, want CLI context pair", resolved)
	}
}
