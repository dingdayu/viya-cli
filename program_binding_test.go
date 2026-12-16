package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRunBindsDerivedPodPathSeparatesSourcesAndRefreshesReusedSession(t *testing.T) {
	localRoot := t.TempDir()
	programLocal := filepath.Join(localRoot, "sas", "a b+é.sas")
	writeFileForTest(t, programLocal, "data _null_; put 'local source'; run;\n")
	projectPath := filepath.Join(t.TempDir(), "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: path-binding
storage:
  - name: shared
    serverRoot: /pubdata/project/cm 000/study+α
raw:
  - name: visits
    storage: shared
    path: raw/visits.csv
    format: csv
`)

	var mu sync.Mutex
	var codes []string
	var variables []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/compute/sessions/session-1":
			_, _ = w.Write([]byte(`{"id":"session-1","state":"idle"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/compute/sessions/session-1/jobs":
			var body struct {
				Code      []string       `json:"code"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			jobID := "job-" + string(rune('1'+len(codes)))
			codes = append(codes, strings.Join(body.Code, "\n"))
			variables = append(variables, body.Variables)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"` + jobID + `"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/job-") &&
			!strings.HasSuffix(r.URL.Path, "/log") && !strings.HasSuffix(r.URL.Path, "/listing"):
			_, _ = w.Write([]byte(`{"id":"job","state":"completed","jobConditionCode":0}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: binding run complete\n"))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	rawContent, err := os.ReadFile(programLocal)
	if err != nil {
		t.Fatal(err)
	}
	firstDir := filepath.Join(t.TempDir(), "first")
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--session-id", "session-1", "--project", projectPath, "--mount", "shared="+localRoot,
		"--artifact-dir", firstDir, "--file", programLocal)
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	var first runResult
	if err := json.Unmarshal([]byte(stdout), &first); err != nil {
		t.Fatal(err)
	}
	if !first.OK || first.Source == nil {
		t.Fatalf("result = %#v", first)
	}
	wantPod := "/pubdata/project/cm 000/study+α/sas/a b+é.sas"
	if first.Source.Kind != "local-file" || first.Source.DerivedPodStatus != "mapped" ||
		first.Source.DerivedPodPath != wantPod ||
		first.Source.ActualPodReadSource != "compute-job-code" || first.Source.PodSourceVerified {
		t.Fatalf("source = %#v", first.Source)
	}
	if first.Source.LocalFileSHA256 != sha256HexBytes(rawContent) {
		t.Fatalf("local hash = %q, want raw file hash", first.Source.LocalFileSHA256)
	}
	mu.Lock()
	firstCode := codes[0]
	firstVars := variables[0]
	mu.Unlock()
	if first.Source.SubmittedCodeSHA256 != sha256Hex(firstCode) {
		t.Fatalf("submitted hash = %q, want hash of submitted code", first.Source.SubmittedCodeSHA256)
	}
	if !strings.Contains(firstCode, "%let VIYA_PROGRAM_PATH=%nrstr("+wantPod+");") ||
		!strings.Contains(firstCode, "%let VIYA_PROGRAM_DIR=%nrstr(/pubdata/project/cm 000/study+α/sas);") ||
		!strings.Contains(firstCode, "%let VIYA_PROJECT_ROOT=%nrstr(/pubdata/project/cm 000/study+α);") ||
		!strings.Contains(firstCode, "%let VIYA_INPUT_VISITS=%nrstr(/pubdata/project/cm 000/study+α/raw/visits.csv);") {
		t.Fatalf("submitted code missing SAS-side bindings:\n%s", firstCode)
	}
	if strings.Contains(firstCode, localRoot) {
		t.Fatalf("submitted code leaked the client mount path:\n%s", firstCode)
	}
	if strings.Contains(firstCode, "_SASPROGRAMFILE") {
		t.Fatalf("submitted code overrode _SASPROGRAMFILE:\n%s", firstCode)
	}
	if firstVars["VIYA_PROGRAM_PATH"] != wantPod {
		t.Fatalf("variables = %#v, want VIYA_PROGRAM_PATH", firstVars)
	}

	// Modify the local file after the first run. The recorded source remains the
	// bytes that were submitted; the derived Pod path is not claimed verified.
	writeFileForTest(t, programLocal, "data _null_; put 'changed after submission'; run;\n")

	secondDir := filepath.Join(t.TempDir(), "second")
	stdout, _, err = executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--session-id", "session-1", "--project", projectPath, "--mount", "shared="+localRoot,
		"--artifact-dir", secondDir, "--code", "data _null_; run;")
	if err != nil {
		t.Fatalf("second run error = %v; stdout=%s", err, stdout)
	}
	mu.Lock()
	secondCode := codes[1]
	mu.Unlock()
	if !strings.Contains(secondCode, "%let VIYA_PROGRAM_PATH=;") ||
		!strings.Contains(secondCode, "%let VIYA_PROGRAM_DIR=;") {
		t.Fatalf("reused session did not clear stale program path bindings:\n%s", secondCode)
	}
	if strings.Contains(secondCode, "a b+é.sas") {
		t.Fatalf("reused session kept the stale program path:\n%s", secondCode)
	}
	if !strings.Contains(secondCode, "%let VIYA_PROJECT_ROOT=%nrstr(/pubdata/project/cm 000/study+α);") {
		t.Fatalf("reused session lost SAS-side project binding:\n%s", secondCode)
	}

	// Stdin still binds SAS-side project/input paths and never injects a local path.
	stdinDir := filepath.Join(t.TempDir(), "stdin")
	stdout, _, err = executeCLIWithStdin("data _null_; run;",
		"run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--session-id", "session-1", "--project", projectPath, "--mount", "shared="+localRoot,
		"--artifact-dir", stdinDir, "--file", "-")
	if err != nil {
		t.Fatalf("stdin run error = %v; stdout=%s", err, stdout)
	}
	var stdinResult runResult
	if err := json.Unmarshal([]byte(stdout), &stdinResult); err != nil {
		t.Fatal(err)
	}
	if stdinResult.Source == nil || stdinResult.Source.Kind != "stdin" || stdinResult.Source.DerivedPodPath != "" {
		t.Fatalf("stdin source = %#v", stdinResult.Source)
	}
	mu.Lock()
	stdinCode := codes[2]
	mu.Unlock()
	if !strings.Contains(stdinCode, "%let VIYA_PROGRAM_PATH=;") ||
		!strings.Contains(stdinCode, "%let VIYA_INPUT_VISITS=%nrstr(/pubdata/project/cm 000/study+α/raw/visits.csv);") ||
		strings.Contains(stdinCode, localRoot) {
		t.Fatalf("stdin code = \n%s", stdinCode)
	}

	// A Git-style local file outside the mount is not given a guessed Pod path.
	gitFile := filepath.Join(t.TempDir(), "git-checkout", "program.sas")
	writeFileForTest(t, gitFile, "data _null_; run;\n")
	gitDir := filepath.Join(t.TempDir(), "git")
	stdout, _, err = executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--session-id", "session-1", "--project", projectPath, "--mount", "shared="+localRoot,
		"--artifact-dir", gitDir, "--file", gitFile)
	if err != nil {
		t.Fatalf("git-style run error = %v; stdout=%s", err, stdout)
	}
	var gitResult runResult
	if err := json.Unmarshal([]byte(stdout), &gitResult); err != nil {
		t.Fatal(err)
	}
	if gitResult.Source == nil || gitResult.Source.DerivedPodStatus != "unmapped" ||
		gitResult.Source.DerivedPodPath != "" || gitResult.Source.LocalFileSHA256 == "" {
		t.Fatalf("git-style source = %#v", gitResult.Source)
	}
	mu.Lock()
	gitCode := codes[3]
	mu.Unlock()
	if !strings.Contains(gitCode, "%let VIYA_PROGRAM_PATH=;") ||
		!strings.Contains(gitCode, "%let VIYA_PROJECT_ROOT=%nrstr(/pubdata/project/cm 000/study+α);") ||
		strings.Contains(gitCode, filepath.Dir(gitFile)) {
		t.Fatalf("git-style code = \n%s", gitCode)
	}

	// Reusing the same session without a project still clears stale CLI bindings.
	plainDir := filepath.Join(t.TempDir(), "plain")
	if _, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"--session-id", "session-1", "--artifact-dir", plainDir, "--code", "data _null_; run;"); err != nil {
		t.Fatalf("project-less reused-session run error = %v", err)
	}
	mu.Lock()
	plainCode := codes[4]
	mu.Unlock()
	if !strings.Contains(plainCode, "%let VIYA_PROGRAM_PATH=;") ||
		!strings.Contains(plainCode, "%let VIYA_PROJECT_ROOT=;") ||
		strings.Contains(plainCode, "/pubdata/project/cm 000/study+α") {
		t.Fatalf("project-less reused-session code kept stale bindings:\n%s", plainCode)
	}
}

func TestComputePlanBindsDerivedProgramPathAndSeparatesPodSource(t *testing.T) {
	localRoot := t.TempDir()
	programLocal := filepath.Join(localRoot, "sas", "a+é.sas")
	writeFileForTest(t, programLocal, "%put NOTE: plan binding;\n")
	projectPath := filepath.Join(t.TempDir(), "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: plan-binding
storage:
  - name: shared
    serverRoot: /pubdata/project/cm 000/study+α
`)
	planPath := filepath.Join(t.TempDir(), "plan.yaml")
	writeFileForTest(t, planPath, "kind: compute-plan\nversion: 1\nname: binding\nproject: "+projectPath+"\ntasks:\n  - id: a\n    program: {file: "+programLocal+"}\n")
	var submitted string
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) { submitted = code }})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "art"),
		"--mount", "shared="+localRoot)
	if err != nil {
		t.Fatalf("plan run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || len(result.Tasks) != 1 || result.Tasks[0].Source == nil {
		t.Fatalf("result = %#v", result)
	}
	wantPod := "/pubdata/project/cm 000/study+α/sas/a+é.sas"
	if result.Tasks[0].Source.DerivedPodPath != wantPod ||
		result.Tasks[0].Source.ActualPodReadSource != "compute-job-code" ||
		result.Tasks[0].Source.PodSourceVerified {
		t.Fatalf("task source = %#v", result.Tasks[0].Source)
	}
	if !strings.Contains(submitted, "%let VIYA_PROGRAM_PATH=%nrstr("+wantPod+");") ||
		strings.Contains(submitted, localRoot) || strings.Contains(submitted, "_SASPROGRAMFILE") {
		t.Fatalf("submitted plan code = \n%s", submitted)
	}
}

func TestBatchRunSourceSeparatesLocalFileFromFileSetPodRead(t *testing.T) {
	localRoot := t.TempDir()
	programLocal := filepath.Join(localRoot, "sas", "program.sas")
	rawContent := "data _null_; run;\n"
	writeFileForTest(t, programLocal, rawContent)
	projectPath := filepath.Join(t.TempDir(), "project.yaml")
	writeFileForTest(t, projectPath, `kind: clinical-project
version: 1
name: batch-source
storage:
  - name: shared
    serverRoot: /pubdata/project/batch
`)
	var uploaded string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"SAS Batch"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/batch/fileSets":
			_, _ = w.Write([]byte(`{"id":"fs-1"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/batch/fileSets/fs-1/files/program.sas":
			data, _ := io.ReadAll(r.Body)
			uploaded = string(data)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/jobs":
			_, _ = w.Write([]byte(`{"id":"job-1","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"program.log","state":"completed","returnCode":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/program.log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("NOTE: batch source log\n"))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	stdout, _, err := executeCLI("batch", "--base-url", server.URL, "--access-token", "t", "-o", "json",
		"run", "--file", programLocal, "--context-id", "ctx-1", "--poll-interval", "10ms",
		"--artifact-dir", filepath.Join(t.TempDir(), "run"),
		"--project", projectPath, "--mount", "shared="+localRoot)
	if err != nil {
		t.Fatalf("batch run error = %v; stdout=%s", err, stdout)
	}
	var result batchRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Source == nil {
		t.Fatalf("result = %#v", result)
	}
	if result.Source.DerivedPodPath != "/pubdata/project/batch/sas/program.sas" ||
		result.Source.LocalFileSHA256 != sha256Hex(rawContent) ||
		result.Source.ActualPodReadSource != "batch-file-set-program" ||
		result.Source.ActualPodReadPath != "program.sas" ||
		result.Source.PodSourceVerified {
		t.Fatalf("batch source = %#v", result.Source)
	}
	if result.Source.SubmittedCodeSHA256 != sha256Hex(uploaded) {
		t.Fatalf("uploaded code hash = %q, source submitted = %q", sha256Hex(uploaded), result.Source.SubmittedCodeSHA256)
	}
	if !strings.Contains(uploaded, "%let VIYA_PROGRAM_PATH=%nrstr(/pubdata/project/batch/sas/program.sas);") ||
		strings.Contains(uploaded, localRoot) || strings.Contains(uploaded, "_SASPROGRAMFILE") {
		t.Fatalf("uploaded Batch program = \n%s", uploaded)
	}
}
