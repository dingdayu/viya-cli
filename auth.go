package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
)

const defaultOfficialProfile = "Default"

// officialProfile is a read-only view of a profile cached by the official
// sas-viya CLI. The CLI never writes these files.
type officialProfile struct {
	Name            string
	Endpoint        string
	AccessToken     string
	Username        string
	Password        string
	ClientID        string
	ClientSecret    string
	Expiry          time.Time
	ExpiryRaw       string
	HasExpiry       bool
	ExpiryParseable bool
	ConfigPath      string
}

type officialProfileStore struct {
	ConfigDir        string
	ConfigPath       string
	CredentialsPath  string
	Profiles         map[string]officialProfile
	PreferredProfile string
	Warnings         []string
	ConfigFound      bool
	CredentialsFound bool
}

// loadOfficialProfiles reads the profile cache used by the official sas-viya
// CLI. It accepts both the flat profile layout and a nested "profiles" object.
//
// The exact cache shape is tied to the installed official CLI version; this
// reader is deliberately tolerant and marks ambiguous or unparseable values
// instead of guessing. Verify the layout against the target CLI before relying
// on cached credentials in unattended automation.
func loadOfficialProfiles(configDir string) (officialProfileStore, error) {
	store := officialProfileStore{
		ConfigDir:        configDir,
		ConfigPath:       filepath.Join(configDir, "config.json"),
		CredentialsPath:  filepath.Join(configDir, "credentials.json"),
		Profiles:         map[string]officialProfile{},
		PreferredProfile: "",
	}
	if configDir == "" {
		return store, nil
	}

	configValues, found, err := readJSONObject(store.ConfigPath)
	if err != nil {
		return store, err
	}
	store.ConfigFound = found
	credentialValues, credFound, err := readJSONObject(store.CredentialsPath)
	if err != nil {
		return store, err
	}
	store.CredentialsFound = credFound

	mergeProfileObject(&store, configValues, store.ConfigPath)
	mergeProfileObject(&store, credentialValues, store.CredentialsPath)

	for _, key := range []string{"profile", "defaultProfile", "currentProfile"} {
		if value := lookupAny(configValues, key); value != "" {
			store.PreferredProfile = value
			break
		}
	}
	return store, nil
}

func mergeProfileObject(store *officialProfileStore, values map[string]any, path string) {
	if len(values) == 0 {
		return
	}
	hasProfileObjects := false
	if nested, ok := nestedMap(values["profiles"]); ok {
		hasProfileObjects = true
		mergeProfiles(store, nested, path)
	}
	// Some official CLI versions nest profiles directly as top-level keys.
	for key, value := range values {
		if isOfficialGlobalKey(key) {
			continue
		}
		profileValues, ok := nestedMap(value)
		if !ok {
			continue
		}
		if key == "profiles" || key == "contexts" || key == "credentials" {
			mergeProfiles(store, profileValues, path)
			hasProfileObjects = true
			continue
		}
		if hasEndpointOrToken(profileValues) {
			hasProfileObjects = true
			mergeOneProfile(store, key, profileValues, path)
		}
	}
	if !hasProfileObjects && hasEndpointOrToken(values) {
		mergeOneProfile(store, defaultOfficialProfile, values, path)
	}
}

func mergeProfiles(store *officialProfileStore, values map[string]any, path string) {
	for name, raw := range values {
		profileValues, ok := nestedMap(raw)
		if !ok {
			continue
		}
		mergeOneProfile(store, name, profileValues, path)
	}
}

func mergeOneProfile(store *officialProfileStore, name string, values map[string]any, path string) {
	if strings.TrimSpace(name) == "" {
		return
	}
	profile := store.Profiles[name]
	profile.Name = name
	profile.ConfigPath = path
	profile.Endpoint = firstNonEmpty(profile.Endpoint, lookupAny(values, "sas-endpoint", "sasEndpoint", "endpoint", "baseURL", "baseUrl", "url", "sasServicesEndpoint"))
	profile.AccessToken = firstNonEmpty(profile.AccessToken, lookupAny(values, "access-token", "accessToken", "token"))
	profile.Username = firstNonEmpty(profile.Username, lookupAny(values, "username", "user", "userid", "userId"))
	profile.Password = firstNonEmpty(profile.Password, lookupAny(values, "password", "pass"))
	profile.ClientID = firstNonEmpty(profile.ClientID, lookupAny(values, "clientID", "clientId", "client_id"))
	profile.ClientSecret = firstNonEmpty(profile.ClientSecret, lookupAny(values, "clientSecret", "client_secret"))
	if raw := lookupAny(values, "expiry", "expiresAt", "expires-at", "expirationTimeStamp"); raw != "" && !profile.HasExpiry {
		profile.ExpiryRaw = raw
		if expiry, ok := parseProfileExpiry(values, raw); ok {
			profile.Expiry = expiry
			profile.HasExpiry = true
			profile.ExpiryParseable = true
		} else {
			store.Warnings = append(store.Warnings, fmt.Sprintf("profile %q expiry %q is not parseable as a timestamp; cached token expiry is unverified", name, raw))
		}
	}
	store.Profiles[name] = profile
}

func parseProfileExpiry(values map[string]any, raw string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, true
		}
	}
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
		// Accept seconds and milliseconds.
		if seconds > 1_000_000_000_000 {
			return time.UnixMilli(seconds), true
		}
		return time.Unix(seconds, 0), true
	}
	if value, ok := values["expiry"]; ok {
		switch typed := value.(type) {
		case float64:
			if typed > 1_000_000_000_000 {
				return time.UnixMilli(int64(typed)), true
			}
			return time.Unix(int64(typed), 0), true
		case json.Number:
			if seconds, err := typed.Int64(); err == nil {
				return time.Unix(seconds, 0), true
			}
		}
	}
	return time.Time{}, false
}

func isOfficialGlobalKey(key string) bool {
	switch key {
	case "profile", "defaultProfile", "currentProfile", "version":
		return true
	default:
		return false
	}
}

func hasEndpointOrToken(values map[string]any) bool {
	return lookupAny(values, "sas-endpoint", "sasEndpoint", "endpoint", "baseURL", "baseUrl", "url", "sasServicesEndpoint", "access-token", "accessToken", "token") != ""
}

func readJSONObject(path string) (map[string]any, bool, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	if strings.TrimSpace(string(content)) == "" {
		return nil, true, fmt.Errorf("%s is empty; repair the official sas-viya CLI profile cache or pass --profile with explicit credentials", path)
	}
	var value map[string]any
	if err := json.Unmarshal(content, &value); err != nil {
		return nil, true, fmt.Errorf("%s is not valid JSON (%v); repair the official sas-viya CLI profile cache or pass explicit credentials", path, err)
	}
	return value, true, nil
}

func (s officialProfileStore) profileNames() []string {
	names := make([]string, 0, len(s.Profiles))
	for name := range s.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s officialProfileStore) describeProfiles() string {
	names := s.profileNames()
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

// trackedString records whether a flag was supplied by the user. It lets auth
// resolution distinguish an explicit --access-token from an ambient value.
type trackedString struct {
	target *string
	set    *bool
}

func (t *trackedString) Set(value string) error {
	*t.target = value
	if t.set != nil {
		*t.set = true
	}
	return nil
}

func (t *trackedString) String() string {
	if t == nil || t.target == nil {
		return ""
	}
	return *t.target
}

func (t *trackedString) Type() string { return "string" }

func sameEndpoint(a, b string) bool {
	ua, err := url.Parse(strings.TrimSpace(a))
	if err != nil {
		return false
	}
	ub, err := url.Parse(strings.TrimSpace(b))
	if err != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Host, ub.Host) &&
		strings.TrimRight(ua.Path, "/") == strings.TrimRight(ub.Path, "/")
}

func loadCAConfig(path string) (*tls.Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	pemData, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read CA certificate %s: %w", path, err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("CA certificate %s contains no usable PEM certificates", path)
	}
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, nil
}

type authStatusResult struct {
	OK                bool     `json:"ok"`
	Reason            string   `json:"reason,omitempty"`
	NextStep          string   `json:"nextStep,omitempty"`
	ConfigParseable   bool     `json:"configParseable"`
	Ready             bool     `json:"ready"`
	RemoteVerified    bool     `json:"remoteVerified"`
	ConfigDir         string   `json:"configDir"`
	Profile           string   `json:"profile,omitempty"`
	ProfileSource     string   `json:"profileSource,omitempty"`
	Profiles          []string `json:"profiles,omitempty"`
	Endpoint          string   `json:"endpoint,omitempty"`
	EndpointSource    string   `json:"endpointSource,omitempty"`
	AuthMethod        string   `json:"authMethod,omitempty"`
	AuthSource        string   `json:"authSource,omitempty"`
	TokenPresent      bool     `json:"tokenPresent"`
	TokenExpiry       string   `json:"tokenExpiry,omitempty"`
	TokenExpirySource string   `json:"tokenExpirySource,omitempty"`
	TokenExpired      bool     `json:"tokenExpired"`
	ContextID         string   `json:"contextId,omitempty"`
	ContextName       string   `json:"contextName,omitempty"`
	Checked           bool     `json:"checked"`
	CheckIdentity     string   `json:"checkIdentity,omitempty"`
	CheckIdentityName string   `json:"checkIdentityName,omitempty"`
	CheckStatus       string   `json:"checkStatus,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	Error             string   `json:"error,omitempty"`
}

func authReadinessError(resolved cliConfig) error {
	if strings.TrimSpace(resolved.BaseURL) == "" {
		return fmt.Errorf("no SAS Viya endpoint is configured; pass --base-url, set VIYA_BASE_URL, or complete an official sas-viya login")
	}
	if _, err := viya.ParseURL(resolved.BaseURL); err != nil {
		return fmt.Errorf("the configured SAS Viya endpoint is invalid: %w", err)
	}
	if _, err := loadCAConfig(resolved.CAFile); err != nil {
		return err
	}
	if resolved.TokenExpired {
		return fmt.Errorf("the selected cached token expired at %s; obtain a fresh token for this endpoint", resolved.TokenExpiry)
	}
	if resolved.AuthMethod == "" {
		return fmt.Errorf("no usable credentials are configured; run the official sas-viya login for this profile or inject VIYA_ACCESS_TOKEN, client credentials, or username/password")
	}
	switch resolved.AuthMethod {
	case "access-token", "official-cache", "legacy-cache":
		if resolved.AccessToken == "" {
			return fmt.Errorf("the selected authentication source %q did not produce an access token", resolved.AuthSource)
		}
	case "client-credentials":
		if resolved.ClientSecret == "" {
			return fmt.Errorf("client-credentials authentication is selected but no client secret is configured")
		}
	case "password":
		if resolved.Username == "" || resolved.Password == "" {
			return fmt.Errorf("password authentication is selected but username or password is missing")
		}
	}
	return nil
}

// authStatusGuidance classifies readiness failures into a machine-readable
// reason and next step so an Agent can hand off only the required action.
func authStatusGuidance(resolved cliConfig) (string, string) {
	if strings.TrimSpace(resolved.BaseURL) == "" {
		return "missing_endpoint", "pass --base-url or set VIYA_BASE_URL for the confirmed environment, or complete an official sas-viya profile login"
	}
	if _, err := viya.ParseURL(resolved.BaseURL); err != nil {
		return "invalid_endpoint", "correct the endpoint URL for the confirmed environment"
	}
	if _, err := loadCAConfig(resolved.CAFile); err != nil {
		return "invalid_ca", "provide a readable PEM CA bundle with --ca-cert; TLS verification cannot be disabled"
	}
	if resolved.TokenExpired {
		return "token_expired", "ask the user to renew the login in their terminal (sas-viya --profile <profile> auth loginCode) or refresh managed CI credentials"
	}
	if resolved.AuthMethod == "" {
		return "missing_credentials", "ask the user to run the official sas-viya login for the confirmed profile, or inject VIYA_ACCESS_TOKEN or deployment-approved client credentials from a managed secret store"
	}
	switch resolved.AuthMethod {
	case "access-token", "official-cache", "legacy-cache":
		if resolved.AccessToken == "" {
			return "missing_token", "renew the selected authentication source; do not paste tokens into chat"
		}
	case "client-credentials":
		if resolved.ClientSecret == "" {
			return "missing_credentials", "inject the approved client secret from a managed secret store"
		}
	case "password":
		if resolved.Username == "" || resolved.Password == "" {
			return "missing_credentials", "inject the approved username/password pair from a managed secret store"
		}
	}
	return "", ""
}

func remoteCheckGuidance(err error) (string, string) {
	var apiErr *viya.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 401:
			return "unauthorized", "ask the user to complete the official sas-viya login again for this profile, or renew the injected token, then re-run auth status --check"
		case 403:
			return "forbidden", "the identity is authenticated but lacks permission; confirm the required Viya authorization with the user instead of retrying or switching profiles"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", "confirm network reachability and endpoint/CA settings, then retry the bounded check with the same confirmed profile"
	}
	return "check_failed", "inspect the redacted error and endpoint/CA settings; do not switch profiles or retry with other credentials automatically"
}

func newAuthCommand(ioStreams cliIO) *cobra.Command {
	opts := &authOptions{cfg: cliConfig{Timeout: 20 * time.Second}}
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Inspect authentication and environment selection without side effects",
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newAuthStatusCommand(ioStreams, opts))
	return cmd
}

type authOptions struct {
	cfg cliConfig
}

func newAuthStatusCommand(ioStreams cliIO, opts *authOptions) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the selected profile, endpoint, auth source, and expiry",
		Long: `Show the resolved SAS Viya endpoint, profile, authentication source, and
cached-token expiry. This command never writes the official sas-viya CLI cache
and never refreshes or exchanges credentials.

Run the official sas-viya login in your own terminal for interactive use.
For CI, inject credentials from a managed secret store. A cached bearer token
inside ~/.sas is accepted read-only; it is not an SSO or refresh-token feature.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := configFromCommand(cmd, opts.cfg)
			resolved, warnings, err := resolveConfig(cfg)
			if err != nil {
				return writeAuthStatus(ioStreams, cfg.Output, authStatusResult{
					ConfigDir:       resolved.SASConfigDir,
					ConfigParseable: false,
					Reason:          "config_error",
					NextStep:        "repair the official sas-viya cache or pass an explicit profile/--sas-config-dir; do not paste credentials into chat",
					Warnings:        warnings,
					Error:           err.Error(),
				}, exitCodeFor("auth"))
			}
			result := authStatusResult{
				ConfigParseable:   true,
				ConfigDir:         resolved.SASConfigDir,
				Profile:           resolved.Profile,
				ProfileSource:     resolved.ProfileSource,
				Endpoint:          resolved.BaseURL,
				EndpointSource:    resolved.EndpointSource,
				AuthMethod:        resolved.AuthMethod,
				AuthSource:        resolved.AuthSource,
				TokenPresent:      resolved.AccessToken != "",
				TokenExpiry:       resolved.TokenExpiry,
				TokenExpirySource: resolved.TokenExpirySource,
				TokenExpired:      resolved.TokenExpired,
				ContextID:         resolved.ContextID,
				ContextName:       resolved.ContextName,
				Warnings:          append(warnings, resolved.Warnings...),
			}
			if resolved.ProfileStore != nil {
				result.Profiles = resolved.ProfileStore.profileNames()
			}
			if readinessErr := authReadinessError(resolved); readinessErr != nil {
				result.Ready = false
				result.OK = false
				result.Error = readinessErr.Error()
				result.Reason, result.NextStep = authStatusGuidance(resolved)
			} else {
				result.Ready = true
				result.OK = true
			}
			if check {
				result.Checked = true
				if !result.Ready {
					result.CheckStatus = "not_ready"
				} else {
					tlsConfig, caErr := loadCAConfig(resolved.CAFile)
					provider, providerErr := resolved.tokenProviderWithTLS(tlsConfig)
					switch {
					case caErr != nil:
						result.OK = false
						result.CheckStatus = "failed"
						result.Error = caErr.Error()
						result.Reason, result.NextStep = "invalid_ca", "provide a readable PEM CA bundle with --ca-cert; TLS verification cannot be disabled"
					case providerErr != nil:
						result.OK = false
						result.CheckStatus = "failed"
						result.Error = providerErr.Error()
						result.Reason, result.NextStep = "credentials_rejected", "renew the configured credentials from the approved source; do not switch profiles automatically"
					default:
						baseURL, parseErr := viya.ParseURL(resolved.BaseURL)
						if parseErr != nil {
							result.OK = false
							result.CheckStatus = "failed"
							result.Error = parseErr.Error()
							result.Reason, result.NextStep = "invalid_endpoint", "correct the endpoint URL for the confirmed environment"
							break
						}
						options := []viya.Option{baseURL, viya.WithTokenProvider(provider)}
						if tlsConfig != nil {
							options = append(options, viya.WithTLSConfig(tlsConfig))
						}
						client, clientErr := viya.New(options...)
						if clientErr != nil {
							result.OK = false
							result.CheckStatus = "failed"
							result.Error = clientErr.Error()
							result.Reason, result.NextStep = remoteCheckGuidance(clientErr)
							break
						}
						timeout := resolved.Timeout
						if timeout <= 0 {
							timeout = 20 * time.Second
						}
						checkCtx, cancel := context.WithTimeout(cmd.Context(), timeout)
						user, callErr := client.GetCurrentIdentityUser(checkCtx)
						cancel()
						if callErr != nil {
							result.OK = false
							result.CheckStatus = "failed"
							result.Error = readableAuthError(callErr)
							result.Reason, result.NextStep = remoteCheckGuidance(callErr)
							break
						}
						result.RemoteVerified = true
						result.CheckStatus = "verified"
						result.CheckIdentity = user.ID
						result.CheckIdentityName = user.Name
					}
				}
			}
			if !result.OK {
				return writeAuthStatus(ioStreams, resolved.Output, result, exitCodeFor("auth"))
			}
			return writeAuthStatus(ioStreams, resolved.Output, result, 0)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "Make one read-only identity request to verify the token and endpoint")
	return cmd
}

func writeAuthStatus(ioStreams cliIO, output string, result authStatusResult, code int) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if writeErr := writeJSON(ioStreams.stdout, result); writeErr != nil {
			return writeErr
		}
	} else {
		w := ioStreams.stdout
		fmt.Fprintf(w, "config dir: %s\n", result.ConfigDir)
		fmt.Fprintf(w, "config parseable: %t\n", result.ConfigParseable)
		fmt.Fprintf(w, "ready: %t\n", result.Ready)
		if result.Checked {
			fmt.Fprintf(w, "remote check: %s\n", result.CheckStatus)
		}
		if result.Profile != "" {
			fmt.Fprintf(w, "profile: %s (%s)\n", result.Profile, result.ProfileSource)
		}
		if result.Endpoint != "" {
			fmt.Fprintf(w, "endpoint: %s (%s)\n", result.Endpoint, result.EndpointSource)
		}
		if result.AuthMethod != "" {
			fmt.Fprintf(w, "auth: %s (%s)\n", result.AuthMethod, result.AuthSource)
		}
		fmt.Fprintf(w, "token present: %t\n", result.TokenPresent)
		if result.TokenExpiry != "" {
			fmt.Fprintf(w, "token expiry: %s (%s, expired: %t)\n", result.TokenExpiry, result.TokenExpirySource, result.TokenExpired)
		}
		if result.ContextName != "" || result.ContextID != "" {
			fmt.Fprintf(w, "compute context: %s (%s)\n", result.ContextName, result.ContextID)
		}
		if result.Checked && result.RemoteVerified {
			fmt.Fprintf(w, "identity: %s (%s)\n", result.CheckIdentityName, result.CheckIdentity)
		}
		if result.Reason != "" {
			fmt.Fprintf(w, "reason: %s\n", result.Reason)
		}
		if result.NextStep != "" {
			fmt.Fprintf(w, "next: %s\n", result.NextStep)
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(w, "warning: %s\n", warning)
		}
		if result.Error != "" {
			fmt.Fprintf(w, "error: %s\n", result.Error)
		}
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
}

func readableAuthError(err error) string {
	var apiErr *viya.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 401:
			return "authentication failed (HTTP 401); the cached token is missing, expired, or rejected. Run the official sas-viya login for this profile or inject a fresh token"
		case 403:
			return "authorization failed (HTTP 403); the identity is authenticated but lacks permission for this operation"
		}
	}
	return err.Error()
}
