package main

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthStatusWithoutEndpointOrCredentialsIsNotReady(t *testing.T) {
	t.Setenv("VIYA_BASE_URL", "")
	t.Setenv("VIYA_ACCESS_TOKEN", "")
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	result, stdout, err := authStatusJSON(t, "--no-official-cache")
	if err == nil {
		t.Fatalf("auth status error = nil, want not-ready failure; stdout=%s", stdout)
	}
	if result.OK || result.Ready || !result.ConfigParseable {
		t.Fatalf("result = %#v, want parseable but not ready", result)
	}
	if result.Error == "" {
		t.Fatal("auth status did not explain the missing endpoint/credentials")
	}
}

func TestAuthStatusExplicitGroupIgnoresCorruptOfficialCache(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{not-json`)
	result, stdout, err := authStatusJSON(t, "--sas-config-dir", dir, "--base-url", "https://explicit.example", "--access-token", "explicit-token")
	if err != nil {
		t.Fatalf("auth status error = %v, want explicit group to ignore corrupt cache; stdout=%s", err, stdout)
	}
	if !result.OK || !result.Ready || result.Endpoint != "https://explicit.example" {
		t.Fatalf("result = %#v, want ready explicit group", result)
	}
	if strings.Contains(stdout, "explicit-token") {
		t.Fatal("auth status leaked the explicit token")
	}
	if !strings.Contains(strings.Join(result.Warnings, " "), "official sas-viya cache was not read") {
		t.Fatalf("warnings = %#v, want cache-isolation warning", result.Warnings)
	}
}

func TestAuthStatusLocalValidationDoesNotRequestNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("auth status without --check made a network request: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()

	result, stdout, err := authStatusJSON(t, "--base-url", server.URL, "--access-token", "token", "--no-official-cache")
	if err != nil {
		t.Fatalf("auth status error = %v; stdout=%s", err, stdout)
	}
	if !result.OK || !result.Ready || result.Checked || result.RemoteVerified {
		t.Fatalf("result = %#v, want local ready without remote check", result)
	}
}

func TestAuthStatusRejectsInvalidEndpointLocally(t *testing.T) {
	_, stdout, err := authStatusJSON(t, "--base-url", "://invalid", "--access-token", "token", "--no-official-cache")
	if err == nil {
		t.Fatalf("auth status error = nil, want invalid endpoint; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "endpoint is invalid") {
		t.Fatalf("stdout = %s, want local endpoint error", stdout)
	}
}

func TestAuthStatusRejectsInvalidCALocally(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "bad.pem")
	if err := os.WriteFile(ca, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	_, stdout, err := authStatusJSON(t, "--base-url", "https://viya.example", "--access-token", "token", "--ca-cert", ca, "--no-official-cache")
	if err == nil {
		t.Fatalf("auth status error = nil, want invalid CA; stdout=%s", stdout)
	}
	if !strings.Contains(stdout, "CA certificate") {
		t.Fatalf("stdout = %s, want local CA error", stdout)
	}
}

func TestAuthStatusCheckUsesCurrentUserResource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/identities/users/@currentUser" {
			t.Fatalf("auth --check requested %s, want @currentUser", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"alice","name":"Alice"}`))
	}))
	defer server.Close()

	result, stdout, err := authStatusJSON(t, "--base-url", server.URL, "--access-token", "token", "--check")
	if err != nil {
		t.Fatalf("auth status --check error = %v; stdout=%s", err, stdout)
	}
	if !result.RemoteVerified || result.CheckIdentity != "alice" || result.CheckIdentityName != "Alice" || result.CheckStatus != "verified" {
		t.Fatalf("result = %#v, want current identity", result)
	}
}

func TestAuthStatusCheckFailureIsNotSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
	}))
	defer server.Close()

	result, stdout, err := authStatusJSON(t, "--base-url", server.URL, "--access-token", "token", "--check")
	if err == nil {
		t.Fatalf("auth status --check error = nil, want remote failure; stdout=%s", stdout)
	}
	if result.OK || result.RemoteVerified || result.CheckStatus != "failed" {
		t.Fatalf("result = %#v, want failed remote check", result)
	}
}

func TestAuthStatusCAAppliesToOAuthTokenAndAPICalls(t *testing.T) {
	var tokenCalls, apiCalls int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SASLogon/oauth/token":
			tokenCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"token","token_type":"Bearer","expires_in":3600}`))
		case "/identities/users/@currentUser":
			apiCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"alice","name":"Alice"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}

	result, stdout, err := authStatusJSON(t, "--base-url", server.URL, "--client-id", "client", "--client-secret", "secret", "--ca-cert", caPath, "--check")
	if err != nil {
		t.Fatalf("auth status with CA error = %v; stdout=%s", err, stdout)
	}
	if !result.RemoteVerified || tokenCalls != 1 || apiCalls != 1 {
		t.Fatalf("result=%#v tokenCalls=%d apiCalls=%d", result, tokenCalls, apiCalls)
	}

	_, stdout, err = authStatusJSON(t, "--base-url", server.URL, "--client-id", "client", "--client-secret", "secret", "--check")
	if err == nil {
		t.Fatalf("auth status without CA error = nil; stdout=%s", stdout)
	}
}

func TestAuthStatusUsesOfficialTokenAndExpiryFromSameProfile(t *testing.T) {
	dir := t.TempDir()
	writeOfficialProfileCache(t, dir, `{"Default":{"sas-endpoint":"https://viya.example","access-token":"official-token","expiry":"2099-01-01T00:00:00Z"}}`)
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), []byte(`{"accessToken":"legacy-token"}`), 0o600); err != nil {
		t.Fatalf("write credentials: %v", err)
	}
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	result, stdout, err := authStatusJSON(t, "--sas-config-dir", dir)
	if err != nil {
		t.Fatalf("auth status error = %v; stdout=%s", err, stdout)
	}
	if result.AuthSource != "official-cache" || result.TokenExpirySource != "official-cache" {
		t.Fatalf("result = %#v, want official token and expiry from one source", result)
	}
	if result.TokenExpiry == "" || result.TokenExpired {
		t.Fatalf("result = %#v, want unexpired official expiry", result)
	}
	if strings.Contains(stdout, "official-token") || strings.Contains(stdout, "legacy-token") {
		t.Fatal("auth status leaked a token")
	}
}

func TestAuthStatusLegacyTokenDoesNotBorrowOfficialExpiry(t *testing.T) {
	dir := t.TempDir()
	// The flat legacy values provide the token; the official profile provides
	// an endpoint and expiry. They must not be combined into one credential.
	writeOfficialProfileCache(t, dir, `{
		"accessToken":"legacy-token",
		"Default":{"sas-endpoint":"https://viya.example","expiry":"2099-01-01T00:00:00Z"}
	}`)
	t.Setenv("SAS_CLI_PROFILE", "")
	t.Setenv("VIYA_PROFILE", "")
	t.Setenv("SAS_PROFILE", "")

	result, stdout, err := authStatusJSON(t, "--sas-config-dir", dir, "--profile", "Default")
	if err != nil {
		t.Fatalf("auth status error = %v; stdout=%s", err, stdout)
	}
	if result.AuthSource != "legacy-cache" || result.TokenExpiry != "" {
		t.Fatalf("result = %#v, want legacy token without borrowed official expiry", result)
	}
}

func TestAuthStatusReportsReasonAndNextStep(t *testing.T) {
	_, stdout, err := authStatusJSON(t, "--no-official-cache")
	if err == nil || !strings.Contains(stdout, `"reason": "missing_endpoint"`) || !strings.Contains(stdout, `"nextStep"`) {
		t.Fatalf("missing auth status error=%v stdout=%s, want machine-readable reason and next step", err, stdout)
	}
}
