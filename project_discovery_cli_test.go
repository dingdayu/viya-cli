package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dingdayu/viya-cli/internal/project"
)

func TestProjectCheckReportsRowFreeDiscoveryOffline(t *testing.T) {
	examplesAbs, err := filepath.Abs("examples")
	if err != nil {
		t.Fatal(err)
	}
	stdout, _, err := executeCLI("project", "check", "--file", "examples/project.yaml", "-o", "json",
		"--mount", "shared="+examplesAbs)
	if err != nil {
		t.Fatalf("project check error = %v; stdout=%s", err, stdout)
	}
	if strings.Contains(stdout, "S001") || strings.Contains(stdout, "12.4") {
		t.Fatalf("project check leaked row values:\n%s", stdout)
	}
	var result projectCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK {
		t.Fatalf("result = %#v", result)
	}
	discoveries := map[string]*project.Discovery{}
	for _, raw := range result.Raw {
		if raw.Discovery == nil {
			t.Fatalf("raw %s has no discovery object", raw.Name)
		}
		discoveries[raw.Name] = raw.Discovery
	}
	visits := discoveries["visits"]
	if visits == nil || visits.Status != "observed" || visits.RowCount != 8 || len(visits.Columns) != 3 {
		t.Fatalf("visits discovery = %#v", visits)
	}
	if visits.Columns[2].Name != "value" || visits.Columns[2].Type != "numeric" || visits.Columns[2].Missing != 1 {
		t.Fatalf("visits columns = %#v", visits.Columns)
	}
	demo := discoveries["demographics"]
	if demo == nil || demo.Status != "observed" || demo.RowCount != 4 || demo.Columns[2].Type != "numeric" {
		t.Fatalf("demographics discovery = %#v", demo)
	}

	// Without a mount, discovery is explicitly uncheckable and the server path
	// is still reported separately from observation.
	unmapped, _, err := executeCLI("project", "check", "--file", "examples/project.yaml", "-o", "json")
	if err != nil {
		t.Fatalf("unmapped project check error = %v; stdout=%s", err, unmapped)
	}
	var unmappedResult projectCheckResult
	if err := json.Unmarshal([]byte(unmapped), &unmappedResult); err != nil {
		t.Fatal(err)
	}
	for _, raw := range unmappedResult.Raw {
		if raw.Discovery == nil || raw.Discovery.Status != "uncheckable" || !strings.Contains(raw.Discovery.Reason, "not mapped") {
			t.Fatalf("unmapped raw = %#v", raw)
		}
		if raw.ServerPath == "" {
			t.Fatalf("unmapped raw lost its server path: %#v", raw)
		}
	}
}
