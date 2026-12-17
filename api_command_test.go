package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func clearAPITestEnv(t *testing.T) {
	t.Helper()
	names := []string{
		"VIYA_BASE_URL", "SAS_VIYA_URL", "SAS_SERVICES_ENDPOINT", "SAS_BASE_URL",
		"VIYA_ACCESS_TOKEN", "SAS_ACCESS_TOKEN", "ACCESS_TOKEN",
		"VIYA_CLIENT_SECRET", "SAS_CLIENT_SECRET", "VIYA_PASSWORD", "SAS_PASSWORD",
		"VIYA_CLIENT_ID", "SAS_CLIENT_ID", "VIYA_USERNAME", "SAS_USERNAME", "SAS_USER",
		"SAS_CLI_PROFILE", "VIYA_PROFILE", "SAS_PROFILE",
	}
	for _, name := range names {
		t.Setenv(name, "")
	}
}

func apiTestExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr exitError
	if errors.As(err, &exitErr) {
		return exitErr.code
	}
	var usage usageError
	if errors.As(err, &usage) {
		return 2
	}
	var auth authError
	if errors.As(err, &auth) {
		return 3
	}
	return 1
}

func executeAPICLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	stdout, stderr, err := executeCLI(append([]string{"api"}, args...)...)
	return stdout, stderr, apiTestExitCode(err)
}

func TestAPIQueryDefaultsPrefixAndEncoding(t *testing.T) {
	clearAPITestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.Method, http.MethodGet; got != want {
			t.Errorf("method = %q, want %q", got, want)
		}
		if got, want := r.RequestURI, `/tenant-a/reports/reports?existing=a%2Fb&limit=20&filter=eq%28name%2C%22Example+report%22%29&limit=30&flag=true&none=null&padded=007`; got != want {
			t.Errorf("RequestURI = %q, want %q", got, want)
		}
		if got, want := r.Header.Get("Authorization"), "Bearer test-token"; got != want {
			t.Errorf("Authorization = %q, want %q", got, want)
		}
		if got := r.Header.Values("Accept"); len(got) != 1 || got[0] != "*/*" {
			t.Errorf("Accept = %#v, want default */*", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"count":0,"items":[]}`))
	}))
	defer server.Close()

	stdout, stderr, code := executeAPICLI(t,
		"reports/reports?existing=a%2Fb",
		"--base-url", server.URL+"/tenant-a", "--access-token", "test-token",
		"-X", "GET",
		"-F", "limit=20",
		"-f", `filter=eq(name,"Example report")`,
		"-F", "limit=30",
		"-F", "flag=true",
		"-F", "none=null",
		"-F", "padded=007",
	)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %s", code, stderr)
	}
	if got, want := stdout, `{"count":0,"items":[]}`; got != want {
		t.Fatalf("stdout = %q, want raw response %q", got, want)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
}

func TestAPIEndpointEncodingMethodsAndNoBody(t *testing.T) {
	clearAPITestEnv(t)
	t.Run("preserves endpoint percent encoding", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got, want := r.Method, http.MethodGet; got != want {
				t.Errorf("method = %q, want %q", got, want)
			}
			if got, want := r.RequestURI, `/files/files/a%2Fb%20c?raw=%2F`; got != want {
				t.Errorf("RequestURI = %q, want %q", got, want)
			}
			_, _ = w.Write([]byte("ok"))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "files/files/a%2Fb%20c?raw=%2F", "--base-url", server.URL, "--access-token", "t")
		if code != 0 || stdout != "ok" {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("explicit POST without fields has no body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("method = %q, want POST", r.Method)
			}
			body, _ := io.ReadAll(r.Body)
			if len(body) != 0 {
				t.Errorf("body = %q, want empty", body)
			}
			if got := r.Header.Get("Content-Type"); got != "" {
				t.Errorf("Content-Type = %q, want empty", got)
			}
			if got := r.Header.Get("Accept"); got != "*/*" {
				t.Errorf("Accept = %q, want */*", got)
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "reports/reports", "--base-url", server.URL, "--access-token", "t", "-X", "POST")
		if code != 0 || stdout != "" {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("explicit method overrides field inference and normalizes case", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut {
				t.Errorf("method = %q, want PUT", r.Method)
			}
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"name":"x"}` {
				t.Errorf("body = %q", body)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()
		_, stderr, code := executeAPICLI(t, "items/one", "--base-url", server.URL, "--access-token", "t", "-X", "put", "-f", "name=x")
		if code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("HEAD has no response body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodHead {
				t.Errorf("method = %q, want HEAD", r.Method)
			}
			w.Header().Set("X-Test", "yes")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ignored"))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "files/files/one", "--base-url", server.URL, "--access-token", "t", "-X", "HEAD")
		if code != 0 || stdout != "" {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestAPIJSONFieldsStructuredTypesAndFiles(t *testing.T) {
	clearAPITestEnv(t)
	dir := t.TempDir()
	valueFile := filepath.Join(dir, "value.txt")
	if err := os.WriteFile(valueFile, []byte("123"), 0o600); err != nil {
		t.Fatalf("write field file: %v", err)
	}
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	_, stderr, code := executeAPICLI(t,
		"items", "--base-url", server.URL, "--access-token", "t",
		"-F", "enabled=true",
		"-F", "disabled=false",
		"-F", "empty=null",
		"-F", "count=20",
		"-F", "big=9007199254740993",
		"-F", "text=001",
		"-f", "raw=true",
		"-f", "note=a=b",
		"-F", "fromfile=@"+valueFile,
		"-F", "user[name]=Alice",
		"-F", "user[role]=admin",
		"-F", "tags[]=one",
		"-f", "tags[]=two",
		"-F", "emptyList[]",
	)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q body=%s", code, stderr, gotBody)
	}
	if !bytes.Contains(gotBody, []byte("9007199254740993")) {
		t.Fatalf("body lost integer precision: %s", gotBody)
	}
	decoder := json.NewDecoder(bytes.NewReader(gotBody))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode body %s: %v", gotBody, err)
	}
	checks := map[string]any{
		"enabled": true, "disabled": false, "empty": nil,
		"text": "001", "raw": "true", "note": "a=b", "fromfile": "123",
	}
	for key, want := range checks {
		if got := decoded[key]; got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
	if got := decoded["count"]; got != json.Number("20") {
		t.Errorf("count = %#v, want json.Number(20)", got)
	}
	if got := decoded["big"]; got != json.Number("9007199254740993") {
		t.Errorf("big = %#v, want exact integer", got)
	}
	user, ok := decoded["user"].(map[string]any)
	if !ok || user["name"] != "Alice" || user["role"] != "admin" {
		t.Errorf("user = %#v", decoded["user"])
	}
	tags, ok := decoded["tags"].([]any)
	if !ok || len(tags) != 2 || tags[0] != "one" || tags[1] != "two" {
		t.Errorf("tags = %#v", decoded["tags"])
	}
	emptyList, ok := decoded["emptyList"].([]any)
	if !ok || len(emptyList) != 0 {
		t.Errorf("emptyList = %#v", decoded["emptyList"])
	}
}

func TestAPIInvalidLocalInputsNeverRequest(t *testing.T) {
	clearAPITestEnv(t)
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	base := []string{"--base-url", server.URL, "--access-token", "t"}
	cases := []struct {
		name string
		args []string
	}{
		{"duplicate scalar", append(base, "items", "-F", "a=1", "-F", "a=2")},
		{"empty array mixed with element", append(base, "items", "-F", "a[]=1", "-F", "a[]")},
		{"empty array declared after element", append(base, "items", "-F", "a[]", "-F", "a[]=1")},
		{"empty array repeated", append(base, "items", "-F", "a[]", "-F", "a[]")},
		{"scalar and object conflict", append(base, "items", "-F", "a=1", "-F", "a[b]=2")},
		{"duplicate object key", append(base, "items", "-F", "a[b]=1", "-F", "a[b]=2")},
		{"malformed object key", append(base, "items", "-F", "a[b=1")},
		{"unmatched closing bracket", append(base, "items", "-F", "a]=1")},
		{"missing field file", append(base, "items", "-F", "a=@"+filepath.Join(t.TempDir(), "missing"))},
		{"input with explicit GET", append(base, "items", "-X", "GET", "--input", "-")},
		{"stdin used twice", append(base, "items", "--input", "-", "-F", "a=@-")},
		{"forbidden authorization header", append(base, "items", "-H", "Authorization: Bearer other")},
		{"forbidden host header", append(base, "items", "-H", "Host: evil.example")},
		{"newline in header", append(base, "items", "-H", "X-Test: a\nb")},
		{"unsupported method", append(base, "items", "-X", "TRACE")},
		{"full URL endpoint", append(base, "https://evil.example/items")},
		{"network path endpoint", append(base, "//evil.example/items")},
		{"fragment endpoint", append(base, "items#frag")},
		{"path traversal endpoint", append(base, "items/../secret")},
		{"encoded path traversal endpoint", append(base, "items/%2e%2e/secret")},
		{"backslash endpoint", append(base, "items\\secret")},
		{"paginate with inferred POST", append(base, "items", "-F", "a=1", "--paginate")},
		{"paginate with input", append(base, "items", "-X", "POST", "--input", "-", "--paginate")},
		{"paginate with include", append(base, "items", "-X", "GET", "--paginate", "--include")},
		{"slurp without paginate", append(base, "items", "-X", "GET", "--slurp")},
		{"max pages without paginate", append(base, "items", "-X", "GET", "--max-pages", "2")},
		{"max pages zero", append(base, "items", "-X", "GET", "--paginate", "--max-pages", "0")},
		{"jq and template", append(base, "items", "-X", "GET", "--jq", ".", "--template", "{{.}}")},
		{"jq with include", append(base, "items", "-X", "GET", "--jq", ".", "--include")},
		{"jq with silent", append(base, "items", "-X", "GET", "--jq", ".", "--silent")},
		{"slurp with silent", append(base, "items", "-X", "GET", "--paginate", "--slurp", "--silent")},
		{"slurp with jq", append(base, "items", "-X", "GET", "--paginate", "--slurp", "--jq", ".")},
		{"invalid jq syntax", append(base, "items", "-X", "GET", "--jq", ".[")},
		{"invalid template syntax", append(base, "items", "-X", "GET", "--template", "{{.x")},
		{"missing endpoint arg", base},
		{"extra endpoint arg", append(base, "items", "extra")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, code := executeAPICLI(t, tc.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr=%q", code, stderr)
			}
			if strings.TrimSpace(stderr) == "" {
				t.Fatal("stderr is empty, want local error message")
			}
		})
	}
	if got := atomic.LoadInt32(&requests); got != 0 {
		t.Fatalf("server received %d requests for invalid local input, want 0", got)
	}
}

func TestAPIBinaryRoundTripAndInputStreaming(t *testing.T) {
	clearAPITestEnv(t)
	binaryData := []byte{0x00, 0xff, 0x1b, 'a', '\n', 0xfe, 'b'}

	t.Run("raw response bytes are unchanged", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(binaryData)
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "files/files/one/content", "--base-url", server.URL, "--access-token", "t")
		if code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		if !bytes.Equal([]byte(stdout), binaryData) {
			t.Fatalf("stdout = %v, want %v", []byte(stdout), binaryData)
		}
	})

	t.Run("stdin input is streamed as complete body without content type inference", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("method = %q, want POST", r.Method)
			}
			if got := r.Header.Get("Content-Type"); got != "" {
				t.Errorf("Content-Type = %q, want none", got)
			}
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(body, binaryData) {
				t.Errorf("request body = %v, want %v", body, binaryData)
			}
			_, _ = w.Write(binaryData)
		}))
		defer server.Close()
		stdout, stderr, err := executeCLIWithStdin(string(binaryData), "api", "upload", "--base-url", server.URL, "--access-token", "t", "--input", "-")
		if code := apiTestExitCode(err); code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		if !bytes.Equal([]byte(stdout), binaryData) {
			t.Fatalf("stdout = %v, want binary echo", []byte(stdout))
		}
	})

	t.Run("file input with fields uses query and raw body", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "payload.bin")
		if err := os.WriteFile(file, binaryData, 0o600); err != nil {
			t.Fatalf("write payload: %v", err)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut {
				t.Errorf("method = %q, want PUT", r.Method)
			}
			if got, want := r.RequestURI, "/upload?mode=raw"; got != want {
				t.Errorf("RequestURI = %q, want %q", got, want)
			}
			if got := r.Header.Get("Content-Type"); got != "" {
				t.Errorf("Content-Type = %q, want none", got)
			}
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(body, binaryData) {
				t.Errorf("request body = %v, want %v", body, binaryData)
			}
			_, _ = w.Write([]byte("done"))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "upload", "--base-url", server.URL, "--access-token", "t", "-X", "PUT", "--input", file, "-f", "mode=raw")
		if code != 0 || stdout != "done" {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestAPIIncludeSilentHeadersAndStatuses(t *testing.T) {
	clearAPITestEnv(t)
	var lastHeaders http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastHeaders = r.Header.Clone()
		switch r.URL.Path {
		case "/status/401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized-body"))
		case "/status/403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("forbidden-body"))
		case "/status/404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"missing"}`))
		case "/status/500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("server-error-body"))
		default:
			w.Header().Set("Set-Cookie", "session=secret-cookie")
			w.Header().Set("Authorization", "Bearer response-secret")
			w.Header().Set("X-Visible", "yes")
			_, _ = w.Write([]byte("hello"))
		}
	}))
	defer server.Close()

	stdout, stderr, code := executeAPICLI(t, "files/files/one", "--base-url", server.URL, "--access-token", "t", "-i")
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "HTTP/1.1 200 OK\r\n") || !strings.Contains(stdout, "X-Visible: yes\r\n") || !strings.HasSuffix(stdout, "\r\n\r\nhello") {
		t.Fatalf("include output = %q", stdout)
	}
	if strings.Contains(stdout, "secret-cookie") || strings.Contains(stdout, "response-secret") {
		t.Fatalf("include leaked sensitive response header: %q", stdout)
	}

	stdout, _, code = executeAPICLI(t, "files/files/one", "--base-url", server.URL, "--access-token", "t", "-i", "--silent")
	if code != 0 || !strings.Contains(stdout, "HTTP/1.1 200 OK") || strings.Contains(stdout, "hello") {
		t.Fatalf("include silent code=%d stdout=%q", code, stdout)
	}
	stdout, _, code = executeAPICLI(t, "files/files/one", "--base-url", server.URL, "--access-token", "t", "--silent")
	if code != 0 || stdout != "" {
		t.Fatalf("silent code=%d stdout=%q", code, stdout)
	}

	_, stderr, code = executeAPICLI(t,
		"files/files/one", "--base-url", server.URL, "--access-token", "t",
		"-H", "Accept: application/vnd.sas.collection+json",
		"-H", "Accept-Item: field=name",
		"-H", "X-Custom: a:b",
	)
	if code != 0 {
		t.Fatalf("custom headers code=%d stderr=%q", code, stderr)
	}
	if got := lastHeaders.Values("Accept"); len(got) != 1 || got[0] != "application/vnd.sas.collection+json" {
		t.Errorf("Accept headers = %#v", got)
	}
	if got := lastHeaders.Get("Accept-Item"); got != "field=name" {
		t.Errorf("Accept-Item = %q", got)
	}
	if got := lastHeaders.Get("X-Custom"); got != "a:b" {
		t.Errorf("X-Custom = %q", got)
	}

	stdout, stderr, code = executeAPICLI(t, "status/404", "--base-url", server.URL, "--access-token", "t")
	if code != 1 || stdout != `{"message":"missing"}` || !strings.Contains(stderr, "HTTP 404") {
		t.Fatalf("404 code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = executeAPICLI(t, "status/404", "--base-url", server.URL, "--access-token", "t", "--silent")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "HTTP 404") {
		t.Fatalf("404 silent code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, path := range []string{"status/401", "status/403"} {
		_, stderr, code = executeAPICLI(t, path, "--base-url", server.URL, "--access-token", "t", "--silent")
		if code != 3 || !strings.Contains(stderr, "HTTP ") {
			t.Fatalf("%s code=%d stderr=%q, want 3", path, code, stderr)
		}
	}
	_, stderr, code = executeAPICLI(t, "status/500", "--base-url", server.URL, "--access-token", "t", "--silent")
	if code != 1 || !strings.Contains(stderr, "HTTP 500") {
		t.Fatalf("500 code=%d stderr=%q", code, stderr)
	}
}

func TestAPIAuthProfileCAOAuthAndRedirectBoundaries(t *testing.T) {
	clearAPITestEnv(t)
	t.Run("reads official profile cache and sends cached bearer", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer profile-token" {
				t.Errorf("Authorization = %q", got)
			}
			_, _ = w.Write([]byte(`{"profile":true}`))
		}))
		defer server.Close()
		dir := t.TempDir()
		writeOfficialProfileCache(t, dir, fmt.Sprintf(`{"clinical":{"sas-endpoint":%q,"access-token":"profile-token","expiry":"2099-01-01T00:00:00Z"}}`, server.URL))
		stdout, stderr, code := executeAPICLI(t, "reports/reports", "--profile", "clinical", "--sas-config-dir", dir, "-X", "GET")
		if code != 0 || stdout != `{"profile":true}` {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("CA and OAuth apply to TLS token and API requests", func(t *testing.T) {
		var tokenCalls, apiCalls int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/SASLogon/oauth/token":
				atomic.AddInt32(&tokenCalls, 1)
				user, pass, ok := r.BasicAuth()
				if !ok || user != "client" || pass != "secret" {
					t.Errorf("token basic auth = %q/%q ok=%v", user, pass, ok)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"oauth-token","token_type":"Bearer","expires_in":3600}`))
			case "/data":
				atomic.AddInt32(&apiCalls, 1)
				if got := r.Header.Get("Authorization"); got != "Bearer oauth-token" {
					t.Errorf("Authorization = %q", got)
				}
				_, _ = w.Write([]byte(`{"tls":true}`))
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		defer server.Close()
		caPath := filepath.Join(t.TempDir(), "ca.pem")
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
		if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
			t.Fatalf("write CA: %v", err)
		}
		stdout, stderr, code := executeAPICLI(t,
			"data", "--base-url", server.URL, "--client-id", "client", "--client-secret", "secret",
			"--ca-cert", caPath, "--timeout", "5s",
		)
		if code != 0 || stdout != `{"tls":true}` {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if atomic.LoadInt32(&tokenCalls) != 1 || atomic.LoadInt32(&apiCalls) != 1 {
			t.Fatalf("tokenCalls=%d apiCalls=%d, want 1 and 1", tokenCalls, apiCalls)
		}
	})

	t.Run("OAuth redirects are not followed and body is not echoed", func(t *testing.T) {
		var tokenCalls, redirectCalls, apiCalls int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/SASLogon/oauth/token":
				atomic.AddInt32(&tokenCalls, 1)
				w.Header().Set("Location", "/oauth-redirect-target")
				w.WriteHeader(http.StatusFound)
				_, _ = w.Write([]byte("oauth-redirect-secret-body"))
			case "/oauth-redirect-target":
				atomic.AddInt32(&redirectCalls, 1)
				_, _ = w.Write([]byte(`{"access_token":"redirected"}`))
			case "/data":
				atomic.AddInt32(&apiCalls, 1)
				_, _ = w.Write([]byte(`{}`))
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		defer server.Close()
		_, stderr, code := executeAPICLI(t, "data", "--base-url", server.URL, "--client-id", "client", "--client-secret", "secret")
		if code != 3 || !strings.Contains(stderr, "authentication failed") {
			t.Fatalf("code=%d stderr=%q, want auth failure 3", code, stderr)
		}
		if strings.Contains(stderr, "oauth-redirect-secret-body") || strings.Contains(stderr, "redirected") {
			t.Fatalf("stderr leaked OAuth response: %q", stderr)
		}
		if atomic.LoadInt32(&tokenCalls) == 0 || atomic.LoadInt32(&redirectCalls) != 0 || atomic.LoadInt32(&apiCalls) != 0 {
			t.Fatalf("token=%d redirect=%d api=%d, want token attempted and no redirect/api request", tokenCalls, redirectCalls, apiCalls)
		}
	})

	t.Run("service redirects are not followed", func(t *testing.T) {
		var targetCalls int32
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/start":
				w.Header().Set("Location", server.URL+"/redirect-target")
				w.WriteHeader(http.StatusFound)
				_, _ = w.Write([]byte("redirect-body"))
			case "/redirect-target":
				atomic.AddInt32(&targetCalls, 1)
				_, _ = w.Write([]byte("should-not-be-read"))
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "start", "--base-url", server.URL, "--access-token", "t")
		if code != 1 || stdout != "redirect-body" || !strings.Contains(stderr, "HTTP 302") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if atomic.LoadInt32(&targetCalls) != 0 {
			t.Fatalf("redirect target received %d requests, want 0", targetCalls)
		}
	})

	t.Run("expired cached token fails before any request", func(t *testing.T) {
		var requests int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&requests, 1)
		}))
		defer server.Close()
		dir := t.TempDir()
		writeOfficialProfileCache(t, dir, fmt.Sprintf(`{"Default":{"sas-endpoint":%q,"access-token":"old","expiry":"2000-01-01T00:00:00Z"}}`, server.URL))
		_, stderr, code := executeAPICLI(t, "data", "--sas-config-dir", dir)
		if code != 3 || !strings.Contains(stderr, "expired") {
			t.Fatalf("code=%d stderr=%q, want expired auth failure", code, stderr)
		}
		if atomic.LoadInt32(&requests) != 0 {
			t.Fatalf("expired token made %d requests", requests)
		}
	})
}

func TestAPIPaginationLinksPageLimitsAndFailures(t *testing.T) {
	clearAPITestEnv(t)

	t.Run("body href and uri links preserve complete pages and slurp", func(t *testing.T) {
		var requested []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested = append(requested, r.RequestURI)
			if got := r.Header.Get("Authorization"); got != "Bearer t" {
				t.Errorf("Authorization = %q", got)
			}
			w.Header().Set("Content-Type", "application/vnd.sas.collection+json;version=2")
			switch r.URL.RawQuery {
			case "limit=2":
				_, _ = w.Write([]byte("{\n  \"count\": 3,\n  \"start\": 0,\n  \"limit\": 2,\n  \"items\": [{\"id\":\"a\"},{\"id\":\"b\"}],\n  \"links\": [{\"rel\":\"next\",\"method\":\"GET\",\"href\":\"/tenant-a/reports/reports?start=2&limit=2\"}]\n}"))
			case "start=2&limit=2":
				_, _ = w.Write([]byte(`{"count":3,"start":2,"limit":2,"items":[{"id":"c"}],"links":[{"rel":"next","uri":"?start=4&limit=2"}]}`))
			case "start=4&limit=2":
				_, _ = w.Write([]byte(`{"count":3,"start":4,"limit":2,"items":[],"meta":{"done":true}}`))
			default:
				t.Errorf("unexpected query %q", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
			}
		}))
		defer server.Close()

		base := []string{"--base-url", server.URL + "/tenant-a", "--access-token", "t", "-X", "GET"}
		stdout, stderr, code := executeAPICLI(t, append([]string{"reports/reports", "-F", "limit=2", "--paginate"}, base...)...)
		if code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("page lines = %d, stdout=%q", len(lines), stdout)
		}
		for i, line := range lines {
			var page map[string]any
			if err := json.Unmarshal([]byte(line), &page); err != nil {
				t.Fatalf("page %d is not compact JSON: %v; %q", i+1, err, line)
			}
			if _, ok := page["items"]; !ok {
				t.Fatalf("page %d lost items: %s", i+1, line)
			}
		}
		if strings.Join(requested, ",") != "/tenant-a/reports/reports?limit=2,/tenant-a/reports/reports?start=2&limit=2,/tenant-a/reports/reports?start=4&limit=2" {
			t.Fatalf("requested = %#v", requested)
		}

		requested = nil
		stdout, stderr, code = executeAPICLI(t, append([]string{"reports/reports", "-F", "limit=2", "--paginate", "--slurp"}, base...)...)
		if code != 0 {
			t.Fatalf("slurp code=%d stderr=%q", code, stderr)
		}
		var pages []map[string]any
		if err := json.Unmarshal([]byte(stdout), &pages); err != nil {
			t.Fatalf("slurp output is not a JSON array: %v; %q", err, stdout)
		}
		if len(pages) != 3 {
			t.Fatalf("slurp pages = %d, want 3", len(pages))
		}
		items0, _ := pages[0]["items"].([]any)
		if len(items0) != 2 {
			t.Fatalf("slurp page 0 items = %#v, want complete page", pages[0]["items"])
		}
		if _, ok := pages[2]["meta"]; !ok {
			t.Fatalf("slurp page 2 lost metadata: %#v", pages[2])
		}
	})

	t.Run("HTTP Link fallback and body link precedence", func(t *testing.T) {
		var requested []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested = append(requested, r.URL.Path+"?"+r.URL.RawQuery)
			switch r.URL.Path {
			case "/tenant-a/items":
				w.Header().Set("Link", `</tenant-a/items/page2>; rel="prev", </tenant-a/items/page2>; rel="next"`)
				_, _ = w.Write([]byte(`{"items":[{"id":"1"}]}`))
			case "/tenant-a/items/page2":
				_, _ = w.Write([]byte(`{"items":[{"id":"2"}]}`))
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items?limit=1", "--base-url", server.URL+"/tenant-a", "--access-token", "t", "-X", "GET", "-F", "limit=1", "--paginate")
		if code != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if got, want := strings.Join(requested, ","), "/tenant-a/items?limit=1&limit=1,/tenant-a/items/page2?"; got != want {
			t.Fatalf("requested = %q, want %q", got, want)
		}

		requested = nil
		server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested = append(requested, r.URL.Path+"?"+r.URL.RawQuery)
			switch r.URL.Path {
			case "/tenant-a/items":
				w.Header().Set("Link", `</tenant-a/wrong-header-link>; rel="next"`)
				_, _ = w.Write([]byte(`{"items":[],"links":[{"rel":"next","href":"/tenant-a/body-next"}]}`))
			case "/tenant-a/body-next":
				_, _ = w.Write([]byte(`{"items":[],"done":true}`))
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		defer server2.Close()
		_, stderr, code = executeAPICLI(t, "items", "--base-url", server2.URL+"/tenant-a", "--access-token", "t", "-X", "GET", "--paginate")
		if code != 0 {
			t.Fatalf("body precedence code=%d stderr=%q", code, stderr)
		}
		if got, want := strings.Join(requested, ","), "/tenant-a/items?,/tenant-a/body-next?"; got != want {
			t.Fatalf("requested = %q, want %q", got, want)
		}
	})

	t.Run("max pages stops without requesting the next page", func(t *testing.T) {
		var requests int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&requests, 1)
			w.Header().Set("Link", fmt.Sprintf(`</items?page=%d>; rel="next"`, n+1))
			_, _ = fmt.Fprintf(w, `{"items":[{"n":%d}]}`, n)
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--max-pages", "2")
		if code != 1 || !strings.Contains(stderr, "maximum pages") || !strings.Contains(stderr, "page 2") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if got := atomic.LoadInt32(&requests); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
		if lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n"); len(lines) != 2 {
			t.Fatalf("stdout lines = %d, want 2; %q", len(lines), stdout)
		}

		requests = 0
		stdout, stderr, code = executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--max-pages", "1")
		if code != 1 || !strings.Contains(stderr, "maximum pages") || atomic.LoadInt32(&requests) != 1 {
			t.Fatalf("max 1 code=%d requests=%d stderr=%q", code, requests, stderr)
		}
		if lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n"); len(lines) != 1 {
			t.Fatalf("max 1 stdout = %q, want one page", stdout)
		}
	})

	t.Run("loop is rejected before repeating a request", func(t *testing.T) {
		var requests int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&requests, 1)
			if r.URL.RawQuery == "" {
				_, _ = w.Write([]byte(`{"items":[1],"links":[{"rel":"next","href":"?page=2"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"items":[2],"links":[{"rel":"next","href":"/items"}]}`))
			}
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate")
		if code != 1 || !strings.Contains(stderr, "repeats") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if got := atomic.LoadInt32(&requests); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
		if strings.Count(stdout, "\n") != 2 {
			t.Fatalf("partial stdout = %q, want two pages", stdout)
		}
	})

	t.Run("unsafe multiple and non-GET next links never request outside target", func(t *testing.T) {
		var evilCalls, outsideCalls, nextCalls int32
		evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&evilCalls, 1)
		}))
		defer evil.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/tenant-a/outside":
				atomic.AddInt32(&outsideCalls, 1)
				_, _ = w.Write([]byte(`{}`))
			case "/tenant-a/next":
				atomic.AddInt32(&nextCalls, 1)
				_, _ = w.Write([]byte(`{}`))
			default:
				_, _ = fmt.Fprintf(w, `{"items":[],"links":[%s]}`, map[string]string{
					"cross":    `{"rel":"next","href":"` + evil.URL + `/steal"}`,
					"outside":  `{"rel":"next","href":"/outside"}`,
					"userinfo": `{"rel":"next","href":"http://user:pass@127.0.0.1/tenant-a/x"}`,
					"fragment": `{"rel":"next","href":"/tenant-a/x#frag"}`,
					"multiple": `{"rel":"next","href":"/tenant-a/next"},{"rel":"next","href":"/tenant-a/other"}`,
					"method":   `{"rel":"next","method":"POST","href":"/tenant-a/next"}`,
				}[routesKey(r.URL.Query().Get("case"))])
			}
		}))
		defer server.Close()

		for _, name := range []string{"cross", "outside", "userinfo", "fragment", "multiple", "method"} {
			_, stderr, code := executeAPICLI(t, "items?case="+name, "--base-url", server.URL+"/tenant-a", "--access-token", "t", "-X", "GET", "--paginate")
			if code != 1 || strings.TrimSpace(stderr) == "" {
				t.Fatalf("%s code=%d stderr=%q, want pagination failure", name, code, stderr)
			}
		}
		if atomic.LoadInt32(&evilCalls) != 0 || atomic.LoadInt32(&outsideCalls) != 0 || atomic.LoadInt32(&nextCalls) != 0 {
			t.Fatalf("unsafe targets were requested: evil=%d outside=%d next=%d", evilCalls, outsideCalls, nextCalls)
		}
	})

	t.Run("failed second page does not mix its body into page output", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/items" {
				w.Header().Set("Link", `</items/second>; rel="next"`)
				_, _ = w.Write([]byte(`{"items":[1]}`))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("error-secret-page2"))
		}))
		defer server.Close()

		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate")
		if code != 1 || strings.Contains(stdout, "error-secret-page2") || strings.Contains(stderr, "error-secret-page2") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if got, want := stdout, "{\"items\":[1]}\n"; got != want {
			t.Fatalf("stdout = %q, want only first page %q", got, want)
		}
		if !strings.Contains(stderr, "page 2") || !strings.Contains(stderr, "HTTP 500") {
			t.Fatalf("stderr = %q", stderr)
		}

		stdout, stderr, code = executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--slurp")
		if code != 1 || strings.Contains(stdout, "error-secret-page2") {
			t.Fatalf("slurp failure code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		var closed []any
		if err := json.Unmarshal([]byte(stdout), &closed); err == nil {
			t.Fatalf("failed slurp output must not be a closed JSON array: %q", stdout)
		}
	})

	t.Run("silent paginate still validates every page", func(t *testing.T) {
		var requests int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&requests, 1)
			if n == 1 {
				w.Header().Set("Link", `</items?page=2>; rel="next"`)
				_, _ = w.Write([]byte(`{"items":[1]}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--silent")
		if code != 3 || stdout != "" || !strings.Contains(stderr, "page 2") || !strings.Contains(stderr, "HTTP 401") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if atomic.LoadInt32(&requests) != 2 {
			t.Fatalf("requests = %d, want 2", requests)
		}
	})

	t.Run("invalid page JSON fails without output", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not-json`))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate")
		if code != 1 || stdout != "" || !strings.Contains(stderr, "page 1") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func routesKey(value string) string { return value }

func TestAPIFormattingJQAndTemplate(t *testing.T) {
	clearAPITestEnv(t)
	var requests int32
	payload := `{"count":2,"items":[{"name":"Alice","n":1},{"name":"Bob","n":2}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		switch r.URL.Path {
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		case "/invalid":
			_, _ = w.Write([]byte(`{not json`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload))
		}
	}))
	defer server.Close()
	base := []string{"--base-url", server.URL, "--access-token", "t"}

	stdout, stderr, code := executeAPICLI(t, append([]string{"items", "--jq", ".items[].name"}, base...)...)
	if code != 0 || stdout != "Alice\nBob\n" {
		t.Fatalf("jq scalar code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = executeAPICLI(t, append([]string{"items", "--jq", "{names: [.items[].name], total: .count}"}, base...)...)
	if code != 0 {
		t.Fatalf("jq object code=%d stderr=%q", code, stderr)
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &object); err != nil || object["total"] != float64(2) {
		t.Fatalf("jq object stdout=%q err=%v", stdout, err)
	}

	stdout, stderr, code = executeAPICLI(t, append([]string{"items", "--template", `{{range .items}}{{.name}}{{"\n"}}{{end}}`}, base...)...)
	if code != 0 || stdout != "Alice\nBob\n" {
		t.Fatalf("template code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = executeAPICLI(t, append([]string{"items", "--template", "{{.count}}"}, base...)...)
	if code != 0 || stdout != "2" {
		t.Fatalf("template scalar code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	before := atomic.LoadInt32(&requests)
	_, stderr, code = executeAPICLI(t, append([]string{"items", "--jq", ".["}, base...)...)
	if code != 2 || atomic.LoadInt32(&requests) != before {
		t.Fatalf("jq syntax code=%d requests=%d stderr=%q", code, requests, stderr)
	}
	_, stderr, code = executeAPICLI(t, append([]string{"items", "--template", "{{.x"}, base...)...)
	if code != 2 || atomic.LoadInt32(&requests) != before {
		t.Fatalf("template syntax code=%d requests=%d stderr=%q", code, requests, stderr)
	}

	stdout, stderr, code = executeAPICLI(t, append([]string{"items", "--jq", ".missing[]"}, base...)...)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "jq") {
		t.Fatalf("jq runtime code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.Contains(stderr, "Alice") || strings.Contains(stderr, "Bob") {
		t.Fatalf("jq failure leaked response body: %q", stderr)
	}
	stdout, stderr, code = executeAPICLI(t, append([]string{"items", "--template", "{{index .items 99}}"}, base...)...)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "template") {
		t.Fatalf("template runtime code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = executeAPICLI(t, append([]string{"empty", "--jq", "."}, base...)...)
	if code != 0 || stdout != "" {
		t.Fatalf("empty body format code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = executeAPICLI(t, append([]string{"invalid", "--jq", "."}, base...)...)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "JSON") {
		t.Fatalf("invalid JSON format code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestAPIPaginatedFormattingPerPage(t *testing.T) {
	clearAPITestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "" {
			w.Header().Set("Link", `</items?page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"items":[{"name":"first"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"name":"second"},{"name":"third"}]}`))
	}))
	defer server.Close()

	stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--jq", ".items[].name")
	if code != 0 || stdout != "first\nsecond\nthird\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--template", `{{range .items}}{{.name}},{{end}}`)
	if code != 0 || stdout != "first,second,third," {
		t.Fatalf("template paginated code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestAPIPageReadSizeLimit(t *testing.T) {
	data, err := readAPIPageBodyLimit(strings.NewReader("12345"), 5)
	if err != nil || string(data) != "12345" {
		t.Fatalf("exact limit data=%q err=%v", data, err)
	}
	if _, err := readAPIPageBodyLimit(strings.NewReader("123456"), 5); !errors.Is(err, errAPIPageTooLarge) {
		t.Fatalf("over limit error = %v, want errAPIPageTooLarge", err)
	}
}

func TestAPITimeoutAndWriteFailure(t *testing.T) {
	clearAPITestEnv(t)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer slow.Close()

	stdout, stderr, code := executeAPICLI(t, "slow", "--base-url", slow.URL, "--access-token", "t", "--timeout", "50ms")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "timed out") {
		t.Fatalf("timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	slowBody := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"partial":`))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}))
	defer slowBody.Close()
	stdout, stderr, code = executeAPICLI(t, "slow", "--base-url", slowBody.URL, "--access-token", "t", "--timeout", "50ms", "--jq", ".")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "timed out") {
		t.Fatalf("body timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	writeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("body"))
	}))
	defer writeServer.Close()
	var errOut bytes.Buffer
	var stdoutBuf bytes.Buffer
	failing := failingAPIWriter{}
	cmd := newRootCommand(cliIO{stdout: failing, stderr: &errOut, stdin: strings.NewReader("")})
	cmd.SetArgs([]string{"api", "data", "--base-url", writeServer.URL, "--access-token", "t"})
	err := cmd.Execute()
	if apiTestExitCode(err) != 1 || !strings.Contains(errOut.String(), "write output failed") {
		t.Fatalf("write failure code=%d stderr=%q stdout=%q", apiTestExitCode(err), errOut.String(), stdoutBuf.String())
	}
}

type failingAPIWriter struct{}

func (failingAPIWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("closed pipe") }

func TestAPIBinaryExitCodesAndStdoutStderrSeparation(t *testing.T) {
	clearAPITestEnv(t)
	binary := buildCLIBinary(t)
	var requests int32
	binaryBody := string([]byte{0x00, 0xff, 'b', 'i', 'n'})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		switch r.URL.Path {
		case "/unauthorized":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("auth-error-body"))
		case "/server-error":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("server-error-body"))
		case "/binary":
			_, _ = w.Write([]byte(binaryBody))
		default:
			_, _ = w.Write([]byte(`{"items":[{"name":"ok"}]}`))
		}
	}))
	defer server.Close()

	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"VIYA_BASE_URL=", "VIYA_ACCESS_TOKEN=", "VIYA_CLIENT_SECRET=", "VIYA_USERNAME=", "VIYA_PASSWORD=",
		"SAS_CLI_PROFILE=", "VIYA_PROFILE=", "SAS_PROFILE=",
	}

	stdout, stderr, code := runBinary(t, binary, env, "api", "items", "--base-url", server.URL, "--access-token", "t", "--method", "TRACE")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "api:") {
		t.Fatalf("usage code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if atomic.LoadInt32(&requests) != 0 {
		t.Fatalf("usage error made a request")
	}

	stdout, stderr, code = runBinary(t, binary, env, "api", "items", "--base-url", server.URL, "--no-official-cache")
	if code != 3 || stdout != "" || !strings.Contains(stderr, "authentication failed") {
		t.Fatalf("missing auth code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runBinary(t, binary, env, "api", "unauthorized", "--base-url", server.URL, "--access-token", "t")
	if code != 3 || stdout != "auth-error-body" || !strings.Contains(stderr, "HTTP 401") {
		t.Fatalf("401 code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runBinary(t, binary, env, "api", "server-error", "--base-url", server.URL, "--access-token", "t", "--silent")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "HTTP 500") {
		t.Fatalf("500 code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runBinary(t, binary, env, "api", "binary", "--base-url", server.URL, "--access-token", "t")
	if code != 0 || stdout != binaryBody || stderr != "" {
		t.Fatalf("binary code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runBinary(t, binary, env, "api", "items", "--base-url", server.URL, "--access-token", "t", "--jq", ".items[].name")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("jq code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func executeAPICLIWithContext(t *testing.T, ctx context.Context, args ...string) (string, string, int) {
	t.Helper()
	var out bytes.Buffer
	var errOut bytes.Buffer
	cmd := newRootCommand(cliIO{
		stdout: &out,
		stderr: &errOut,
		stdin:  strings.NewReader(""),
	})
	cmd.SetArgs(append([]string{"api"}, args...))
	err := cmd.ExecuteContext(ctx)
	return out.String(), errOut.String(), apiTestExitCode(err)
}

func TestAPIOAuthUsesNormalizedGatewayBaseURL(t *testing.T) {
	clearAPITestEnv(t)
	for _, suffix := range []string{"/tenant", "/tenant/"} {
		t.Run("base"+suffix, func(t *testing.T) {
			var tokenCalls, dataCalls int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/tenant/SASLogon/oauth/token":
					atomic.AddInt32(&tokenCalls, 1)
					user, pass, ok := r.BasicAuth()
					if !ok || user != "client" || pass != "secret" {
						t.Errorf("token basic auth = %q/%q ok=%v", user, pass, ok)
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"access_token":"prefixed-token","token_type":"Bearer","expires_in":3600}`))
				case "/tenant/reports/reports":
					atomic.AddInt32(&dataCalls, 1)
					if got := r.Header.Get("Authorization"); got != "Bearer prefixed-token" {
						t.Errorf("Authorization = %q, want prefixed oauth token", got)
					}
					_, _ = w.Write([]byte(`{"prefixed":true}`))
				default:
					t.Errorf("unexpected OAuth/service path %q", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			caPath := filepath.Join(t.TempDir(), "ca.pem")
			certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
				t.Fatalf("write CA: %v", err)
			}
			stdout, stderr, code := executeAPICLI(t,
				"reports/reports", "--base-url", server.URL+suffix,
				"--client-id", "client", "--client-secret", "secret",
				"--ca-cert", caPath, "-X", "GET",
			)
			if code != 0 || stdout != `{"prefixed":true}` {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if atomic.LoadInt32(&tokenCalls) != 1 || atomic.LoadInt32(&dataCalls) != 1 {
				t.Fatalf("tokenCalls=%d dataCalls=%d, want 1 and 1", tokenCalls, dataCalls)
			}
		})
	}

	t.Run("prefixed OAuth redirect not followed", func(t *testing.T) {
		var tokenCalls, redirectCalls, dataCalls int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/tenant/SASLogon/oauth/token":
				atomic.AddInt32(&tokenCalls, 1)
				w.Header().Set("Location", "/tenant/oauth-redirect-target")
				w.WriteHeader(http.StatusFound)
				_, _ = w.Write([]byte("prefixed-oauth-secret-body"))
			case "/tenant/oauth-redirect-target":
				atomic.AddInt32(&redirectCalls, 1)
				_, _ = w.Write([]byte(`{"access_token":"redirected"}`))
			case "/tenant/reports/reports":
				atomic.AddInt32(&dataCalls, 1)
				_, _ = w.Write([]byte(`{}`))
			default:
				t.Errorf("unexpected path %q", r.URL.Path)
			}
		}))
		defer server.Close()
		_, stderr, code := executeAPICLI(t,
			"reports/reports", "--base-url", server.URL+"/tenant/",
			"--client-id", "client", "--client-secret", "secret",
		)
		if code != 3 || !strings.Contains(stderr, "authentication failed") || strings.Contains(stderr, "prefixed-oauth-secret-body") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		if atomic.LoadInt32(&tokenCalls) == 0 || atomic.LoadInt32(&redirectCalls) != 0 || atomic.LoadInt32(&dataCalls) != 0 {
			t.Fatalf("token=%d redirect=%d data=%d", tokenCalls, redirectCalls, dataCalls)
		}
	})

	t.Run("profile binding with prefixed baseline", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/tenant/reports/reports" {
				t.Errorf("path = %q, want prefixed reports path", r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer profile-token" {
				t.Errorf("Authorization = %q", got)
			}
			_, _ = w.Write([]byte(`{"profile":true}`))
		}))
		defer server.Close()
		dir := t.TempDir()
		writeOfficialProfileCache(t, dir, fmt.Sprintf(`{"clinical":{"sas-endpoint":%q,"access-token":"profile-token","expiry":"2099-01-01T00:00:00Z"}}`, server.URL+"/tenant/"))
		stdout, stderr, code := executeAPICLI(t, "reports/reports", "--profile", "clinical", "--sas-config-dir", dir, "-X", "GET")
		if code != 0 || stdout != `{"profile":true}` {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestAPIProfileMismatchDiagnosticRedactsEndpoint(t *testing.T) {
	clearAPITestEnv(t)
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, fmt.Sprintf(`{"clinical":{"sas-endpoint":%q,"access-token":"profile-secret-marker","expiry":"2099-01-01T00:00:00Z"}}`, server.URL+"/tenant"))
	explicitURL := strings.Replace(server.URL, "http://", "http://userinfo-marker:credential-marker@", 1) + "/other-marker?query-marker=1#fragment-marker"
	stdout, stderr, code := executeAPICLI(t,
		"reports/reports", "--profile", "clinical", "--sas-config-dir", dir,
		"--base-url", explicitURL, "-X", "GET",
	)
	if code != 3 || stdout != "" {
		t.Fatalf("profile mismatch code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "profile \"clinical\" is bound to a different SAS Viya endpoint") || !strings.Contains(stderr, "refusing to mix profile") {
		t.Fatalf("stderr = %q, want actionable profile mismatch diagnostic", stderr)
	}
	for _, marker := range []string{
		"userinfo-marker", "credential-marker", "other-marker", "query-marker",
		"fragment-marker", "profile-secret-marker", server.URL,
	} {
		if strings.Contains(stderr, marker) {
			t.Fatalf("stderr leaked marker %q: %q", marker, stderr)
		}
	}
	if got := atomic.LoadInt32(&requests); got != 0 {
		t.Fatalf("profile mismatch sent %d requests, want 0", got)
	}
}

func TestAPIOutputWriterTerminalSplitsAndSafety(t *testing.T) {
	var out bytes.Buffer
	writer := &apiOutputWriter{dst: &out, terminal: true}
	if n, err := writer.Write([]byte{0xe2, 0x82}); err != nil || n != 2 {
		t.Fatalf("partial UTF-8 write n=%d err=%v", n, err)
	}
	if out.Len() != 0 {
		t.Fatalf("incomplete UTF-8 was written early: %q", out.String())
	}
	if _, err := writer.Write([]byte{0xac}); err != nil {
		t.Fatalf("complete UTF-8 write error: %v", err)
	}
	if out.String() != "€" {
		t.Fatalf("output = %q, want euro sign", out.String())
	}
	if err := writer.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}

	var unsafeOut bytes.Buffer
	unsafe := &apiOutputWriter{dst: &unsafeOut, terminal: true}
	if _, err := unsafe.Write([]byte("safe-prefix\x1b[31m")); !errors.Is(err, errAPIUnsafeTerminalOutput) {
		t.Fatalf("unsafe write error = %v, want errAPIUnsafeTerminalOutput", err)
	}
	if unsafeOut.Len() != 0 {
		t.Fatalf("unsafe chunk wrote bytes: %q", unsafeOut.String())
	}
	if _, err := unsafe.Write([]byte{0xe2}); err != nil {
		t.Fatalf("prefix write error: %v", err)
	}
	if _, err := unsafe.Write([]byte{0x28}); !errors.Is(err, errAPIUnsafeTerminalOutput) {
		t.Fatalf("invalid UTF-8 continuation error = %v", err)
	}
	if _, err := unsafe.Write([]byte{0xe2, 0x82}); err != nil {
		t.Fatalf("incomplete prefix write error: %v", err)
	}
	if err := unsafe.Finish(); !errors.Is(err, errAPIUnsafeTerminalOutput) {
		t.Fatalf("Finish() error = %v, want incomplete UTF-8 rejection", err)
	}
}

func TestAPICombinedExecutionAndFinishErrors(t *testing.T) {
	finishWriter := &apiOutputWriter{dst: &bytes.Buffer{}, terminal: true}
	if _, err := finishWriter.Write([]byte{'o', 'k', 0xe2, 0x82}); err != nil {
		t.Fatalf("write before finish: %v", err)
	}
	finishErr := finishWriter.Finish()
	if !errors.Is(finishErr, errAPIUnsafeTerminalOutput) {
		t.Fatalf("Finish() error = %v, want terminal finish error", finishErr)
	}

	for _, statusCode := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		statusErr := apiHTTPStatusError(1, false, statusCode)
		readErr := apiReadFailure(context.Background(), "", io.ErrUnexpectedEOF)
		execErr := combineAPIHTTPStatusAndBodyError(statusErr, readErr)
		combined := combineAPIExecutionAndFinishError(execErr, finishErr)
		var apiErr apiCommandError
		if !errors.As(combined, &apiErr) {
			t.Fatalf("status %d combined error = %T, want apiCommandError", statusCode, combined)
		}
		if apiErr.code != 3 {
			t.Fatalf("status %d code = %d, want 3; message=%q", statusCode, apiErr.code, apiErr.message)
		}
		for _, want := range []string{"HTTP " + strconv.Itoa(statusCode), http.StatusText(statusCode), "truncated", "refusing to write"} {
			if !strings.Contains(apiErr.message, want) {
				t.Fatalf("status %d message = %q, missing %q", statusCode, apiErr.message, want)
			}
		}
	}

	twoXXReadErr := apiReadFailure(context.Background(), "", io.ErrUnexpectedEOF)
	combined := combineAPIExecutionAndFinishError(twoXXReadErr, finishErr)
	var apiErr apiCommandError
	if !errors.As(combined, &apiErr) || apiErr.code != 1 || !strings.Contains(apiErr.message, "truncated") || !strings.Contains(apiErr.message, "refusing to write") {
		t.Fatalf("2xx combined = %#v, want code 1 with read and finish diagnostics", combined)
	}

	onlyFinish := combineAPIExecutionAndFinishError(nil, finishErr)
	if !errors.As(onlyFinish, &apiErr) || apiErr.code != 1 || !strings.Contains(apiErr.message, "refusing to write") {
		t.Fatalf("finish-only = %#v, want code 1 terminal finish diagnostic", onlyFinish)
	}

	statusOnly := combineAPIExecutionAndFinishError(apiHTTPStatusError(1, false, http.StatusForbidden), nil)
	if !errors.As(statusOnly, &apiErr) || apiErr.code != 3 || !strings.Contains(apiErr.message, "HTTP 403 Forbidden") {
		t.Fatalf("status-only = %#v, want preserved 403", statusOnly)
	}
}

func shellQuoteAPI(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func requireAPIPTY(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("real PTY integration test requires Linux; skipping on %s", runtime.GOOS)
	}
	if _, err := os.Stat("/dev/ptmx"); err != nil {
		t.Skipf("real PTY integration test requires /dev/ptmx: %v", err)
	}
	scriptPath, err := exec.LookPath("script")
	if err != nil {
		t.Skipf("real PTY integration test requires util-linux script: %v", err)
	}
	if _, err := exec.LookPath("stty"); err != nil {
		t.Skipf("real PTY integration test requires stty: %v", err)
	}
	probe := exec.Command(scriptPath, "-qefc", "exit 0", "/dev/null")
	if output, probeErr := probe.CombinedOutput(); probeErr != nil {
		t.Skipf("script utility does not support required -qefc PTY mode: %v (%s)", probeErr, strings.TrimSpace(string(output)))
	}
	return scriptPath
}

func runBinaryInPTY(t *testing.T, scriptPath, binary string, env []string, args ...string) ([]byte, string, int) {
	t.Helper()
	errFile := filepath.Join(t.TempDir(), "stderr.txt")
	parts := []string{"stty", "-onlcr;", "exec", shellQuoteAPI(binary)}
	for _, arg := range args {
		parts = append(parts, shellQuoteAPI(arg))
	}
	command := strings.Join(parts, " ") + " 2>" + shellQuoteAPI(errFile)
	cmd := exec.Command(scriptPath, "-qefc", command, "/dev/null")
	cmd.Env = append(os.Environ(), env...)
	var stdout, scriptErr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &scriptErr
	runErr := cmd.Run()
	code := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run script: %v; stderr=%s", runErr, scriptErr.String())
		}
	}
	stderrBytes, readErr := os.ReadFile(errFile)
	if readErr != nil {
		t.Fatalf("read child stderr: %v; script stderr=%s", readErr, scriptErr.String())
	}
	if code == 0 && scriptErr.Len() > 0 {
		stderrBytes = append(stderrBytes, scriptErr.Bytes()...)
	}
	return stdout.Bytes(), string(stderrBytes), code
}

func runBinaryWithStdout(t *testing.T, binary string, env []string, stdout io.Writer, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	code := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run binary: %v; stderr=%s", runErr, stderr.String())
		}
	}
	return stderr.String(), code
}

func TestAPIBinaryOutputToPipeFileAndNullDevice(t *testing.T) {
	clearAPITestEnv(t)
	binary := buildCLIBinary(t)
	binaryBody := append([]byte{0x00, 0xff, 0x1b, '[', '3', '1', 'm', 'b', 'i', 'n'}, []byte("€")...)
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = w.Write(binaryBody)
	}))
	defer server.Close()
	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"VIYA_BASE_URL=", "VIYA_ACCESS_TOKEN=", "VIYA_CLIENT_SECRET=", "VIYA_USERNAME=", "VIYA_PASSWORD=",
		"SAS_CLI_PROFILE=", "VIYA_PROFILE=", "SAS_PROFILE=",
	}
	args := []string{"api", "binary", "--base-url", server.URL, "--access-token", "t", "--timeout", "5s"}

	t.Run("pipe", func(t *testing.T) {
		stdout, stderr, code := runBinary(t, binary, env, args...)
		if code != 0 || !bytes.Equal([]byte(stdout), binaryBody) || stderr != "" {
			t.Fatalf("pipe code=%d len=%d stderr=%q", code, len(stdout), stderr)
		}
	})

	t.Run("regular file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "output.bin")
		file, err := os.Create(path)
		if err != nil {
			t.Fatalf("create output file: %v", err)
		}
		stderr, code := runBinaryWithStdout(t, binary, env, file, args...)
		if closeErr := file.Close(); closeErr != nil {
			t.Fatalf("close output file: %v", closeErr)
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read output file: %v", readErr)
		}
		if code != 0 || !bytes.Equal(content, binaryBody) || stderr != "" {
			t.Fatalf("file code=%d len=%d stderr=%q", code, len(content), stderr)
		}
	})

	t.Run("null device", func(t *testing.T) {
		nullDevice, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open null device: %v", err)
		}
		stderr, code := runBinaryWithStdout(t, binary, env, nullDevice, args...)
		if closeErr := nullDevice.Close(); closeErr != nil {
			t.Fatalf("close null device: %v", closeErr)
		}
		if code != 0 || stderr != "" {
			t.Fatalf("null device code=%d stderr=%q", code, stderr)
		}
	})

	if got := atomic.LoadInt32(&requests); got != 3 {
		t.Fatalf("requests = %d, want 3", got)
	}
	nullDevice, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open null device for TTY check: %v", err)
	}
	defer nullDevice.Close()
	if isTerminalWriter(nullDevice) {
		t.Fatal("empty device was incorrectly classified as a TTY")
	}
}

func TestAPITerminalProtectionThroughCLI(t *testing.T) {
	scriptPath := requireAPIPTY(t)
	clearAPITestEnv(t)
	binary := buildCLIBinary(t)
	longSafe := bytes.Repeat([]byte{'A'}, 80*1024)
	unsafeBody := append(append([]byte{}, longSafe...), 0x1b, '[', '3', '1', 'm', 'B')
	utf8Body := []byte{0xe2, 0x82, 0xac, 'o', 'k'}
	unsafeJSON := `{"value":"ok\u001b[31mbad"}`

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen raw response server: %v", err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				request := make([]byte, 4096)
				_, _ = c.Read(request)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nX-Test: ok\xc2\x9b31m\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			}(conn)
		}
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/long-binary":
			_, _ = w.Write(unsafeBody)
		case "/utf8":
			_, _ = w.Write(utf8Body)
		case "/formatted":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(unsafeJSON))
		case "/forbidden-truncated-utf8", "/unauthorized-truncated-utf8":
			statusLine := "HTTP/1.1 403 Forbidden"
			if r.URL.Path == "/unauthorized-truncated-utf8" {
				statusLine = "HTTP/1.1 401 Unauthorized"
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijacking not supported")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			partial := []byte{'o', 'k', 0xe2, 0x82}
			_, _ = conn.Write([]byte(statusLine + "\r\nContent-Type: application/octet-stream\r\nContent-Length: 20\r\nConnection: close\r\n\r\n"))
			_, _ = conn.Write(partial)
			_ = conn.Close()
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer server.Close()
	includeURL := "http://" + listener.Addr().String()
	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"VIYA_BASE_URL=", "VIYA_ACCESS_TOKEN=", "VIYA_CLIENT_SECRET=", "VIYA_USERNAME=", "VIYA_PASSWORD=",
		"SAS_CLI_PROFILE=", "VIYA_PROFILE=", "SAS_PROFILE=",
	}

	stdout, stderr, code := runBinaryInPTY(t, scriptPath, binary, env, "api", "long-binary", "--base-url", server.URL, "--access-token", "t")
	if code != 1 {
		t.Fatalf("terminal unsafe raw exit code = %d, stderr=%q", code, stderr)
	}
	if bytes.Contains(stdout, []byte{0x1b}) {
		t.Fatalf("terminal output contains ESC byte from later read chunk")
	}
	if !strings.Contains(stderr, "refusing to write") {
		t.Fatalf("stderr = %q, want terminal refusal", stderr)
	}

	stdout, stderr, code = runBinaryInPTY(t, scriptPath, binary, env, "api", "utf8", "--base-url", server.URL, "--access-token", "t")
	if code != 0 || !bytes.Equal(stdout, utf8Body) {
		t.Fatalf("terminal UTF-8 code=%d stdout=%v stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runBinaryInPTY(t, scriptPath, binary, env, "api", "formatted", "--base-url", server.URL, "--access-token", "t", "--jq", ".value")
	if code != 1 || len(stdout) != 0 || !strings.Contains(stderr, "refusing to write") {
		t.Fatalf("terminal jq code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runBinaryInPTY(t, scriptPath, binary, env, "api", "formatted", "--base-url", server.URL, "--access-token", "t", "--template", "{{.value}}")
	if code != 1 || len(stdout) != 0 || !strings.Contains(stderr, "refusing to write") {
		t.Fatalf("terminal template code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stdout, stderr, code = runBinaryInPTY(t, scriptPath, binary, env, "api", "header", "--base-url", includeURL, "--access-token", "t", "--include")
	if code != 1 || len(stdout) != 0 || !strings.Contains(stderr, "refusing to write") {
		t.Fatalf("terminal include header code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	for _, tc := range []struct {
		path   string
		status string
	}{
		{"/forbidden-truncated-utf8", "HTTP 403 Forbidden"},
		{"/unauthorized-truncated-utf8", "HTTP 401 Unauthorized"},
	} {
		stdout, stderr, code = runBinaryInPTY(t, scriptPath, binary, env, "api", tc.path, "--base-url", server.URL, "--access-token", "t")
		if code != 3 || string(stdout) != "ok" || !strings.Contains(stderr, tc.status) || !strings.Contains(stderr, "truncated") || !strings.Contains(stderr, "refusing to write") {
			t.Fatalf("terminal truncated %s code=%d stdout=%v stderr=%q", tc.path, code, stdout, stderr)
		}
		if bytes.Contains(stdout, []byte{0xe2}) || bytes.Contains(stdout, []byte{0x82}) {
			t.Fatalf("terminal %s wrote incomplete UTF-8 bytes: %v", tc.path, stdout)
		}
	}

	// Non-TTY pipe keeps the exact partial bytes and still preserves exit 3.
	pipeOut, pipeErr, pipeCode := runBinary(t, binary, env, "api", "/forbidden-truncated-utf8", "--base-url", server.URL, "--access-token", "t")
	if pipeCode != 3 || !bytes.Equal([]byte(pipeOut), []byte{'o', 'k', 0xe2, 0x82}) || !strings.Contains(pipeErr, "HTTP 403 Forbidden") || !strings.Contains(pipeErr, "truncated") || strings.Contains(pipeErr, "refusing to write") {
		t.Fatalf("pipe truncated code=%d stdout=%v stderr=%q", pipeCode, []byte(pipeOut), pipeErr)
	}
}

func TestAPISilentReadsBodyAndStreamErrorsAreDistinct(t *testing.T) {
	clearAPITestEnv(t)

	t.Run("silent cancellation while body stalls", func(t *testing.T) {
		started := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-secret"))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			close(started)
			<-r.Context().Done()
		}))
		defer server.Close()
		ctx, cancel := context.WithCancel(context.Background())
		type result struct {
			stdout, stderr string
			code           int
		}
		done := make(chan result, 1)
		go func() {
			stdout, stderr, code := executeAPICLIWithContext(t, ctx, "stall", "--base-url", server.URL, "--access-token", "t", "--silent")
			done <- result{stdout: stdout, stderr: stderr, code: code}
		}()
		<-started
		cancel()
		select {
		case got := <-done:
			if got.code == 0 || got.stdout != "" || !strings.Contains(got.stderr, "interrupted") || strings.Contains(got.stderr, "partial-secret") {
				t.Fatalf("cancel result = %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("silent command did not honor cancellation while reading body")
		}
	})

	t.Run("silent timeout while body stalls", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-secret"))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "stall", "--base-url", server.URL, "--access-token", "t", "--silent", "--timeout", "50ms")
		if code != 1 || stdout != "" || !strings.Contains(stderr, "timed out") || strings.Contains(stderr, "partial-secret") {
			t.Fatalf("timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("silent and streaming early disconnect", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijacking not supported")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 100\r\n\r\npartial-secret"))
			_ = conn.Close()
		}))
		defer server.Close()

		stdout, stderr, code := executeAPICLI(t, "truncated", "--base-url", server.URL, "--access-token", "t", "--silent")
		if code != 1 || stdout != "" || !strings.Contains(stderr, "truncated") {
			t.Fatalf("silent truncated code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		stdout, stderr, code = executeAPICLI(t, "truncated", "--base-url", server.URL, "--access-token", "t")
		if code != 1 || stdout != "partial-secret" || !strings.Contains(stderr, "truncated") || strings.Contains(stderr, "write output failed") {
			t.Fatalf("stream truncated code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("streaming body timeout is not a write failure", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial-secret"))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "stall", "--base-url", server.URL, "--access-token", "t", "--timeout", "50ms")
		if code != 1 || stdout != "partial-secret" || !strings.Contains(stderr, "timed out") || strings.Contains(stderr, "write output failed") {
			t.Fatalf("stream timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("legal no-body silent responses succeed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "empty", "--base-url", server.URL, "--access-token", "t", "--silent")
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("204 silent code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		stdout, stderr, code = executeAPICLI(t, "empty", "--base-url", server.URL, "--access-token", "t", "--include", "--silent")
		if code != 0 || !strings.HasPrefix(stdout, "HTTP/1.1 204 No Content\r\n") || !strings.HasSuffix(stdout, "\r\n\r\n") {
			t.Fatalf("204 include silent code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		stdout, stderr, code = executeAPICLI(t, "empty", "--base-url", server.URL, "--access-token", "t", "-X", "HEAD", "--silent")
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("HEAD silent code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("include silent still checks body read failures", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijacking not supported")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 100\r\n\r\npartial-secret"))
			_ = conn.Close()
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "truncated", "--base-url", server.URL, "--access-token", "t", "--include", "--silent")
		if code != 1 || !strings.Contains(stdout, "HTTP/1.1 200 OK") || strings.Contains(stdout, "partial-secret") || !strings.Contains(stderr, "truncated") {
			t.Fatalf("include silent truncated code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestAPIJQEvaluationHonorsCommandContext(t *testing.T) {
	clearAPITestEnv(t)
	infinite := "range(0; 1000000000000) | empty"

	t.Run("formatter cancellation and deadline", func(t *testing.T) {
		formatter, err := prepareAPIFormatter(&apiOptions{jqSet: true, jqExpr: infinite})
		if err != nil {
			t.Fatalf("prepare formatter: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := formatter.format(ctx, map[string]any{"x": 1})
			done <- err
		}()
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation error = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("jq formatter did not honor cancellation")
		}

		timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer timeoutCancel()
		doneTimeout := make(chan error, 1)
		go func() {
			_, err := formatter.format(timeoutCtx, map[string]any{"x": 1})
			doneTimeout <- err
		}()
		select {
		case err := <-doneTimeout:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline error = %v, want context.DeadlineExceeded", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("jq formatter did not honor context deadline")
		}
	})

	t.Run("single request timeout during jq evaluation", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"secret":"response-body-marker"}`))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t,
			"items", "--base-url", server.URL, "--access-token", "t", "-X", "GET",
			"--jq", infinite, "--timeout", "1s",
		)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "jq evaluation timed out") || strings.Contains(stderr, "response-body-marker") {
			t.Fatalf("single jq timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("paginated request timeout during first page jq evaluation", func(t *testing.T) {
		var page2Calls int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				atomic.AddInt32(&page2Calls, 1)
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			w.Header().Set("Link", `</items?page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"items":[{"name":"page-one-response-marker"}]}`))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t,
			"items", "--base-url", server.URL, "--access-token", "t", "-X", "GET",
			"--paginate", "--jq", infinite, "--timeout", "1s",
		)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "page 1: jq evaluation timed out") || strings.Contains(stderr, "page-one-response-marker") {
			t.Fatalf("paginated jq timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if atomic.LoadInt32(&page2Calls) != 0 {
			t.Fatalf("page 2 was requested after page 1 jq timeout")
		}
	})

	t.Run("existing per-page output and integer precision remain", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				_, _ = w.Write([]byte(`{"items":[{"n":2}]}`))
				return
			}
			w.Header().Set("Link", `</items?page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"items":[{"n":9007199254740993}]}`))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t,
			"items", "--base-url", server.URL, "--access-token", "t", "-X", "GET",
			"--paginate", "--jq", ".items[].n",
		)
		if code != 0 || stdout != "9007199254740993\n2\n" {
			t.Fatalf("paginated jq precision code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

func TestAPITemplateNumericComparisonsAndLargeNumbers(t *testing.T) {
	clearAPITestEnv(t)
	payload := `{"count":2,"ratio":0.75,"negative":-3,"nested":{"total":5,"ratio":0.5,"list":[{"n":7}]},"big":9007199254740993,"huge":9223372036854775808,"int64max":9223372036854775807,"int64min":-9223372036854775808,"overflow":9223372036854775809,"exponentOverflow":9223372036854775809e0,"underflow":1e-999,"exponentInt":2e0,"decimalInt":2.0,"expDecimal":75e-2,"nestedBig":{"max":9223372036854775807,"tooBig":9223372036854775809e0,"underflow":1e-999,"ratio":0.5}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	runTemplate := func(templateText string) (string, string, int) {
		return executeAPICLI(t,
			"items", "--base-url", server.URL, "--access-token", "t", "-X", "GET",
			"--template", templateText,
		)
	}

	cases := []struct {
		template string
		want     string
	}{
		{`{{if gt .count 1}}big{{else}}small{{end}}`, "big"},
		{`{{if lt .ratio 0.8}}ok{{else}}bad{{end}}`, "ok"},
		{`{{if lt .negative 0}}neg{{end}}`, "neg"},
		{`{{if gt .nested.total 4}}total{{end}}`, "total"},
		{`{{if lt .nested.ratio 0.75}}ratio{{end}}`, "ratio"},
		{`{{range .nested.list}}{{if gt .n 6}}seven{{end}}{{end}}`, "seven"},
		{`{{if gt .decimalInt 1}}intvalued{{end}}`, "intvalued"},
		{`{{if eq .exponentInt 2}}expint{{end}}`, "expint"},
		{`{{if gt .expDecimal 0.7}}expdec{{end}}`, "expdec"},
		{`{{if eq .int64max 9223372036854775807}}max{{end}}`, "max"},
		{`{{if lt .int64min 0}}min{{end}}`, "min"},
		{`{{.big}}`, "9007199254740993"},
		{`{{if gt .big 9007199254740000}}exact{{end}}`, "exact"},
		{`{{if gt .nestedBig.max 1}}nestedmax{{end}}`, "nestedmax"},
		{`{{.huge}}`, "9223372036854775808"},
		{`{{.overflow}}`, "9223372036854775809"},
		{`{{.exponentOverflow}}`, "9223372036854775809e0"},
		{`{{.underflow}}`, "1e-999"},
		{`{{.nestedBig.tooBig}}`, "9223372036854775809e0"},
		{`{{.nestedBig.underflow}}`, "1e-999"},
	}
	for _, tc := range cases {
		stdout, stderr, code := runTemplate(tc.template)
		if code != 0 || stdout != tc.want {
			t.Fatalf("template %q code=%d stdout=%q stderr=%q, want %q", tc.template, code, stdout, stderr, tc.want)
		}
	}

	for _, templateText := range []string{
		`{{if gt .huge 1}}rounded{{end}}`,
		`{{if gt .overflow 1}}rounded{{end}}`,
		`{{if gt .exponentOverflow 1}}rounded{{end}}`,
		`{{if gt .underflow 0}}rounded{{end}}`,
		`{{if gt .nestedBig.tooBig 1}}rounded{{end}}`,
		`{{if gt .nestedBig.underflow 0}}rounded{{end}}`,
	} {
		stdout, stderr, code := runTemplate(templateText)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "template") {
			t.Fatalf("out-of-range comparison %q code=%d stdout=%q stderr=%q, want explicit template failure", templateText, code, stdout, stderr)
		}
	}

	rawOut, rawErr, rawCode := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET")
	if rawCode != 0 || rawOut != payload || rawErr != "" {
		t.Fatalf("raw output changed: code=%d stdout=%q stderr=%q", rawCode, rawOut, rawErr)
	}
	jqOut, jqErr, jqCode := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--jq", ".big, .huge")
	if jqCode != 0 || jqOut != "9007199254740993\n9223372036854775808\n" {
		t.Fatalf("jq number semantics changed: code=%d stdout=%q stderr=%q", jqCode, jqOut, jqErr)
	}
}

func newRawHTTPTestServer(t *testing.T, respond func(path string) string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen raw HTTP server: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				reader := bufio.NewReader(c)
				requestLine, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				parts := strings.Fields(requestLine)
				path := "/"
				if len(parts) >= 2 {
					path = parts[1]
				}
				for {
					line, lineErr := reader.ReadString('\n')
					if lineErr != nil || line == "\r\n" || line == "\n" {
						break
					}
				}
				_, _ = c.Write([]byte(respond(path)))
			}(conn)
		}
	}()
	return "http://" + listener.Addr().String()
}

func rawHTTPResponse(statusLine, body string, extraHeaders ...string) string {
	var builder strings.Builder
	builder.WriteString(statusLine)
	builder.WriteString("\r\nContent-Length: ")
	builder.WriteString(strconv.Itoa(len(body)))
	builder.WriteString("\r\nConnection: close\r\n")
	for _, header := range extraHeaders {
		builder.WriteString(header)
		builder.WriteString("\r\n")
	}
	builder.WriteString("\r\n")
	builder.WriteString(body)
	return builder.String()
}

func TestAPIHTTPErrorDiagnosticsUseLocalStatusText(t *testing.T) {
	clearAPITestEnv(t)
	const singlePhrase = "Server Secret Phrase"
	const pagedPhrase = "Paginated Server Secret"
	const includePhrase = "Include Custom Phrase"
	serverURL := newRawHTTPTestServer(t, func(path string) string {
		switch path {
		case "/single":
			return rawHTTPResponse("HTTP/1.1 404 "+singlePhrase, "body1")
		case "/paginated":
			return rawHTTPResponse("HTTP/1.1 200 OK", `{"items":[]}`, `Link: </paginated?page=2>; rel="next"`)
		case "/paginated?page=2":
			return rawHTTPResponse("HTTP/1.1 503 "+pagedPhrase, "page2-error-body")
		case "/include":
			return rawHTTPResponse("HTTP/1.1 404 "+includePhrase, "", "Set-Cookie: session=secret-cookie")
		default:
			return rawHTTPResponse("HTTP/1.1 500 Unexpected", "")
		}
	})

	binary := buildCLIBinary(t)
	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"VIYA_BASE_URL=", "VIYA_ACCESS_TOKEN=", "VIYA_CLIENT_SECRET=", "VIYA_USERNAME=", "VIYA_PASSWORD=",
		"SAS_CLI_PROFILE=", "VIYA_PROFILE=", "SAS_PROFILE=",
	}

	stdoutPath := filepath.Join(t.TempDir(), "stdout.txt")
	stdoutFile, err := os.Create(stdoutPath)
	if err != nil {
		t.Fatalf("create redirected stdout: %v", err)
	}
	stderr, code := runBinaryWithStdout(t, binary, env, stdoutFile,
		"api", "single", "--base-url", serverURL, "--access-token", "t", "--timeout", "5s")
	if closeErr := stdoutFile.Close(); closeErr != nil {
		t.Fatalf("close redirected stdout: %v", closeErr)
	}
	stdoutBytes, readErr := os.ReadFile(stdoutPath)
	if readErr != nil {
		t.Fatalf("read redirected stdout: %v", readErr)
	}
	if code != 1 || string(stdoutBytes) != "body1" || !strings.Contains(stderr, "HTTP 404 Not Found") || strings.Contains(stderr, singlePhrase) {
		t.Fatalf("single error code=%d stdout=%q stderr=%q", code, stdoutBytes, stderr)
	}

	pagedPath := filepath.Join(t.TempDir(), "paged-stdout.txt")
	pagedFile, err := os.Create(pagedPath)
	if err != nil {
		t.Fatalf("create paged stdout: %v", err)
	}
	stderr, code = runBinaryWithStdout(t, binary, env, pagedFile,
		"api", "paginated", "--base-url", serverURL, "--access-token", "t", "--paginate", "--timeout", "5s")
	if closeErr := pagedFile.Close(); closeErr != nil {
		t.Fatalf("close paged stdout: %v", closeErr)
	}
	pagedOut, readErr := os.ReadFile(pagedPath)
	if readErr != nil {
		t.Fatalf("read paged stdout: %v", readErr)
	}
	if code != 1 || string(pagedOut) != "{\"items\":[]}\n" || !strings.Contains(stderr, "page 2: HTTP 503 Service Unavailable") || strings.Contains(stderr, pagedPhrase) || strings.Contains(stderr, "page2-error-body") {
		t.Fatalf("paged error code=%d stdout=%q stderr=%q", code, pagedOut, stderr)
	}

	includeOut, includeErr, includeCode := executeAPICLI(t,
		"include", "--base-url", serverURL, "--access-token", "t", "--include", "--timeout", "5s")
	if includeCode != 1 || !strings.HasPrefix(includeOut, "HTTP/1.1 404 "+includePhrase+"\r\n") || strings.Contains(includeOut, "secret-cookie") || strings.Contains(includeErr, includePhrase) {
		t.Fatalf("include code=%d stdout=%q stderr=%q", includeCode, includeOut, includeErr)
	}
}

func TestAPI401403BodyFailurePreservesAuthExitCode(t *testing.T) {
	clearAPITestEnv(t)
	const customPhrase = "Custom Unauthorized Reason"
	const partialBody = "partial-secret-body"

	t.Run("single raw truncated", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijacking not supported")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_, _ = conn.Write([]byte("HTTP/1.1 401 " + customPhrase + "\r\nContent-Length: 100\r\n\r\n" + partialBody))
			_ = conn.Close()
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "auth", "--base-url", server.URL, "--access-token", "t")
		if code != 3 || stdout != partialBody || !strings.Contains(stderr, "HTTP 401 Unauthorized") || !strings.Contains(stderr, "truncated") || strings.Contains(stderr, customPhrase) {
			t.Fatalf("single raw code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("silent timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(partialBody))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "auth", "--base-url", server.URL, "--access-token", "t", "--silent", "--timeout", "100ms")
		if code != 3 || stdout != "" || !strings.Contains(stderr, "HTTP 403 Forbidden") || !strings.Contains(stderr, "timed out") || strings.Contains(stderr, partialBody) {
			t.Fatalf("silent timeout code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("include silent cancellation", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(partialBody))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer server.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stdout := &cancelOnAPIWrite{buffer: &bytes.Buffer{}, wrote: make(chan struct{})}
		stdout.once = func() { cancel() }
		var stderr bytes.Buffer
		cmd := newRootCommand(cliIO{stdout: stdout, stderr: &stderr, stdin: strings.NewReader("")})
		cmd.SetArgs([]string{"api", "auth", "--base-url", server.URL, "--access-token", "t", "--include", "--silent"})
		done := make(chan error, 1)
		go func() {
			done <- cmd.ExecuteContext(ctx)
		}()
		select {
		case <-stdout.wrote:
		case <-time.After(5 * time.Second):
			t.Fatal("include silent did not write response headers")
		}
		var err error
		select {
		case err = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("include silent did not honor cancellation while reading body")
		}
		output := stdout.buffer.String()
		if apiTestExitCode(err) != 3 || !strings.Contains(output, "HTTP/1.1 403 Forbidden") || strings.Contains(output, partialBody) || !strings.Contains(stderr.String(), "HTTP 403 Forbidden") || !strings.Contains(stderr.String(), "interrupted") {
			t.Fatalf("include silent code=%d stdout=%q stderr=%q", apiTestExitCode(err), output, stderr.String())
		}
	})

	t.Run("paginated silent truncated", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "" {
				w.Header().Set("Link", `</items?page=2>; rel="next"`)
				_, _ = w.Write([]byte(`{"items":[1]}`))
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijacking not supported")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_, _ = conn.Write([]byte("HTTP/1.1 401 " + customPhrase + "\r\nContent-Length: 100\r\n\r\n" + partialBody))
			_ = conn.Close()
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate", "--silent")
		if code != 3 || stdout != "" || !strings.Contains(stderr, "page 2: HTTP 401 Unauthorized") || !strings.Contains(stderr, "truncated") || strings.Contains(stderr, customPhrase) || strings.Contains(stderr, partialBody) {
			t.Fatalf("paginated silent code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("paginated non-silent error body not mixed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "" {
				w.Header().Set("Link", `</items?page=2>; rel="next"`)
				_, _ = w.Write([]byte(`{"items":[1]}`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(partialBody))
		}))
		defer server.Close()
		stdout, stderr, code := executeAPICLI(t, "items", "--base-url", server.URL, "--access-token", "t", "-X", "GET", "--paginate")
		if code != 3 || stdout != "{\"items\":[1]}\n" || strings.Contains(stdout, partialBody) || strings.Contains(stderr, partialBody) || !strings.Contains(stderr, "page 2: HTTP 403 Forbidden") {
			t.Fatalf("paginated non-silent code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

type cancelOnAPIWrite struct {
	buffer *bytes.Buffer
	wrote  chan struct{}
	once   func()
	done   sync.Once
}

func (w *cancelOnAPIWrite) Write(p []byte) (int, error) {
	n, err := w.buffer.Write(p)
	w.done.Do(func() {
		if w.once != nil {
			w.once()
		}
		close(w.wrote)
	})
	return n, err
}
