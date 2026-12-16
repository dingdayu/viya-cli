package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func writeFileForTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestComputePlanResolvedPathAliasesFailOfflineWithZeroRequests(t *testing.T) {
	dir := t.TempDir()
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: alias-test
storage:
  - name: shared
    serverRoot: /pubdata/project/demo
  - name: tfl
    serverRoot: /pubdata/project/demo/tfl
`)
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: a;\n")
	writeFileForTest(t, filepath.Join(dir, "b.sas"), "%put NOTE: b;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: alias-conflict
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    outputs:
      - name: one
        storage: shared
        path: tfl/out/result.pdf
        verify: reference
  - id: b
    program: {file: b.sas}
    outputs:
      - name: two
        storage: tfl
        path: OUT\\result.pdf
        verify: reference
`)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("offline preflight contacted Viya: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t")
	if err == nil {
		t.Fatalf("alias conflict check passed; stdout=%s", stdout)
	}
	var result planCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode: %v; stdout=%s", err, stdout)
	}
	if result.OK {
		t.Fatalf("result = %#v, want failure", result)
	}
	if requests.Load() != 0 {
		t.Fatalf("offline preflight made %d requests", requests.Load())
	}
	found := false
	for _, issue := range result.Issues {
		if strings.Contains(issue.Message, "same server path") || strings.Contains(strings.ToLower(issue.Message), "conflicts") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %#v, want resolved server-path conflict", result.Issues)
	}
}

func TestComputePlanLocalMappingAliasFailsOffline(t *testing.T) {
	dir := t.TempDir()
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: local-alias
storage:
  - name: a
    serverRoot: /pubdata/a
  - name: b
    serverRoot: /pubdata/b
`)
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: a;\n")
	writeFileForTest(t, filepath.Join(dir, "b.sas"), "%put NOTE: b;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: local-alias
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    outputs:
      - name: one
        storage: a
        path: out/result.pdf
        verify: reference
  - id: b
    program: {file: b.sas}
    outputs:
      - name: two
        storage: b
        path: out/result.pdf
        verify: reference
`)
	sharedLocal := t.TempDir()
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", planPath, "-o", "json",
		"--mount", "a="+sharedLocal, "--mount", "b="+sharedLocal)
	if err == nil {
		t.Fatalf("local mapping alias passed preflight; stdout=%s", stdout)
	}
	if !strings.Contains(strings.ToLower(stdout), "local path") && !strings.Contains(strings.ToLower(stdout), "conflict") {
		t.Fatalf("stdout = %s, want local alias conflict", stdout)
	}
}

func TestComputePlanPreflightEmptyProgramAndMissingInputs(t *testing.T) {
	dir := t.TempDir()
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: preflight
storage:
  - name: shared
    serverRoot: /pubdata/project/preflight
raw:
  - name: visits
    storage: shared
    path: raw/visits.csv
    format: csv
`)
	writeFileForTest(t, filepath.Join(dir, "empty.sas"), "   \n")
	planEmpty := filepath.Join(dir, "empty-plan.yaml")
	writeFileForTest(t, planEmpty, `kind: compute-plan
version: 1
name: empty
project: project.yaml
tasks:
  - id: a
    program: {file: empty.sas}
`)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("empty program preflight contacted Viya: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planEmpty, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
	if err == nil || !strings.Contains(stdout, "empty") {
		t.Fatalf("empty program error = %v; stdout=%s", err, stdout)
	}
	if requests.Load() != 0 {
		t.Fatalf("empty program made %d remote requests", requests.Load())
	}

	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: a;\n")
	planInput := filepath.Join(dir, "input-plan.yaml")
	writeFileForTest(t, planInput, `kind: compute-plan
version: 1
name: input
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    inputs:
      - name: visits
        storage: shared
        path: raw/visits.csv
    outputs:
      - name: out
        storage: shared
        path: out/result.pdf
        verify: reference
`)
	// Unmapped: input is unverified, not missing; preflight passes.
	unmapped, _, err := executeCLI("compute", "plan", "check", "--file", planInput, "-o", "json")
	if err != nil {
		t.Fatalf("unmapped input check failed: %v; stdout=%s", err, unmapped)
	}
	var unmappedResult planCheckResult
	if err := json.Unmarshal([]byte(unmapped), &unmappedResult); err != nil {
		t.Fatal(err)
	}
	if unmappedResult.Tasks[0].Inputs[0].Status != "unverified" {
		t.Fatalf("unmapped input status = %#v, want unverified", unmappedResult.Tasks[0].Inputs[0])
	}
	// Mapped but missing: preflight clearly reports the declared input missing.
	mapped, _, err := executeCLI("compute", "plan", "check", "--file", planInput, "-o", "json",
		"--mount", "shared="+t.TempDir())
	if err == nil || !strings.Contains(mapped, "declared input visits is missing") {
		t.Fatalf("mapped missing input error = %v; stdout=%s", err, mapped)
	}
}

func TestComputePlanMultipleOutputDirectoriesUseDeterministicBindings(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "project.yaml"), `kind: clinical-project
version: 1
name: multi-dir
storage:
  - name: shared
    serverRoot: /pubdata/project/multi
  - name: tfl
    serverRoot: /pubdata/project/multi/tfl
`)
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: multi;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: multi-dir
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    outputs:
      - name: data-out
        storage: shared
        path: work/result.csv
        role: intermediate
        verify: reference
      - name: tfl-out
        storage: tfl
        path: out/result.pdf
        verify: reference
`)
	server, _ := newPlanMock(t, planMockOptions{})
	var submitted string
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs") {
			var body struct {
				Code []string `json:"code"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			submitted = strings.Join(body.Code, "\n")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: ok\nVIYA_CLI_FILEEXIST DATA_OUT=1\nVIYA_CLI_FILEEXIST TFL_OUT=1\n"))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs/job-1") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/compute/contexts" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNoContent)
	})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	if !strings.Contains(submitted, "%let VIYA_OUTPUT_DIR_DATA_OUT=") ||
		!strings.Contains(submitted, "%let VIYA_OUTPUT_DIR_TFL_OUT=") ||
		!strings.Contains(submitted, "%let VIYA_OUTPUT_PATH_TFL_OUT=") {
		t.Fatalf("submitted code missing deterministic per-output bindings:\n%s", submitted)
	}
	if strings.Contains(submitted, "%let VIYA_OUTPUT_DIR=%nrstr(") {
		t.Fatalf("ambiguous VIYA_OUTPUT_DIR was set for multiple output directories:\n%s", submitted)
	}
}

func TestComputePlanMissingOrInvalidOutputBlocksDependentButIndependentBranchContinues(t *testing.T) {
	for _, tc := range []struct {
		name      string
		writeFile func(t *testing.T, path string)
	}{
		{"missing", func(t *testing.T, path string) {}},
		{"empty", func(t *testing.T, path string) { writeFileForTest(t, path, "") }},
		{"corrupt-pdf", func(t *testing.T, path string) { writeFileForTest(t, path, "not a pdf") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFileForTest(t, filepath.Join(dir, "project.yaml"), `kind: clinical-project
version: 1
name: gate
storage:
  - name: shared
    serverRoot: /pubdata/project/gate
`)
			for _, name := range []string{"prepare", "dependent", "independent"} {
				writeFileForTest(t, filepath.Join(dir, "sas", name+".sas"), "%put NOTE: "+name+";\n")
			}
			planPath := filepath.Join(dir, "plan.yaml")
			writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: gate
project: project.yaml
maxParallel: 2
tasks:
  - id: prepare
    program: {file: sas/prepare.sas}
    outputs:
      - name: artifact
        storage: shared
        path: work/result.pdf
        verify: bytes
  - id: dependent
    needs: [prepare]
    program: {file: sas/dependent.sas}
    inputs:
      - name: artifact
        from: prepare.artifact
  - id: independent
    program: {file: sas/independent.sas}
`)
			mount := t.TempDir()
			var mu sync.Mutex
			var submissions []string
			var createdSessions, deletedSessions int
			jobSeq := 0
			jobTask := map[string]string{}
			jobCode := map[string]string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
					_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
					createdSessions++
					_, _ = fmt.Fprintf(w, `{"id":"session-%d"}`, createdSessions)
				case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
					deletedSessions++
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
					var body struct {
						Code      []string       `json:"code"`
						Variables map[string]any `json:"variables"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					task, _ := body.Variables["VIYA_PLAN_TASK"].(string)
					statusTask := task
					if statusTask == "" {
						statusTask = "run"
					}
					jobSeq++
					id := fmt.Sprintf("job-%d", jobSeq)
					submissions = append(submissions, statusTask)
					jobTask[id] = statusTask
					jobCode[id] = strings.Join(body.Code, "\n")
					if task == "prepare" && tc.writeFile != nil {
						code := strings.Join(body.Code, "\n")
						if dirValue := macroInCode(code, "VIYA_OUTPUT_DIR"); dirValue != "" {
							rel := strings.TrimPrefix(dirValue, "/pubdata/project/gate/")
							tc.writeFile(t, filepath.Join(mount, filepath.FromSlash(rel), "result.pdf"))
						}
					}
					_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
					parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/compute/sessions/"), "/")
					jobID := parts[2]
					task := jobTask[jobID]
					code := jobCode[jobID]
					w.Header().Set("Content-Type", "text/plain")
					var b strings.Builder
					b.WriteString("NOTE: synthetic " + task + " completed\n")
					for _, line := range strings.Split(code, "\n") {
						if index := strings.Index(line, "VIYA_CLI_FILEEXIST "); index >= 0 {
							rest := line[index+len("VIYA_CLI_FILEEXIST "):]
							if eq := strings.Index(rest, "="); eq > 0 {
								fmt.Fprintf(&b, "VIYA_CLI_FILEEXIST %s=1\n", rest[:eq])
							}
						}
					}
					_, _ = w.Write([]byte(b.String()))
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
					w.Header().Set("Content-Type", "text/plain")
					_, _ = w.Write([]byte(""))
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/"):
					parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/compute/sessions/"), "/")
					jobID := parts[2]
					if jobTask[jobID] == "" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":%q,"state":"completed","jobConditionCode":0}`, jobID)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotImplemented)
				}
			}))
			defer server.Close()
			stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
				"--base-url", server.URL, "--access-token", "t",
				"--artifact-dir", filepath.Join(t.TempDir(), "art"), "--mount", "shared="+mount)
			if err == nil {
				t.Fatalf("run passed despite %s output; stdout=%s", tc.name, stdout)
			}
			var result planRunResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode: %v; stdout=%s", err, stdout)
			}
			statuses := map[string]planTaskResult{}
			for _, task := range result.Tasks {
				statuses[task.ID] = task
			}
			if statuses["prepare"].Status != statusFailed || statuses["prepare"].ExecutionStatus != statusSucceeded {
				t.Fatalf("prepare = %#v, want execution succeeded but artifact failure", statuses["prepare"])
			}
			if statuses["prepare"].Outputs[0].Status == planDeliverableVerified {
				t.Fatalf("prepare output was falsely verified: %#v", statuses["prepare"].Outputs)
			}
			if statuses["dependent"].Status != statusBlocked || len(statuses["dependent"].BlockedBy) == 0 {
				t.Fatalf("dependent was not blocked: %#v", statuses["dependent"])
			}
			if len(statuses["dependent"].BlockedInputs) == 0 || !strings.Contains(strings.Join(statuses["dependent"].BlockedInputs, " "), "artifact") {
				t.Fatalf("dependent did not name the blocked input: %#v", statuses["dependent"])
			}
			if statuses["independent"].Status != statusSucceeded {
				t.Fatalf("independent branch did not continue: %#v", statuses["independent"])
			}
			for _, submitted := range submissions {
				if submitted == "dependent" {
					t.Fatalf("dependent was submitted: %v", submissions)
				}
			}
			if deletedSessions != 0 {
				t.Fatalf("sessions with recovery value were deleted: %d", deletedSessions)
			}
			if statuses["prepare"].ErrorCode == "" || !strings.Contains(strings.ToLower(statuses["prepare"].Error), "output") {
				t.Fatalf("prepare failure reason = %#v", statuses["prepare"])
			}
		})
	}
}

func macroInCode(code, name string) string {
	prefix := "%let " + name + "=%nrstr("
	index := strings.Index(code, prefix)
	if index < 0 {
		return ""
	}
	rest := code[index+len(prefix):]
	end := strings.Index(rest, ");")
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func TestComputePlanIncludeOutputAndDefaultNoRawLog(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "a.sas"), "%put NOTE: ok;\n")
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: output
tasks:
  - id: a
    program: {file: a.sas}
`)
	server, _ := newPlanMock(t, planMockOptions{})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
	if err != nil {
		t.Fatalf("default run error = %v; stdout=%s", err, stdout)
	}
	var defaultResult planRunResult
	if err := json.Unmarshal([]byte(stdout), &defaultResult); err != nil {
		t.Fatal(err)
	}
	if defaultResult.Tasks[0].Log != "" || defaultResult.Tasks[0].Listing != "" {
		t.Fatalf("default JSON embedded raw output: %#v", defaultResult.Tasks[0])
	}
	if strings.Contains(stdout, "NOTE: synthetic task completed") {
		t.Fatalf("default JSON stdout contained raw log: %s", stdout)
	}
	included, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--include-output", "--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"))
	if err != nil {
		t.Fatalf("include-output run error = %v; stdout=%s", err, included)
	}
	var includedResult planRunResult
	if err := json.Unmarshal([]byte(included), &includedResult); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(includedResult.Tasks[0].Log, "NOTE: synthetic task completed") {
		t.Fatalf("--include-output did not include log: %#v", includedResult.Tasks[0])
	}
}

func TestDiagnosticsExposeLogLineNotGuessedSourceLine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: header\nERROR: synthetic failure\n"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/job-1"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run error = nil, want SAS log error; stdout=%s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Log != "" || result.Listing != "" {
		t.Fatalf("default run JSON included raw log: %#v", result)
	}
	if len(result.Diagnostics) == 0 || result.Diagnostics[0].LogLine != 2 || result.Diagnostics[0].Line != 2 {
		t.Fatalf("diagnostics = %#v, want logLine 2", result.Diagnostics)
	}
	if result.Diagnostics[0].SourceFile != "" || result.Diagnostics[0].SourceLine != 0 {
		t.Fatalf("unmapped diagnostic guessed source location: %#v", result.Diagnostics[0])
	}
}

func TestRunRecordAndReadOnlyRecovery(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/sessions/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: recovered synthetic log\n"))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1/listing":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"completed","jobConditionCode":0}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "run")
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", artifactDir, "--code", "data _null_; run;")
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	record, recordPath, err := loadRunRecord(artifactDir)
	if err != nil {
		t.Fatalf("load run record: %v", err)
	}
	if record.Kind != "run" || record.IDs.SessionID != "session-1" || record.IDs.JobID != "job-1" ||
		record.Status != submissionRemoteTerminated || record.Environment.Endpoint != normalizeEndpoint(server.URL) ||
		record.Source.CodeSHA256 == "" {
		t.Fatalf("run record = %#v", record)
	}
	if !strings.HasSuffix(recordPath, "run-record.json") {
		t.Fatalf("record path = %s", recordPath)
	}

	mu.Lock()
	requests = nil
	mu.Unlock()
	recoveryDir := filepath.Join(t.TempDir(), "recovery")
	recovered, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("recover error = %v; stdout=%s", err, recovered)
	}
	mu.Lock()
	recoveryRequests := append([]string(nil), requests...)
	mu.Unlock()
	for _, request := range recoveryRequests {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("recovery made a non-read-only request: %v", recoveryRequests)
		}
	}
	var recoverResultValue recoverResult
	if err := json.Unmarshal([]byte(recovered), &recoverResultValue); err != nil {
		t.Fatal(err)
	}
	if !recoverResultValue.OK || !recoverResultValue.ReadOnly || !recoverResultValue.Recovered ||
		!recoverResultValue.EnvironmentVerified || recoverResultValue.Evidence.Log.Status != evidenceComplete {
		t.Fatalf("recover result = %#v", recoverResultValue)
	}
	if _, err := os.Stat(filepath.Join(recoveryDir, "log.txt")); err != nil {
		t.Fatalf("recovered log missing: %v", err)
	}

	// Wrong environment is rejected before any request.
	var wrongRequests atomic.Int32
	wrongServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrongRequests.Add(1)
	}))
	defer wrongServer.Close()
	wrongOut, _, wrongErr := executeCLI("recover", "--run-record", artifactDir,
		"--base-url", wrongServer.URL, "--access-token", "t", "-o", "json")
	if wrongErr == nil {
		t.Fatalf("wrong-environment recovery passed: %s", wrongOut)
	}
	var wrongResult recoverResult
	if err := json.Unmarshal([]byte(wrongOut), &wrongResult); err != nil {
		t.Fatalf("decode wrong-env: %v; stdout=%s", err, wrongOut)
	}
	if wrongResult.ErrorCode != "recover.environment_mismatch" || wrongRequests.Load() != 0 {
		t.Fatalf("wrong env result = %#v requests=%d", wrongResult, wrongRequests.Load())
	}
}

func TestPlanRecoveryUsesRecordedRunPathAndNewMountWithoutResubmitting(t *testing.T) {
	planPath, projectPath := writePlanFixture(t, t.TempDir())
	shared1, tfl1 := t.TempDir(), t.TempDir()
	sessions := 0
	postCount := 0
	deleteCount := 0
	jobTask := map[string]string{}
	jobCode := map[string]string{}
	mu := sync.Mutex{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			postCount++
		}
		if r.Method == http.MethodDelete {
			deleteCount++
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			sessions++
			_, _ = fmt.Fprintf(w, `{"id":"session-%d"}`, sessions)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			var body struct {
				Code      []string       `json:"code"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			task, _ := body.Variables["VIYA_PLAN_TASK"].(string)
			code := strings.Join(body.Code, "\n")
			id := fmt.Sprintf("job-%s", task)
			jobTask[id] = task
			jobCode[id] = code
			if task == "prepare" {
				dir := macroInCode(code, "VIYA_OUTPUT_DIR")
				local := strings.TrimPrefix(dir, "/pubdata/project/test/")
				writeFileForTest(t, filepath.Join(shared1, filepath.FromSlash(local), "analysis.csv"), "subject_id,value\nS001,1\n")
			}
			if task == "table" {
				dir := macroInCode(code, "VIYA_OUTPUT_DIR")
				local := strings.TrimPrefix(dir, "/pubdata/project/test/tfl/")
				writeFileForTest(t, filepath.Join(tfl1, filepath.FromSlash(local), "table.pdf"), "%PDF-1.4\nstartxref\n0\n%%EOF\n")
			}
			_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/compute/sessions/"), "/")
			jobID := parts[2]
			w.Header().Set("Content-Type", "text/plain")
			var b strings.Builder
			b.WriteString("NOTE: synthetic " + jobTask[jobID] + " completed\n")
			for _, line := range strings.Split(jobCode[jobID], "\n") {
				if index := strings.Index(line, "VIYA_CLI_FILEEXIST "); index >= 0 {
					rest := line[index+len("VIYA_CLI_FILEEXIST "):]
					if eq := strings.Index(rest, "="); eq > 0 {
						fmt.Fprintf(&b, "VIYA_CLI_FILEEXIST %s=1\n", rest[:eq])
					}
				}
			}
			_, _ = w.Write([]byte(b.String()))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/"):
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/compute/sessions/"), "/")
			jobID := parts[2]
			if jobTask[jobID] == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"state":"completed","jobConditionCode":0}`, jobID)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/files/"):
			// A no-mount recovery may probe the read-only Compute file channel;
			// this mock deployment does not expose it.
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotImplemented)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "planrun")
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir,
		"--mount", "shared="+shared1, "--mount", "tfl="+tfl1)
	if err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, stdout)
	}
	var runResultValue planRunResult
	if err := json.Unmarshal([]byte(stdout), &runResultValue); err != nil {
		t.Fatal(err)
	}
	runID := runResultValue.RunID
	var tableServerPath, tableLocalPath string
	for _, task := range runResultValue.Tasks {
		if task.ID == "table" && len(task.Outputs) > 0 {
			tableServerPath = task.Outputs[0].ServerPath
			tableLocalPath = task.Outputs[0].LocalPath
		}
	}
	if runID == "" || !strings.Contains(tableServerPath, runID) {
		t.Fatalf("run ID %q was not part of output path %q", runID, tableServerPath)
	}
	// Copy the same NAS content to new local mount roots; the SAS paths and run
	// ID stay unchanged.
	shared2, tfl2 := t.TempDir(), t.TempDir()
	copyTree(t, shared1, shared2)
	copyTree(t, tfl1, tfl2)
	mu.Lock()
	postCount, deleteCount = 0, 0
	mu.Unlock()
	recoveryDir := filepath.Join(t.TempDir(), "recover")
	recovered, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--mount", "shared="+shared2, "--mount", "tfl="+tfl2)
	if err != nil {
		t.Fatalf("plan recover error = %v; stdout=%s", err, recovered)
	}
	mu.Lock()
	if postCount != 0 || deleteCount != 0 {
		t.Fatalf("plan recovery wrote remotely: posts=%d deletes=%d", postCount, deleteCount)
	}
	mu.Unlock()
	var recoverResultValue recoverResult
	if err := json.Unmarshal([]byte(recovered), &recoverResultValue); err != nil {
		t.Fatal(err)
	}
	if !recoverResultValue.OK || !recoverResultValue.ReadOnly || recoverResultValue.Deliverables.Collected != 1 {
		t.Fatalf("plan recovery result = %#v", recoverResultValue)
	}
	foundVerified := false
	for _, task := range recoverResultValue.Tasks {
		if task.ID != "table" {
			continue
		}
		for _, output := range task.Outputs {
			if output.ServerPath == tableServerPath && strings.HasPrefix(output.LocalPath, tfl2) {
				if output.Status != planDeliverableVerified || output.SHA256 == "" {
					t.Fatalf("recovered output = %#v", output)
				}
				foundVerified = true
			}
		}
	}
	if !foundVerified {
		t.Fatalf("recovery did not verify the recorded output through the new mount: %#v", recoverResultValue.Tasks)
	}
	if strings.HasPrefix(tableLocalPath, tfl2) {
		t.Fatal("test setup did not change the local mount")
	}

	// Recovery without a mount records references only, never byte verification.
	noMountOut, _, noMountErr := executeCLI("recover", "--run-record", artifactDir, "-o", "json",
		"--base-url", server.URL, "--access-token", "t")
	if noMountErr == nil {
		t.Fatalf("no-mount recovery of verify: bytes plan passed: %s", noMountOut)
	}
	var noMount recoverResult
	if err := json.Unmarshal([]byte(noMountOut), &noMount); err != nil {
		t.Fatal(err)
	}
	if noMount.ErrorCode == "" || noMount.Deliverables.Status != deliverableIncomplete {
		t.Fatalf("no-mount recovery result = %#v", noMount)
	}
	for _, task := range noMount.Tasks {
		for _, output := range task.Outputs {
			if output.Status == planDeliverableVerified {
				t.Fatalf("no-mount recovery claimed verified bytes: %#v", output)
			}
		}
	}

	// Changed project manifest is rejected before any request.
	mu.Lock()
	postCount, deleteCount = 0, 0
	mu.Unlock()
	orig, _ := os.ReadFile(projectPath)
	writeFileForTest(t, projectPath, string(orig)+"# changed\n")
	changedOut, _, changedErr := executeCLI("recover", "--run-record", artifactDir, "--project", projectPath,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if changedErr == nil {
		t.Fatalf("changed project recovery passed: %s", changedOut)
	}
	var changed recoverResult
	_ = json.Unmarshal([]byte(changedOut), &changed)
	if changed.ErrorCode != "recover.project_mismatch" {
		t.Fatalf("changed project result = %#v", changed)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBatchRunCheckpointIDsAndFormalMissingLogKeepsFileSet(t *testing.T) {
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files":
			_, _ = w.Write([]byte(`{"count":0,"items":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/tlf.rtf":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("{\\rtf1\\ansi synthetic TLF}"))
		case r.Method == http.MethodDelete && r.URL.Path == "/batch/fileSets/fs-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "batch-run")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir, "--expect-file", "output/tlf.rtf")
	if err == nil {
		t.Fatalf("formal batch delivery without SAS log passed: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.ErrorCode != "evidence.incomplete" || result.Deliverables.Status != deliverableCollected {
		t.Fatalf("result = %#v, want collected files but missing independent SAS log", result)
	}
	if !deleted {
		// It must not delete, but the test variable is named in the positive
		// sense: assert deletion did not happen.
	} else {
		t.Fatal("file set was deleted despite missing independent SAS log")
	}
	if !result.FileSetKept || result.FileSetID != "fs-1" {
		t.Fatalf("file set not kept: %#v", result)
	}
	for _, name := range []string{"file-set.json", "submitted-job.json"} {
		content, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", name))
		if err != nil {
			t.Fatalf("checkpoint %s missing: %v", name, err)
		}
		if !strings.Contains(string(content), `"fileSetId": "fs-1"`) {
			t.Fatalf("checkpoint %s does not contain actual file set ID:\n%s", name, content)
		}
	}
	submitted, _ := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "submitted-job.json"))
	if !strings.Contains(string(submitted), `"jobId": "job-1"`) {
		t.Fatalf("submission checkpoint missing job ID:\n%s", submitted)
	}
	record, _, err := loadRunRecord(artifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.IDs.FileSetID != "fs-1" || record.IDs.JobID != "job-1" {
		t.Fatalf("run record IDs = %#v", record.IDs)
	}
}

func TestBatchResponseLostDoesNotRetryAndRecoveryDoesNotSubmit(t *testing.T) {
	var mu sync.Mutex
	var posts, deletes, gets int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			posts++
		case http.MethodDelete:
			deletes++
		case http.MethodGet:
			gets++
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"gateway timeout after acceptance"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "lost")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--artifact-dir", artifactDir,
		"--expect-file", "out/ae.rtf")
	if err == nil {
		t.Fatalf("lost submission response reported success: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.SubmissionStatus != submissionUnknown || result.ErrorCode != "submit.unknown" || result.JobID != "" || !result.FileSetKept {
		t.Fatalf("lost-submit result = %#v", result)
	}
	mu.Lock()
	if posts != 2 || deletes != 0 { // contexts GET is not post; fileSets POST + jobs POST = 2
		t.Fatalf("posts=%d deletes=%d, want one file set + one job POST and no retry/delete", posts, deletes)
	}
	mu.Unlock()
	record, _, err := loadRunRecord(artifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != submissionUnknown || record.IDs.FileSetID != "fs-1" || record.IDs.JobID != "" {
		t.Fatalf("run record = %#v", record)
	}
	mu.Lock()
	posts, deletes, gets = 0, 0, 0
	mu.Unlock()
	recoverOut, _, recoverErr := executeCLI("recover", "--run-record", artifactDir, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "rec"))
	if recoverErr == nil {
		t.Fatalf("recovery guessed a job for unknown submission: %s", recoverOut)
	}
	var recovered recoverResult
	if err := json.Unmarshal([]byte(recoverOut), &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.ErrorCode != "recover.submission_unknown" {
		t.Fatalf("recovery = %#v", recovered)
	}
	mu.Lock()
	if posts != 0 || deletes != 0 || gets != 0 {
		t.Fatalf("unknown-state recovery made requests: posts=%d deletes=%d gets=%d", posts, deletes, gets)
	}
	mu.Unlock()
}

func TestBatchRecordWriteFailureStopsBeforeSubmitOrKeepsAcceptedJob(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sabotageOn  string
		wantJob     string
		wantUpload  bool
		wantJobPost bool
	}{
		{"before-submit", "/batch/fileSets", "", false, false},
		{"after-accepted", "/batch/jobs", "job-1", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifactDir := filepath.Join(t.TempDir(), "art")
			var uploads, jobPosts, deletes int
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == tc.sabotageOn {
					recordPath := filepath.Join(artifactDir, "run-record.json")
					_ = os.Remove(recordPath)
					_ = os.Mkdir(recordPath, 0o700)
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
					_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
				case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
					_, _ = w.Write([]byte(`{"id":"fs-1"}`))
				case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/batch/fileSets/fs-1/files/"):
					uploads++
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
					jobPosts++
					_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
					_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"running"}`))
				case r.Method == http.MethodDelete:
					deletes++
					w.WriteHeader(http.StatusNoContent)
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()
			stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
				"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--artifact-dir", artifactDir,
				"--expect-file", "out/ae.rtf")
			if err == nil {
				t.Fatalf("record write failure reported success: %s", stdout)
			}
			var result batchRunResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatal(err)
			}
			if result.ErrorCode != "record.failed" || !result.FileSetKept {
				t.Fatalf("result = %#v, want record.failed and kept file set", result)
			}
			if result.JobID != tc.wantJob {
				t.Fatalf("job ID = %q, want %q", result.JobID, tc.wantJob)
			}
			if (uploads > 0) != tc.wantUpload {
				t.Fatalf("uploads = %d, want upload performed=%t", uploads, tc.wantUpload)
			}
			if (jobPosts > 0) != tc.wantJobPost {
				t.Fatalf("job posts = %d, want job POST=%t", jobPosts, tc.wantJobPost)
			}
			if deletes != 0 {
				t.Fatalf("deletes = %d, want no cleanup after record failure", deletes)
			}
			// Restore writability for t.TempDir cleanup.
			_ = os.RemoveAll(filepath.Join(artifactDir, "run-record.json"))
		})
	}
}

func TestBatchCollectOrdinaryDownloadDoesNotClaimVerifiedJobSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf" {
			_, _ = w.Write([]byte("{\\rtf1 downloaded}"))
			return
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "download")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--artifact-dir", dir, "--expect-file", "ae.rtf", "--download-only")
	if err != nil {
		t.Fatalf("ordinary download error = %v; stdout=%s", err, stdout)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.DeliveryKind != "ordinary-download" || result.JobID != "" ||
		!strings.Contains(result.SourceVerification, "not_checked") {
		t.Fatalf("ordinary download result = %#v", result)
	}
}

func TestComputePlanFixedAllocationIsReferenceOnlyAndBlocksDependents(t *testing.T) {
	dir := t.TempDir()
	writeFileForTest(t, filepath.Join(dir, "project.yaml"), `kind: clinical-project
version: 1
name: fixed
storage:
  - name: shared
    serverRoot: /pubdata/project/fixed
`)
	for _, name := range []string{"a", "b"} {
		writeFileForTest(t, filepath.Join(dir, "sas", name+".sas"), "%put NOTE: "+name+";\n")
	}
	planPath := filepath.Join(dir, "plan.yaml")
	writeFileForTest(t, planPath, `kind: compute-plan
version: 1
name: fixed
project: project.yaml
tasks:
  - id: a
    program: {file: sas/a.sas}
    outputs:
      - name: fixed-out
        storage: shared
        path: out/fixed.pdf
        allocation: fixed
        verify: reference
  - id: b
    needs: [a]
    program: {file: sas/b.sas}
    inputs:
      - name: fixed
        from: a.fixed-out
`)
	// fixed + verify: bytes is rejected offline.
	bytePlan := filepath.Join(dir, "bytes.yaml")
	writeFileForTest(t, bytePlan, strings.Replace(mustReadString(t, planPath), "verify: reference", "verify: bytes", 1))
	if out, _, err := executeCLI("compute", "plan", "check", "--file", bytePlan, "-o", "json"); err == nil || !strings.Contains(out, "allocation: fixed") {
		t.Fatalf("fixed verify: bytes check = %v; stdout=%s", err, out)
	}
	mount := t.TempDir()
	// Pre-existing same-named file is not claimed as this run's deliverable.
	writeFileForTest(t, filepath.Join(mount, "out", "fixed.pdf"), "%PDF-1.4\nstartxref\n0\n%%EOF\n")
	server, _ := newPlanMock(t, planMockOptions{})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"),
		"--mount", "shared="+mount)
	if err == nil {
		t.Fatalf("fixed output allowed dependent task: %s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	for _, task := range result.Tasks {
		if task.ID == "a" {
			if len(task.Outputs) != 1 || task.Outputs[0].Status != planDeliverableReference || task.Outputs[0].HandoffReady {
				t.Fatalf("fixed output = %#v, want reference-only with handoff blocked", task.Outputs)
			}
		}
		if task.ID == "b" && (task.Status != statusBlocked || len(task.BlockedInputs) == 0) {
			t.Fatalf("dependent = %#v, want blocked on fixed input", task)
		}
	}
}

func mustReadString(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestBatchCollectFormalMissingLogFailsAndPreservesFileSet(t *testing.T) {
	var deleted, posted bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf":
			_, _ = w.Write([]byte("{\\rtf1 valid}"))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost, r.Method == http.MethodPut:
			posted = true
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "collect")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"collect", "--file-set", "fs-1", "--job", "job-1", "--artifact-dir", dir, "--expect-file", "ae.rtf")
	if err == nil {
		t.Fatalf("formal collect without SAS log passed: %s", stdout)
	}
	var result batchCollectResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.ErrorCode != "evidence.incomplete" || !result.Deliverables.complete() ||
		result.SourceVerification != "verified: job fileSetId matches" {
		t.Fatalf("result = %#v, want collected file but missing log failure", result)
	}
	if deleted || posted {
		t.Fatalf("collect performed write: deleted=%t posted=%t", deleted, posted)
	}
}

func TestBatchTimeoutKeepsCheckpointIDs(t *testing.T) {
	var deleted bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","state":"running"}`))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "timeout")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--timeout", "120ms", "--poll-interval", "20ms",
		"--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("timed out batch run passed: %s", stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != statusTimedOut || !result.FileSetKept || result.FileSetID != "fs-1" || result.JobID != "job-1" ||
		result.SubmissionStatus != submissionAccepted {
		t.Fatalf("result = %#v", result)
	}
	if deleted {
		t.Fatal("timed-out batch run deleted the file set")
	}
	submitted, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "submitted-job.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(submitted), `"fileSetId": "fs-1"`) || !strings.Contains(string(submitted), `"jobId": "job-1"`) {
		t.Fatalf("timeout checkpoint = %s", submitted)
	}
}

func TestRunRecordWriteFailureAfterSessionCreationPreventsJobSubmit(t *testing.T) {
	artifactDir := filepath.Join(t.TempDir(), "run")
	var jobPosts, deletes int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions"):
			recordPath := filepath.Join(artifactDir, "run-record.json")
			_ = os.Remove(recordPath)
			_ = os.Mkdir(recordPath, 0o700)
			_, _ = w.Write([]byte(`{"id":"session-1"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			jobPosts++
			_, _ = w.Write([]byte(`{"id":"job-1"}`))
		case r.Method == http.MethodDelete:
			deletes++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--artifact-dir", artifactDir, "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run record write failure allowed job submission: %s", stdout)
	}
	var result runResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.ErrorCode != "record.failed" || result.JobID != "" || result.SessionID != "session-1" {
		t.Fatalf("result = %#v", result)
	}
	if jobPosts != 0 || deletes != 0 {
		t.Fatalf("jobPosts=%d deletes=%d, want no job submit and kept session", jobPosts, deletes)
	}
	_ = os.RemoveAll(filepath.Join(artifactDir, "run-record.json"))
}

func TestBatchRecoveryFromRunRecordIsReadOnlyAndCollectsLogAndFiles(t *testing.T) {
	var mu sync.Mutex
	posts, deletes := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		if r.Method == http.MethodPost {
			posts++
		}
		if r.Method == http.MethodDelete {
			deletes++
		}
		mu.Unlock()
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
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"output/program.log","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/ae.rtf":
			_, _ = w.Write([]byte("{\\rtf1 recovered}"))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/output/program.log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: recovered batch SAS log\n"))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	artifactDir := filepath.Join(t.TempDir(), "batch")
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", writeTempSAS(t), "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir,
		"--expect-file", "output/ae.rtf")
	if err != nil {
		t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
	}
	mu.Lock()
	posts, deletes = 0, 0
	mu.Unlock()
	recoveryDir := filepath.Join(t.TempDir(), "batch-recovery")
	recovered, _, err := executeCLI("recover", "--run-record", artifactDir, "--artifact-dir", recoveryDir,
		"--base-url", server.URL, "--access-token", "t", "-o", "json")
	if err != nil {
		t.Fatalf("batch recover error = %v; stdout=%s", err, recovered)
	}
	mu.Lock()
	if posts != 0 || deletes != 0 {
		t.Fatalf("batch recovery wrote remotely: posts=%d deletes=%d", posts, deletes)
	}
	mu.Unlock()
	var result recoverResult
	if err := json.Unmarshal([]byte(recovered), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || !result.ReadOnly || !result.Deliverables.complete() ||
		result.Evidence.Log.Status != evidenceComplete || result.SourceVerification != "verified: job fileSetId matches" {
		t.Fatalf("batch recovery result = %#v", result)
	}
	if content, err := os.ReadFile(filepath.Join(recoveryDir, "log.txt")); err != nil || !strings.Contains(string(content), "recovered batch SAS log") {
		t.Fatalf("recovered batch log = %q err=%v", content, err)
	}
	if _, err := os.Stat(filepath.Join(recoveryDir, "files", "output", "ae.rtf")); err != nil {
		t.Fatalf("recovered batch file missing: %v", err)
	}
}
