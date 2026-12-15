package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkflowContextSourceCrossPriorityMatrix(t *testing.T) {
	cases := []struct {
		name        string
		projectID   string
		projectName string
		userID      string
		userName    string
		flagID      string
		flagName    string
		wantID      string
		wantName    string
	}{
		{name: "flag id beats project name", projectName: "project-name", flagID: "cli-id", wantID: "cli-id", wantName: ""},
		{name: "flag name beats project id", projectID: "project-id", flagName: "cli-name", wantID: "", wantName: "cli-name"},
		{name: "project beats user", projectID: "project-id", projectName: "project-name", userID: "user-id", userName: "user-name", wantID: "project-id", wantName: "project-name"},
		{name: "user fills missing id", userID: "user-id", projectName: "project-name", wantID: "user-id", wantName: "project-name"},
		{name: "flag pair wins", projectID: "project-id", userID: "user-id", flagID: "cli-id", flagName: "cli-name", wantID: "cli-id", wantName: "cli-name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := workflowDocument{
				Config: workflowProjectConfig{Defaults: workflowProjectDefaults{ContextID: tc.projectID, ContextName: tc.projectName}},
				User:   workflowUserConfig{ContextID: tc.userID, ContextName: tc.userName},
			}
			cfg := cliConfig{ContextID: tc.flagID, ContextName: tc.flagName}
			overrides := workflowFlagOverrides{contextID: tc.flagID != "", contextName: tc.flagName != ""}
			id, name, err := resolveWorkflowContext(t.Context(), nil, cfg, doc, overrides)
			if err != nil {
				t.Fatalf("resolveWorkflowContext() error = %v", err)
			}
			if id != tc.wantID || name != tc.wantName {
				t.Fatalf("got id=%q name=%q, want id=%q name=%q", id, name, tc.wantID, tc.wantName)
			}
		})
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
