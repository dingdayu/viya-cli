package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func testMacroValue(t *testing.T, code, name string) string {
	t.Helper()
	prefix := `%let ` + name + `=%nrstr(`
	index := strings.Index(code, prefix)
	if index < 0 {
		t.Fatalf("macro %s missing from code:\n%s", name, code)
	}
	rest := code[index+len(prefix):]
	end := strings.Index(rest, ");")
	if end < 0 {
		t.Fatalf("macro %s is not terminated:\n%s", name, code)
	}
	return rest[:end]
}
