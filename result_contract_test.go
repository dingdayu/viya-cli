package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type resultSchemaNode struct {
	Type       string                       `json:"type"`
	Required   []string                     `json:"required"`
	Properties map[string]*resultSchemaNode `json:"properties"`
	Items      *resultSchemaNode            `json:"items"`
	Enum       []any                        `json:"enum"`
	Const      any                          `json:"const"`
	Ref        string                       `json:"$ref"`
	Minimum    *float64                     `json:"minimum"`
}

type resultSchemaDoc struct {
	Defs map[string]*resultSchemaNode `json:"$defs"`
}

func loadResultSchema(t *testing.T) resultSchemaDoc {
	t.Helper()
	content, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc resultSchemaDoc
	if err := json.Unmarshal(content, &doc); err != nil {
		t.Fatalf("parse result.schema.json: %v", err)
	}
	for _, def := range []string{"run", "computePlanRun", "computePlanCheck", "workflowRun", "workflowCheck", "batchRun", "batchCollect", "jobExecute", "recover", "projectCheck"} {
		if doc.Defs[def] == nil {
			t.Fatalf("result.schema.json is missing $defs.%s", def)
		}
	}
	return doc
}

func validateResultJSON(t *testing.T, doc resultSchemaDoc, defName string, raw string) {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("%s output is not valid JSON: %v\n%s", defName, err, raw)
	}
	if err := validateSchemaNode(doc, doc.Defs[defName], value, "$", defName); err != nil {
		t.Fatalf("%s output does not satisfy result.schema.json $defs.%s: %v\n%s", defName, defName, err, raw)
	}
}

func validateSchemaNode(doc resultSchemaDoc, node *resultSchemaNode, value any, path, defName string) error {
	if node == nil {
		return nil
	}
	if strings.HasPrefix(node.Ref, "#/$defs/") {
		refName := strings.TrimPrefix(node.Ref, "#/$defs/")
		return validateSchemaNode(doc, doc.Defs[refName], value, path, defName)
	}
	if node.Const != nil && fmt.Sprint(value) != fmt.Sprint(node.Const) {
		return fmt.Errorf("%s = %v, want const %v", path, value, node.Const)
	}
	if len(node.Enum) > 0 {
		found := false
		for _, candidate := range node.Enum {
			if fmt.Sprint(candidate) == fmt.Sprint(value) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s = %v, not in enum %v", path, value, node.Enum)
		}
	}
	switch node.Type {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is %T, want object", path, value)
		}
		for _, required := range node.Required {
			if _, exists := object[required]; !exists {
				return fmt.Errorf("%s is missing required property %q", path, required)
			}
		}
		for key, property := range node.Properties {
			if child, exists := object[key]; exists {
				if err := validateSchemaNode(doc, property, child, path+"."+key, defName); err != nil {
					return err
				}
			}
		}
	case "array":
		array, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s is %T, want array", path, value)
		}
		if node.Items != nil {
			for i, child := range array {
				if err := validateSchemaNode(doc, node.Items, child, fmt.Sprintf("%s[%d]", path, i), defName); err != nil {
					return err
				}
			}
		}
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("%s is %T, want string", path, value)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s is %T, want boolean", path, value)
		}
	case "integer":
		number, ok := value.(float64)
		if !ok || float64(int64(number)) != number {
			return fmt.Errorf("%s = %v, want integer", path, value)
		}
		if node.Minimum != nil && number < *node.Minimum {
			return fmt.Errorf("%s = %v, below minimum %v", path, value, *node.Minimum)
		}
	case "number":
		if _, ok := value.(float64); !ok {
			return fmt.Errorf("%s is %T, want number", path, value)
		}
	}
	return nil
}

func TestResultContractsValidateActualMainPathOutputs(t *testing.T) {
	doc := loadResultSchema(t)
	// run + recover
	runServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: contract ok\n"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/job-1"):
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer runServer.Close()
	runArtifact := filepath.Join(t.TempDir(), "run")
	runOut, _, err := executeCLI("run", "--base-url", runServer.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", runArtifact, "--code", "data _null_; run;")
	if err != nil {
		t.Fatalf("run contract fixture error = %v; stdout=%s", err, runOut)
	}
	validateResultJSON(t, doc, "run", runOut)
	recoverOut, _, err := executeCLI("recover", "--run-record", runArtifact, "--base-url", runServer.URL,
		"--access-token", "t", "-o", "json", "--artifact-dir", filepath.Join(t.TempDir(), "recover"))
	if err != nil {
		t.Fatalf("recover contract fixture error = %v; stdout=%s", err, recoverOut)
	}
	validateResultJSON(t, doc, "recover", recoverOut)

	// compute plan check + run
	checkOut, _, err := executeCLI("compute", "plan", "check", "--file", "examples/plan-reference.yaml", "-o", "json")
	if err != nil {
		t.Fatalf("plan check contract fixture error = %v; stdout=%s", err, checkOut)
	}
	validateResultJSON(t, doc, "computePlanCheck", checkOut)
	planServer, _ := newPlanMock(t, planMockOptions{})
	planDir := t.TempDir()
	writeFileForTest(t, filepath.Join(planDir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(planDir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: contract
tasks:
  - id: a
    program: {file: a.sas}
`)
	planOut, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", planServer.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
	if err != nil {
		t.Fatalf("plan run contract fixture error = %v; stdout=%s", err, planOut)
	}
	validateResultJSON(t, doc, "computePlanRun", planOut)
	// Preflight failure is still a parseable contract object.
	failOut, _, failErr := executeCLI("compute", "plan", "run", "--file", filepath.Join(planDir, "missing.yaml"), "-o", "json")
	if failErr == nil {
		t.Fatalf("missing plan passed")
	}
	validateResultJSON(t, doc, "computePlanRun", failOut)

	// batch run + collect
	batchServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf":
			_, _ = w.Write([]byte("{\\rtf1 contract}"))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer batchServer.Close()
	batchOut, _, err := executeCLI("batch", "--base-url", batchServer.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms")
	if err != nil {
		t.Fatalf("batch run contract fixture error = %v; stdout=%s", err, batchOut)
	}
	validateResultJSON(t, doc, "batchRun", batchOut)
	collectOut, _, err := executeCLI("batch", "--base-url", batchServer.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--artifact-dir", filepath.Join(t.TempDir(), "down"),
		"--expect-file", "ae.rtf", "--download-only")
	if err != nil {
		t.Fatalf("batch collect contract fixture error = %v; stdout=%s", err, collectOut)
	}
	validateResultJSON(t, doc, "batchCollect", collectOut)

	// job execute
	jobServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobRequests/req-1":
			_, _ = w.Write([]byte(`{"id":"req-1","name":"Flow","version":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/jobExecution/jobRequests/req-1/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"pending"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/jobExecution/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","logLocation":"/files/files/log-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/files/files/log-1/content":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: job ok\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer jobServer.Close()
	jobOut, _, err := executeCLI("job", "--base-url", jobServer.URL, "--access-token", "t", "-o", "json",
		"execute", "--request-id", "req-1", "--poll-interval", "10ms")
	if err != nil {
		t.Fatalf("job execute contract fixture error = %v; stdout=%s", err, jobOut)
	}
	validateResultJSON(t, doc, "jobExecute", jobOut)

	// project check
	projectOut, _, err := executeCLI("project", "check", "--file", "examples/project.yaml", "-o", "json")
	if err != nil {
		t.Fatalf("project check contract fixture error = %v; stdout=%s", err, projectOut)
	}
	validateResultJSON(t, doc, "projectCheck", projectOut)

	// Expected preflight/usage failures still emit one parseable contract object.
	failures := []struct {
		def  string
		args []string
	}{
		{"run", []string{"run", "-o", "json"}},
		{"computePlanCheck", []string{"compute", "plan", "check", "-o", "json"}},
		{"batchRun", []string{"batch", "-o", "json", "run", "--code", "x", "--file", "y"}},
		{"batchCollect", []string{"batch", "-o", "json", "collect"}},
		{"jobExecute", []string{"job", "-o", "json", "execute"}},
		{"recover", []string{"recover", "-o", "json"}},
	}
	for _, failure := range failures {
		out, _, failErr := executeCLI(failure.args...)
		if failErr == nil {
			t.Fatalf("failure fixture %v unexpectedly passed: %s", failure.args, out)
		}
		validateResultJSON(t, doc, failure.def, out)
	}
}
