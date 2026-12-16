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
	"testing"
)

type planMockOptions struct {
	FailTask      func(task string) bool
	RunningTask   func(task string) bool
	ConditionCode func(task string) int
	ProbeValue    func(task, key string) int
	OnJob         func(task, code, session string)
	LogOverride   func(task, code string) (string, bool)
	StateTask     func(task string) string
}

type planMockState struct {
	mu              sync.Mutex
	requests        int
	submissions     []string
	jobTask         map[string]string
	jobSession      map[string]string
	jobCode         map[string]string
	deletedSessions int
}

func newPlanMock(t *testing.T, opts planMockOptions) (*httptest.Server, *planMockState) {
	t.Helper()
	state := &planMockState{jobTask: map[string]string{}, jobSession: map[string]string{}, jobCode: map[string]string{}}
	sessionSeq, jobSeq := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		state.requests++
		state.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/compute/contexts":
			_, _ = w.Write([]byte(`{"count":1,"items":[{"id":"ctx-1","name":"ctx"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/sessions"):
			state.mu.Lock()
			sessionSeq++
			id := sessionSeq
			state.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":"session-%d"}`, id)
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/compute/sessions/"):
			state.mu.Lock()
			state.deletedSessions++
			state.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/jobs"):
			var body struct {
				Code      []string       `json:"code"`
				Variables map[string]any `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode job: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			task, _ := body.Variables["VIYA_PLAN_TASK"].(string)
			if task == "" {
				task = "run"
			}
			session := strings.TrimSuffix(strings.TrimPrefix(path, "/compute/sessions/"), "/jobs")
			code := strings.Join(body.Code, "\n")
			state.mu.Lock()
			jobSeq++
			jobID := fmt.Sprintf("job-%d", jobSeq)
			state.submissions = append(state.submissions, task)
			state.jobTask[jobID] = task
			state.jobSession[jobID] = session
			state.jobCode[jobID] = code
			state.mu.Unlock()
			if opts.OnJob != nil {
				opts.OnJob(task, code, session)
			}
			_, _ = fmt.Fprintf(w, `{"id":%q}`, jobID)
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/log"):
			parts := strings.Split(strings.TrimPrefix(path, "/compute/sessions/"), "/")
			jobID := parts[2]
			state.mu.Lock()
			task := state.jobTask[jobID]
			state.mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			if opts.FailTask != nil && opts.FailTask(task) {
				_, _ = w.Write([]byte("ERROR: synthetic failure for task\n"))
				return
			}
			state.mu.Lock()
			code := state.jobCode[jobID]
			state.mu.Unlock()
			if opts.LogOverride != nil {
				if text, ok := opts.LogOverride(task, code); ok {
					_, _ = w.Write([]byte(text))
					return
				}
			}
			var logBuilder strings.Builder
			logBuilder.WriteString("NOTE: synthetic task completed\n")
			for _, line := range strings.Split(code, "\n") {
				if index := strings.Index(line, "VIYA_CLI_FILEEXIST "); index >= 0 {
					rest := line[index+len("VIYA_CLI_FILEEXIST "):]
					if eq := strings.Index(rest, "="); eq > 0 {
						key := rest[:eq]
						value := 1
						if opts.ProbeValue != nil {
							value = opts.ProbeValue(task, key)
						}
						fmt.Fprintf(&logBuilder, "VIYA_CLI_FILEEXIST %s=%d\n", key, value)
					}
				}
			}
			_, _ = w.Write([]byte(logBuilder.String()))
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/listing"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(""))
		case r.Method == http.MethodGet && strings.Contains(path, "/jobs/"):
			parts := strings.Split(strings.TrimPrefix(path, "/compute/sessions/"), "/")
			if len(parts) < 3 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			jobID := parts[2]
			state.mu.Lock()
			task := state.jobTask[jobID]
			state.mu.Unlock()
			if task == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if opts.RunningTask != nil && opts.RunningTask(task) {
				_, _ = fmt.Fprintf(w, `{"id":%q,"state":"running"}`, jobID)
				return
			}
			code := 0
			if opts.ConditionCode != nil {
				code = opts.ConditionCode(task)
			}
			state := "completed"
			if opts.StateTask != nil {
				if override := strings.TrimSpace(opts.StateTask(task)); override != "" {
					state = override
				}
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"state":%q,"jobConditionCode":%d}`, jobID, state, code)
		default:
			t.Errorf("unexpected request %s %s", r.Method, path)
			w.WriteHeader(http.StatusNotImplemented)
		}
	}))
	t.Cleanup(server.Close)
	return server, state
}

func (s *planMockState) count() (requests int, submissions []string, deleted int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests, append([]string(nil), s.submissions...), s.deletedSessions
}

func writePlanFixture(t *testing.T, dir string) (planPath, projectPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "sas"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"prepare", "table", "listing", "qc"} {
		if err := os.WriteFile(filepath.Join(dir, "sas", name+".sas"), []byte("%put NOTE: "+name+";\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	projectPath = filepath.Join(dir, "project.yaml")
	if err := os.WriteFile(projectPath, []byte(`kind: clinical-project
version: 1
name: plan-test
storage:
  - name: shared
    serverRoot: /pubdata/project/test
  - name: tfl
    serverRoot: /pubdata/project/test/tfl
`), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath = filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: plan-test
project: project.yaml
maxParallel: 2
tasks:
  - id: prepare
    program:
      file: sas/prepare.sas
    outputs:
      - name: analysis
        storage: shared
        path: work/analysis.csv
        role: intermediate
  - id: table
    needs: [prepare]
    program:
      file: sas/table.sas
    inputs:
      - name: analysis
        from: prepare.analysis
    outputs:
      - name: table
        storage: tfl
        path: out/table.pdf
  - id: listing
    needs: [prepare]
    program:
      file: sas/listing.sas
    inputs:
      - name: analysis
        from: prepare.analysis
  - id: qc
    needs: [table, listing]
    program:
      file: sas/qc.sas
    inputs:
      - name: analysis
        from: prepare.analysis
`), 0o600); err != nil {
		t.Fatal(err)
	}
	return planPath, projectPath
}

func TestComputePlanCheckOffline(t *testing.T) {
	dir := t.TempDir()
	planPath, projectPath := writePlanFixture(t, dir)
	remoteCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteCalls++
		t.Errorf("plan check must not contact Viya: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	// Make the current directory empty apart from the fixture so a write would
	// be visible.
	work := t.TempDir()
	t.Chdir(work)
	before := map[string]struct{}{}
	entries, _ := os.ReadDir(work)
	for _, entry := range entries {
		before[entry.Name()] = struct{}{}
	}

	stdout, _, err := executeCLI("compute", "plan", "check", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t",
		"--mount", "shared="+t.TempDir(), "--mount", "tfl="+t.TempDir())
	if err != nil {
		t.Fatalf("check error = %v; stdout=%s", err, stdout)
	}
	var result planCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode: %v; stdout=%s", err, stdout)
	}
	if !result.OK || len(result.Graph.Order) != 4 {
		t.Fatalf("result = %#v", result)
	}
	if strings.Join(result.Graph.Order, ",") != "prepare,listing,table,qc" {
		t.Fatalf("graph order = %v", result.Graph.Order)
	}
	if len(result.Sessions) != 4 {
		t.Fatalf("sessions = %#v, want one isolated session per task", result.Sessions)
	}
	if result.Project == nil || result.Project.Name != "plan-test" {
		t.Fatalf("project summary = %#v", result.Project)
	}
	if remoteCalls != 0 {
		t.Fatalf("offline check made %d remote calls", remoteCalls)
	}
	after, _ := os.ReadDir(work)
	for _, entry := range after {
		if _, existed := before[entry.Name()]; !existed {
			t.Fatalf("offline check wrote %s", entry.Name())
		}
	}
	if result.Project.Path != projectPath {
		t.Fatalf("project path = %q", result.Project.Path)
	}
}

func TestComputePlanCheckRejectsUnmappedBytes(t *testing.T) {
	planPath, _ := writePlanFixture(t, t.TempDir())
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", planPath, "-o", "json")
	var result planCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode: %v; stdout=%s", err, stdout)
	}
	if sdkTypeSupportsComputeFileRead() {
		// The candidate SDK exposes the read-only Compute file channel, so an
		// unmapped verify: bytes output can be checked in-pod without a client
		// mount; the legacy pinned SDK still rejects it at offline preflight.
		if err != nil || !result.OK {
			t.Fatalf("check error = %v stdout=%s result=%#v, want Compute file channel accepted", err, stdout, result)
		}
	} else {
		if err == nil {
			t.Fatalf("check error = nil, want unsupported byte verification; stdout=%s", stdout)
		}
		if result.OK {
			t.Fatalf("result = %#v, want failure", result)
		}
		found := false
		for _, issue := range result.Issues {
			if strings.Contains(issue.Message, "requires a local mount") {
				found = true
			}
		}
		if !found {
			t.Fatalf("issues = %#v", result.Issues)
		}
	}

	mounted, _, err := executeCLI("compute", "plan", "check", "--file", planPath, "-o", "json",
		"--mount", "shared="+t.TempDir(), "--mount", "tfl="+t.TempDir())
	if err != nil {
		t.Fatalf("mounted check error = %v; stdout=%s", err, mounted)
	}
}

func TestComputePlanCheckTextPrintsCapabilitiesAndLimits(t *testing.T) {
	planPath, _ := writePlanFixture(t, t.TempDir())
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", planPath,
		"--mount", "shared="+t.TempDir(), "--mount", "tfl="+t.TempDir())
	if err != nil {
		t.Fatalf("check error = %v; stdout=%s", err, stdout)
	}
	for _, want := range []string{"capability sessions:", "capability batch:", "capability outputs:", "limit: no loops"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("text output missing %q:\n%s", want, stdout)
		}
	}
}

func TestComputePlanOutputCannotOverwriteProjectRawSnapshot(t *testing.T) {
	dir := t.TempDir()
	planPath := filepath.Join(dir, "plan.yaml")
	projectPath := filepath.Join(dir, "project.yaml")
	if err := os.WriteFile(filepath.Join(dir, "a.sas"), []byte("%put NOTE: a;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectPath, []byte(`kind: clinical-project
version: 1
name: collision
storage:
  - name: shared
    serverRoot: /pubdata/project/test
raw:
  - name: visits
    storage: shared
    path: raw/visits.csv
    format: csv
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: collision
project: project.yaml
tasks:
  - id: a
    program: {file: a.sas}
    outputs:
      - name: visits
        storage: shared
        path: raw/visits.csv
        verify: reference
`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", planPath, "-o", "json")
	if err == nil || !strings.Contains(stdout, "conflicts with project raw snapshot") {
		t.Fatalf("check error = %v; stdout=%s, want project raw conflict", err, stdout)
	}
}

func TestComputePlanReferenceExampleChecks(t *testing.T) {
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", "examples/plan-reference.yaml", "-o", "json")
	if err != nil {
		t.Fatalf("example check error = %v; stdout=%s", err, stdout)
	}
	var result planCheckResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || len(result.Graph.Levels) != 3 {
		t.Fatalf("result = %#v", result)
	}
	for _, task := range result.Tasks {
		if task.ID == "table" && task.SessionMode != "isolated" {
			t.Fatalf("table session = %#v", task)
		}
	}
}

func TestComputePlanOldWorkflowShapeIsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflow.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nname: old\nsteps:\n  - file: a.sas\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := executeCLI("compute", "plan", "check", "--file", path, "-o", "json")
	if err == nil {
		t.Fatalf("old workflow shape accepted: %s", stdout)
	}
	if !strings.Contains(stdout, "steps") {
		t.Fatalf("error does not name the rejected field: %s", stdout)
	}
}

func TestComputePlanRunSubmitsNothingWhenPreflightFails(t *testing.T) {
	dir := t.TempDir()
	planPath, _ := writePlanFixture(t, dir)
	if err := os.Remove(filepath.Join(dir, "sas", "table.sas")); err != nil {
		t.Fatal(err)
	}
	server, state := newPlanMock(t, planMockOptions{})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"),
		"--mount", "shared="+t.TempDir(), "--mount", "tfl="+t.TempDir())
	if err == nil {
		t.Fatalf("run error = nil, want preflight failure; stdout=%s", stdout)
	}
	requests, submissions, _ := state.count()
	if requests != 0 || len(submissions) != 0 {
		t.Fatalf("preflight failure made %d requests and %d submissions", requests, len(submissions))
	}
}

func TestComputePlanRunReferenceDelivery(t *testing.T) {
	planPath, _ := writePlanFixture(t, t.TempDir())
	// Switch the declared table output to a reference so no mount is needed.
	content, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	content = []byte(strings.Replace(string(content), "path: out/table.pdf", "path: out/table.pdf\n        verify: reference", 1))
	if err := os.WriteFile(planPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	server, state := newPlanMock(t, planMockOptions{})
	artifactDir := filepath.Join(t.TempDir(), "artifacts")
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", artifactDir)
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Status != statusSucceeded {
		t.Fatalf("result = %#v", result)
	}
	if result.Deliverables.Status != planDeliverableReference {
		t.Fatalf("deliverables = %#v, want reference-only", result.Deliverables)
	}
	if !strings.Contains(strings.Join(result.Warnings, " "), "remote references only") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	_, submissions, deleted := state.count()
	if len(submissions) != 4 || deleted != 4 {
		t.Fatalf("submissions = %v, deleted sessions = %d", submissions, deleted)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "manifest.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(artifactDir, "result.json")); err != nil {
		t.Fatalf("result.json missing: %v", err)
	}
}

func TestComputePlanRunVerifiesMountedBytes(t *testing.T) {
	dir := t.TempDir()
	planPath, _ := writePlanFixture(t, dir)
	shared, tfl := t.TempDir(), t.TempDir()
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) {
		switch task {
		case "prepare":
			dir := testMacroValue(t, code, "VIYA_OUTPUT_DIR")
			local := strings.TrimPrefix(dir, "/pubdata/project/test/")
			target := filepath.Join(shared, filepath.FromSlash(local), "analysis.csv")
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(target, []byte("subject_id\nS001\n"), 0o600); err != nil {
				t.Error(err)
			}
		case "table":
			dir := testMacroValue(t, code, "VIYA_OUTPUT_DIR")
			local := strings.TrimPrefix(dir, "/pubdata/project/test/tfl/")
			target := filepath.Join(tfl, filepath.FromSlash(local), "table.pdf")
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(target, []byte("%PDF-1.4\nstartxref\n0\n%%EOF\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"),
		"--mount", "shared="+shared, "--mount", "tfl="+tfl)
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Deliverables.Status != deliverableCollected || result.Deliverables.Collected != 1 {
		t.Fatalf("deliverables = %#v", result.Deliverables)
	}
	if result.Deliverables.Files[0].SHA256 == "" {
		t.Fatalf("deliverable has no byte hash: %#v", result.Deliverables.Files[0])
	}
	for _, task := range result.Tasks {
		if task.ID == "table" && (len(task.Outputs) != 1 || task.Outputs[0].Status != planDeliverableVerified) {
			t.Fatalf("table outputs = %#v", task.Outputs)
		}
		if task.ID == "prepare" && (len(task.Outputs) != 1 || task.Outputs[0].Status != planDeliverableReference) {
			t.Fatalf("intermediate outputs = %#v", task.Outputs)
		}
	}
}

func TestComputePlanRunIsolatesExistingOutputAndUsesNewRunDirectory(t *testing.T) {
	planPath, _ := writePlanFixture(t, t.TempDir())
	shared, tfl := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(tfl, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(tfl, "out", "table.pdf")
	if err := os.WriteFile(stalePath, []byte("%PDF-1.4\nstale\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) {
		switch task {
		case "prepare":
			dir := testMacroValue(t, code, "VIYA_OUTPUT_DIR")
			local := strings.TrimPrefix(dir, "/pubdata/project/test/")
			target := filepath.Join(shared, filepath.FromSlash(local), "analysis.csv")
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(target, []byte("subject_id\nS001\n"), 0o600); err != nil {
				t.Error(err)
			}
		case "table":
			dir := testMacroValue(t, code, "VIYA_OUTPUT_DIR")
			local := strings.TrimPrefix(dir, "/pubdata/project/test/tfl/")
			target := filepath.Join(tfl, filepath.FromSlash(local), "table.pdf")
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(target, []byte("%PDF-1.4\nstartxref\n0\n%%EOF\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}})
	var paths []string
	for attempt := 0; attempt < 2; attempt++ {
		stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
			"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"),
			"--mount", "shared="+shared, "--mount", "tfl="+tfl)
		if err != nil {
			t.Fatalf("run %d error = %v; stdout=%s", attempt, err, stdout)
		}
		var result planRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		for _, task := range result.Tasks {
			if task.ID == "table" && len(task.Outputs) == 1 {
				paths = append(paths, task.Outputs[0].ServerPath)
			}
		}
	}
	if len(paths) != 2 || paths[0] == paths[1] {
		t.Fatalf("run-specific output paths = %v, want two distinct isolated paths", paths)
	}
	content, err := os.ReadFile(stalePath)
	if err != nil || !strings.Contains(string(content), "stale") {
		t.Fatalf("stale template file was modified or removed: %q %v", content, err)
	}
	for _, path := range paths {
		if !strings.Contains(path, "/out/") || path == "/pubdata/project/test/tfl/out/table.pdf" {
			t.Fatalf("output path %q was not placed under a run-specific directory", path)
		}
	}
}

func TestComputePlanFailureBlocksDependentsAndContinuesBranch(t *testing.T) {
	planPath, _ := writePlanFixture(t, t.TempDir())
	shared, tfl := t.TempDir(), t.TempDir()
	server, state := newPlanMock(t, planMockOptions{
		FailTask: func(task string) bool { return task == "table" },
		OnJob: func(task, code, session string) {
			if task == "prepare" {
				dir := testMacroValue(t, code, "VIYA_OUTPUT_DIR")
				local := strings.TrimPrefix(dir, "/pubdata/project/test/")
				target := filepath.Join(shared, filepath.FromSlash(local), "analysis.csv")
				if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(target, []byte("subject_id\nS001\n"), 0o600); err != nil {
					t.Error(err)
				}
			}
		},
	})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"),
		"--mount", "shared="+shared, "--mount", "tfl="+tfl)
	if err == nil {
		t.Fatalf("run error = nil, want task failure; stdout=%s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, task := range result.Tasks {
		statuses[task.ID] = task.Status
	}
	if statuses["table"] != statusFailed {
		t.Fatalf("statuses = %v", statuses)
	}
	if statuses["listing"] != statusSucceeded {
		t.Fatalf("independent branch did not continue: %v", statuses)
	}
	if statuses["qc"] != statusBlocked {
		t.Fatalf("dependent task was not blocked: %v", statuses)
	}
	for _, task := range result.Tasks {
		if task.ID == "qc" && task.JobID != "" {
			t.Fatalf("blocked task has a job: %#v", task)
		}
	}
	_, submissions, _ := state.count()
	if len(submissions) != 3 {
		t.Fatalf("submissions = %v", submissions)
	}
	seen := map[string]bool{}
	for _, id := range submissions {
		seen[id] = true
	}
	for _, want := range []string{"prepare", "table", "listing"} {
		if !seen[want] {
			t.Fatalf("missing submission %s in %v", want, submissions)
		}
	}
	if seen["qc"] {
		t.Fatalf("blocked qc task was submitted: %v", submissions)
	}
	if result.OK || (result.ErrorCode != "plan.task_failed" && result.ErrorCode != "qc.failed") {
		t.Fatalf("result = %#v", result)
	}
}

func TestComputePlanSharedSessionRunsOneJobAtATime(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sas"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, "sas", name+".sas"), []byte("%put NOTE: "+name+";\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: shared
maxParallel: 3
defaults:
  session: work
tasks:
  - id: a
    program: {file: sas/a.sas}
  - id: b
    needs: [a]
    program: {file: sas/b.sas}
  - id: c
    needs: [b]
    program: {file: sas/c.sas}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	server, state := newPlanMock(t, planMockOptions{})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"))
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	_, submissions, _ := state.count()
	if strings.Join(submissions, ",") != "a,b,c" {
		t.Fatalf("submissions = %v", submissions)
	}
	sessions := map[string]struct{}{}
	for _, task := range result.Tasks {
		sessions[task.Session] = struct{}{}
		if task.Session == "" {
			t.Fatalf("task %s has no session", task.ID)
		}
	}
	if len(sessions) != 1 {
		t.Fatalf("shared group used %d sessions: %v", len(sessions), sessions)
	}
}

func TestComputePlanLocalTimeoutKeepsIDsAndDoesNotResubmit(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sas"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sas", "slow.sas"), []byte("%put NOTE: slow;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: slow
maxParallel: 1
tasks:
  - id: slow
    program: {file: sas/slow.sas}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	server, state := newPlanMock(t, planMockOptions{RunningTask: func(string) bool { return true }})
	artifactDir := filepath.Join(t.TempDir(), "artifacts")
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--timeout", "300ms", "--poll-interval", "10ms",
		"--artifact-dir", artifactDir)
	if err == nil {
		t.Fatalf("run error = nil, want local timeout; stdout=%s", stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != statusTimedOut && result.Status != statusCanceled {
		t.Fatalf("status = %q; stdout=%s", result.Status, stdout)
	}
	if len(result.Tasks) != 1 || result.Tasks[0].JobID == "" {
		t.Fatalf("task/job ID was not retained: %#v", result.Tasks)
	}
	_, submissions, deleted := state.count()
	if len(submissions) != 1 {
		t.Fatalf("submissions = %v, want no resubmission", submissions)
	}
	if deleted != 0 {
		t.Fatalf("sessions were deleted after an unverified local stop")
	}
	if !strings.Contains(strings.Join(result.Warnings, " "), "may still be running") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	checkpoint, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "task-slow.json"))
	if err != nil {
		t.Fatalf("submission checkpoint missing: %v", err)
	}
	if !strings.Contains(string(checkpoint), result.Tasks[0].JobID) {
		t.Fatalf("checkpoint does not contain job ID:\n%s", checkpoint)
	}
}

func TestComputePlanDefaultArtifactDirsAreUnique(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sas"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sas", "one.sas"), []byte("%put NOTE: one;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: unique
tasks:
  - id: one
    program: {file: sas/one.sas}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	t.Chdir(work)
	server, _ := newPlanMock(t, planMockOptions{})
	var dirs []string
	for attempt := 0; attempt < 2; attempt++ {
		stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
			"--base-url", server.URL, "--access-token", "t")
		if err != nil {
			t.Fatalf("run %d error = %v; stdout=%s", attempt, err, stdout)
		}
		var result planRunResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if result.ArtifactDir == "" {
			t.Fatalf("run %d did not choose a default artifact directory", attempt)
		}
		dirs = append(dirs, result.ArtifactDir)
	}
	if dirs[0] == dirs[1] {
		t.Fatalf("two runs shared the artifact directory %s", dirs[0])
	}
}

func TestRunPrintLogShowsFailedLog(t *testing.T) {
	server, _ := newPlanMock(t, planMockOptions{FailTask: func(task string) bool { return task == "run" }})
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t",
		"--print-log", "--code", "data _null_; run;")
	if err == nil {
		t.Fatalf("run error = nil, want QC failure; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "ERROR: synthetic failure for task") {
		t.Fatalf("failed run did not print its log:\n%s", stdout)
	}
}

func TestRunWritesSubmissionCheckpoint(t *testing.T) {
	server, _ := newPlanMock(t, planMockOptions{})
	artifactDir := filepath.Join(t.TempDir(), "run-artifacts")
	stdout, _, err := executeCLI("run", "--base-url", server.URL, "--access-token", "t",
		"--artifact-dir", artifactDir, "-o", "json", "--code", "data _null_; run;")
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	checkpoint, err := os.ReadFile(filepath.Join(artifactDir, "checkpoints", "submitted-job.json"))
	if err != nil {
		t.Fatalf("run submission checkpoint missing: %v", err)
	}
	if !strings.Contains(string(checkpoint), "job-1") || !strings.Contains(string(checkpoint), "session-1") {
		t.Fatalf("checkpoint = %s", checkpoint)
	}
}

func TestComputePlanSYSCC4IsWarningNotFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sas"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sas", "warn.sas"), []byte("%put NOTE: warning;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: syscc
tasks:
  - id: warn
    program: {file: sas/warn.sas}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	server, _ := newPlanMock(t, planMockOptions{ConditionCode: func(string) int { return 4 }})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"))
	if err != nil {
		t.Fatalf("SYSCC=4 run failed: %v; stdout=%s", err, stdout)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Status != statusWarning || result.QC.Status != qcPassed {
		t.Fatalf("result = %#v", result)
	}
	if !strings.Contains(strings.Join(result.Tasks[0].Warnings, " "), "SYSCC is 4 (warning)") {
		t.Fatalf("task warnings = %v; qc = %+v", result.Tasks[0].Warnings, result.Tasks[0].QC)
	}
}

func TestComputePlanStorageProgramUsesServerReference(t *testing.T) {
	dir := t.TempDir()
	projectPath := filepath.Join(dir, "project.yaml")
	if err := os.WriteFile(projectPath, []byte(`kind: clinical-project
version: 1
name: ref
storage:
  - name: shared
    serverRoot: /pubdata/project/test
`), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(`kind: compute-plan
version: 1
name: storage-program
tasks:
  - id: run
    program:
      storage: shared
      path: programs/existing.sas
`), 0o600); err != nil {
		t.Fatal(err)
	}
	var submitted string
	server, _ := newPlanMock(t, planMockOptions{OnJob: func(task, code, session string) { submitted = code }})
	stdout, _, err := executeCLI("compute", "plan", "run", "--file", planPath, "-o", "json",
		"--project", projectPath, "--base-url", server.URL, "--access-token", "t", "--artifact-dir", filepath.Join(t.TempDir(), "artifacts"))
	if err != nil {
		t.Fatalf("run error = %v; stdout=%s", err, stdout)
	}
	if !strings.Contains(submitted, `%include "/pubdata/project/test/programs/existing.sas";`) {
		t.Fatalf("submitted code does not reference the server path:\n%s", submitted)
	}
	if strings.Contains(submitted, dir) {
		t.Fatalf("submitted code leaked a local path:\n%s", submitted)
	}
	var result planRunResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Tasks[0].ProgramSHA256 != "" {
		t.Fatalf("reference program has a fabricated hash: %#v", result.Tasks[0])
	}
}

func testMacroValue(t *testing.T, code, name string) string {
	t.Helper()
	prefix := "%let " + name + "=%nrstr("
	index := strings.Index(code, prefix)
	if index < 0 {
		t.Fatalf("macro %s not found in submitted code:\n%s", name, code)
	}
	rest := code[index+len(prefix):]
	end := strings.Index(rest, ");")
	if end < 0 {
		t.Fatalf("macro %s has no closing delimiter in submitted code:\n%s", name, code)
	}
	return rest[:end]
}
