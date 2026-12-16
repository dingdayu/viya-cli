package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBinaryBatchCollectionRejectsInvalidAndTimedOutFiles(t *testing.T) {
	binary := buildCLIBinary(t)
	env := []string{"HOME=" + t.TempDir()}

	runCollect := func(t *testing.T, handler func(http.ResponseWriter, *http.Request), timeout, expected string) (string, int) {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/batch/jobs/job-1" {
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"program.log","state":"completed","returnCode":0}`))
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/program.log" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("NOTE: synthetic log\n"))
				return
			}
			handler(w, r)
		}))
		defer server.Close()
		out, _, code := runBinary(t, binary, env,
			"batch", "--base-url", server.URL, "--access-token", "t", "--timeout", timeout, "-o", "json",
			"collect", "--file-set", "fs-1", "--job", "job-1",
			"--artifact-dir", t.TempDir(), "--expect-file", expected)
		return out, code
	}

	t.Run("html", func(t *testing.T) {
		out, code := runCollect(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/batch/jobs/job-1" {
				_, _ = w.Write([]byte(`{"id":"job-1","fileSetId":"fs-1","logFile":"program.log","state":"completed","returnCode":0}`))
				return
			}
			if r.URL.Path == "/batch/fileSets/fs-1/files/program.log" {
				_, _ = w.Write([]byte("NOTE: synthetic log\n"))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<!doctype html><html><body>login</body></html>`))
		}, "2s", "ae.rtf")
		if code == 0 || !strings.Contains(out, `"status": "incomplete"`) || !strings.Contains(out, "HTML") {
			t.Fatalf("code=%d stdout=%s, want HTML collection failure", code, out)
		}
	})

	t.Run("truncated", func(t *testing.T) {
		out, code := runCollect(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("%PDF-1.7\nshort"))
		}, "2s", "ae.rtf")
		if code == 0 || !strings.Contains(out, `"status": "incomplete"`) {
			t.Fatalf("code=%d stdout=%s, want truncated collection failure", code, out)
		}
	})

	t.Run("invalid-pdf", func(t *testing.T) {
		out, code := runCollect(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7\nno end marker"))
		}, "2s", "ae.pdf")
		if code == 0 || !strings.Contains(out, `"status": "incomplete"`) || !strings.Contains(out, "PDF") {
			t.Fatalf("code=%d stdout=%s, want invalid PDF failure", code, out)
		}
	})

	t.Run("invalid-rtf", func(t *testing.T) {
		out, code := runCollect(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/rtf")
			_, _ = w.Write([]byte("not an RTF document"))
		}, "2s", "ae.rtf")
		if code == 0 || !strings.Contains(out, `"status": "incomplete"`) || !strings.Contains(out, "RTF") {
			t.Fatalf("code=%d stdout=%s, want invalid RTF failure", code, out)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		out, code := runCollect(t, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(500 * time.Millisecond)
			_, _ = w.Write([]byte("{\\rtf1\\ansi late}"))
		}, "50ms", "ae.rtf")
		if code == 0 || !strings.Contains(out, `"status": "incomplete"`) {
			t.Fatalf("code=%d stdout=%s, want timeout collection failure", code, out)
		}
	})

	for _, tc := range []struct {
		name, mediaType, contentRange, body string
		status                              int
	}{
		{"html", "text/html", "", "<html>not the expected file</html>", http.StatusOK},
		{"206", "application/rtf", "", "{\\rtf1\\ansi valid fragment}", http.StatusPartialContent},
		{"content-range", "application/rtf", "bytes 0-26/100", "{\\rtf1\\ansi valid fragment}", http.StatusOK},
	} {
		t.Run("run-keeps-file-set-"+tc.name, func(t *testing.T) {
			var deleted atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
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
				case r.Method == http.MethodGet && r.URL.Path == "/batch/fileSets/fs-1/files/ae.rtf":
					w.Header().Set("Content-Type", tc.mediaType)
					if tc.contentRange != "" {
						w.Header().Set("Content-Range", tc.contentRange)
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				case r.Method == http.MethodDelete:
					deleted.Store(true)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer server.Close()
			artifactDir := t.TempDir()
			out, _, code := runBinary(t, binary, env,
				"batch", "--base-url", server.URL, "--access-token", "t", "--timeout", "2s", "-o", "json",
				"run", "--code", "data _null_; run;", "--context-id", "ctx-1",
				"--artifact-dir", artifactDir, "--expect-file", "ae.rtf")
			if code == 0 || deleted.Load() {
				t.Fatalf("code=%d deleted=%t stdout=%s, want kept file set", code, deleted.Load(), out)
			}
			var result batchRunResult
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatalf("decode result: %v; stdout=%s", err, out)
			}
			if !result.FileSetKept || result.FileSetID != "fs-1" || result.JobID != "job-1" ||
				result.Deliverables.Status != deliverableIncomplete {
				t.Fatalf("result = %#v, want kept file set and recovery IDs", result)
			}
			if _, err := os.Stat(filepath.Join(artifactDir, "files", "ae.rtf")); !os.IsNotExist(err) {
				t.Fatalf("unexpected final file, stat error: %v", err)
			}
		})
	}
}

func TestBinaryReportsMismatchAndPendingPreview(t *testing.T) {
	binary := buildCLIBinary(t)
	env := []string{"HOME=" + t.TempDir()}
	specPath := filepath.Join(t.TempDir(), "dashboard.yaml")
	if err := os.WriteFile(specPath, []byte(`version: 1
templateReportId: template-1
name: AE Dashboard
targetFolder: /folders/folders/x
originalDataSource:
  server: cas
  library: Public
  table: ADAE_TEMPLATE
dataSource:
  server: cas
  library: Public
  table: ADAE_SUMMARY
parameters:
  P_VALUE: "0.05"
`), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	t.Run("parameter-mismatch", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1":
				w.Header().Set("ETag", `"t1"`)
				_, _ = w.Write([]byte(`{"id":"template-1","name":"Template"}`))
			case r.Method == http.MethodPut && r.URL.Path == "/visualAnalytics/reports/template-1":
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"resultReportId":"new-1","operations":[{"setParameterValue":{"name":"P_VALUE","value":"0.05"}}]}`))
			case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1":
				_, _ = w.Write([]byte(`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1/content":
				_, _ = w.Write([]byte(`{"dataSources":[{"casResource":{"server":"cas","library":"Public","table":"ADAE_SUMMARY"}}],"parameters":[{"name":"P_VALUE","value":"0.99"}]}`))
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		out, _, code := runBinary(t, binary, env, "va", "--base-url", server.URL, "--access-token", "t", "-o", "json", "create", "--file", specPath)
		if code == 0 {
			t.Fatalf("reports create exit code = 0, want mismatch; stdout=%s", out)
		}
		var result reportCreateResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("decode result: %v; stdout=%s", err, out)
		}
		if result.Verified || result.ReportID != "new-1" || result.BindingStatus != "mismatch" || !strings.Contains(result.Error, "write receipt") {
			t.Fatalf("result = %#v, want parameter mismatch with report ID", result)
		}
	})

	t.Run("unverifiable-readback", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/template-1":
				w.Header().Set("ETag", `"t1"`)
				_, _ = w.Write([]byte(`{"id":"template-1","name":"Template"}`))
			case r.Method == http.MethodPut && r.URL.Path == "/visualAnalytics/reports/template-1":
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"resultReportId":"new-1","operations":[{"setParameterValue":{"name":"P_VALUE","value":"0.05"}}]}`))
			case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1":
				_, _ = w.Write([]byte(`{"id":"new-1","name":"AE Dashboard","parentFolderUri":"/folders/folders/x"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/reports/reports/new-1/content":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"content unavailable"}`))
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
		}))
		defer server.Close()
		out, _, code := runBinary(t, binary, env, "va", "--base-url", server.URL, "--access-token", "t", "-o", "json", "create", "--file", specPath)
		if code == 0 {
			t.Fatalf("reports create exit code = 0, want unverified; stdout=%s", out)
		}
		var result reportCreateResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("decode result: %v; stdout=%s", err, out)
		}
		if result.Verified || result.ReportID != "new-1" || result.BindingStatus != "unverified" || !result.Partial {
			t.Fatalf("result = %#v, want preserved ID and unverified binding", result)
		}
	})

	t.Run("png-signature-only", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
		}))
		defer server.Close()
		outPath := filepath.Join(t.TempDir(), "preview.png")
		out, _, code := runBinary(t, binary, env, "va", "--base-url", server.URL, "--access-token", "t", "-o", "json", "preview", "--id", "r-1", "--format", "png", "--out", outPath)
		if code == 0 {
			t.Fatalf("preview exit code = 0, want incomplete PNG failure; stdout=%s", out)
		}
		if _, err := os.Stat(outPath); !os.IsNotExist(err) {
			t.Fatal("preview wrote a signature-only PNG")
		}
	})

	t.Run("async-pending", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/visualAnalytics/jobs/job-1")
			w.WriteHeader(http.StatusSeeOther)
		}))
		defer server.Close()
		outPath := filepath.Join(t.TempDir(), "preview.png")
		out, _, code := runBinary(t, binary, env, "va", "--base-url", server.URL, "--access-token", "t", "-o", "json", "preview", "--id", "r-1", "--format", "png", "--out", outPath)
		if code == 0 {
			t.Fatalf("preview exit code = 0, want pending failure; stdout=%s", out)
		}
		var result reportPreviewResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("decode result: %v; stdout=%s", err, out)
		}
		if result.Status != "pending" || result.JobID != "job-1" || result.JobLocation == "" {
			t.Fatalf("result = %#v, want pending job reference", result)
		}
		if _, err := os.Stat(outPath); !os.IsNotExist(err) {
			t.Fatal("pending preview wrote a file")
		}
	})
}
