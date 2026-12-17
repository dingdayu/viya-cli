package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
)

type cliConfig struct {
	BaseURL      string
	ClientID     string
	ClientSecret string
	Username     string
	Password     string
	AccessToken  string
	ContextID    string
	ContextName  string
	SessionID    string
	Profile      string
	SASConfigDir string
	CAFile       string
	Timeout      time.Duration
	PollInterval time.Duration
	KeepSession  bool
	// IncludeOutput controls whether raw log/listing text is embedded in JSON.
	IncludeOutput bool
	Output        string

	// DisableOfficialCache opts out of reading ~/.sas entirely.
	DisableOfficialCache bool

	// Set flags distinguish explicit input from ambient configuration.
	BaseURLSet      bool
	AccessTokenSet  bool
	ClientSecretSet bool
	UsernameSet     bool
	PasswordSet     bool
	ProfileSet      bool
	SASConfigDirSet bool
	ContextIDSet    bool
	ContextNameSet  bool
	CAFileSet       bool

	// Resolved metadata, populated by resolveConfig.
	ProfileSource     string
	EndpointSource    string
	AuthMethod        string
	AuthSource        string
	ContextIDSource   string
	ContextNameSource string
	TokenExpiry       string
	TokenExpirySource string
	TokenExpired      bool
	Warnings          []string
	ProfileStore      *officialProfileStore

	parent context.Context
}

func newConfiguredClient(cfg cliConfig) (*viya.Client, context.Context, context.CancelFunc, cliConfig, error) {
	return newConfiguredClientContext(context.Background(), cfg)
}

// resolveConnectionConfig resolves profile, endpoint, credentials, and CA
// settings without creating a network client. It is shared by the SDK-backed
// commands and `api`.
func resolveConnectionConfig(cfg cliConfig) (cliConfig, *tls.Config, error) {
	resolved, warnings, err := resolveConfig(cfg)
	if err != nil {
		return resolved, nil, authErrorf(err)
	}
	resolved.Warnings = append(resolved.Warnings, warnings...)
	if strings.TrimSpace(resolved.BaseURL) == "" {
		return resolved, nil, authErrorf(fmt.Errorf("SAS Viya base URL is required; use --base-url, VIYA_BASE_URL, or an official sas-viya profile with sas-endpoint"))
	}
	if resolved.TokenExpired {
		return resolved, nil, authErrorf(fmt.Errorf("the selected cached token expired at %s; obtain a fresh token for this endpoint", resolved.TokenExpiry))
	}
	tlsConfig, err := loadCAConfig(resolved.CAFile)
	if err != nil {
		return resolved, nil, authErrorf(err)
	}
	return resolved, tlsConfig, nil
}

func newConfiguredClientContext(parent context.Context, cfg cliConfig) (*viya.Client, context.Context, context.CancelFunc, cliConfig, error) {
	resolved, tlsConfig, err := resolveConnectionConfig(cfg)
	if err != nil {
		return nil, nil, nil, resolved, err
	}
	provider, err := resolved.tokenProviderWithTLS(tlsConfig)
	if err != nil {
		return nil, nil, nil, resolved, authErrorf(err)
	}

	timeout := resolved.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)

	baseURLOpt, err := viya.ParseURL(resolved.BaseURL)
	if err != nil {
		cancel()
		return nil, nil, nil, resolved, err
	}
	options := []viya.Option{baseURLOpt, viya.WithTokenProvider(provider)}
	if tlsConfig != nil {
		options = append(options, viya.WithTLSConfig(tlsConfig))
	}
	client, err := viya.New(options...)
	if err != nil {
		cancel()
		return nil, nil, nil, resolved, err
	}
	return client, ctx, cancel, resolved, nil
}

// loadDefaults is kept for callers that only need configuration resolution.
func (c *cliConfig) loadDefaults() error {
	resolved, warnings, err := resolveConfig(*c)
	if err != nil {
		return err
	}
	resolved.Warnings = append(resolved.Warnings, warnings...)
	*c = resolved
	if c.BaseURL == "" {
		return fmt.Errorf("SAS Viya base URL is required")
	}
	return nil
}

// resolveConfig resolves endpoint, profile, authentication, and Compute context
// as groups. It does not require credentials so `auth status` can explain a
// missing or expired login without changing anything.
func resolveConfig(cfg cliConfig) (cliConfig, []string, error) {
	var warnings []string
	output, err := normalizeOutput(cfg.Output)
	if err != nil {
		return cfg, warnings, err
	}
	cfg.Output = output

	home, _ := os.UserHomeDir()
	if cfg.SASConfigDir == "" && home != "" {
		cfg.SASConfigDir = filepath.Join(home, ".sas")
	}

	var legacyConfig, legacyCredentials map[string]any
	store := &officialProfileStore{Profiles: map[string]officialProfile{}}
	envProfileSelected := env("SAS_CLI_PROFILE", "VIYA_PROFILE", "SAS_PROFILE") != ""
	explicitEndpoint := cfg.BaseURLSet || cfg.BaseURL != "" || env("VIYA_BASE_URL", "SAS_VIYA_URL", "SAS_SERVICES_ENDPOINT", "SAS_BASE_URL") != ""
	explicitAuth := cfg.AccessTokenSet || cfg.AccessToken != "" || cfg.ClientSecretSet || cfg.ClientSecret != "" || cfg.PasswordSet || cfg.Password != "" ||
		env("VIYA_ACCESS_TOKEN", "SAS_ACCESS_TOKEN", "ACCESS_TOKEN", "VIYA_CLIENT_SECRET", "SAS_CLIENT_SECRET", "VIYA_PASSWORD", "SAS_PASSWORD") != ""
	readOfficialCache := !cfg.DisableOfficialCache && cfg.SASConfigDir != "" &&
		(cfg.ProfileSet || envProfileSelected || !(explicitEndpoint && explicitAuth))
	if !readOfficialCache {
		if !cfg.DisableOfficialCache && cfg.SASConfigDir != "" && explicitEndpoint && explicitAuth {
			warnings = append(warnings, "official sas-viya cache was not read because the endpoint and credentials were supplied explicitly; no cached profile can override them")
		}
	} else {
		configValues, _, err := readJSONObject(filepath.Join(cfg.SASConfigDir, "config.json"))
		if err != nil {
			return cfg, warnings, err
		}
		credentialValues, _, err := readJSONObject(filepath.Join(cfg.SASConfigDir, "credentials.json"))
		if err != nil {
			return cfg, warnings, err
		}
		legacyConfig = configValues
		legacyCredentials = credentialValues
		loaded, err := loadOfficialProfiles(cfg.SASConfigDir)
		if err != nil {
			return cfg, warnings, err
		}
		store = &loaded
		cfg.ProfileStore = store
		warnings = append(warnings, store.Warnings...)
	}

	profileName, profileSource, err := selectProfile(cfg, store, legacyConfig, legacyCredentials)
	if err != nil {
		return cfg, warnings, err
	}
	cfg.Profile = profileName
	cfg.ProfileSource = profileSource

	profile, hasOfficialProfile := store.Profiles[profileName]
	legacy, legacyAmbiguous := legacyProfileValues(legacyConfig, legacyCredentials, profileName)
	if legacyAmbiguous {
		return cfg, warnings, fmt.Errorf("multiple legacy profile containers exist but no profile was selected; pass --profile or set SAS_CLI_PROFILE. Available official profiles: %s", store.describeProfiles())
	}

	endpoint := firstNonEmpty(cfg.BaseURL, env("VIYA_BASE_URL", "SAS_VIYA_URL", "SAS_SERVICES_ENDPOINT", "SAS_BASE_URL"))
	switch {
	case cfg.BaseURLSet || cfg.BaseURL != "":
		cfg.EndpointSource = "cli"
	case endpoint != "":
		cfg.EndpointSource = "env"
	case lookupAny(legacy, "baseURL", "baseUrl", "sas-endpoint", "sasEndpoint", "endpoint", "url", "sasServicesEndpoint") != "":
		endpoint = lookupAny(legacy, "baseURL", "baseUrl", "sas-endpoint", "sasEndpoint", "endpoint", "url", "sasServicesEndpoint")
		cfg.EndpointSource = "profile"
	case hasOfficialProfile && profile.Endpoint != "":
		endpoint = profile.Endpoint
		cfg.EndpointSource = "profile"
	}
	if endpoint == "" {
		endpoint = firstNonEmpty(profile.Endpoint, lookupAny(legacyConfig, "baseURL", "baseUrl", "sas-endpoint", "endpoint", "url", "sasServicesEndpoint"))
		if endpoint != "" {
			cfg.EndpointSource = "profile"
		}
	}
	cfg.BaseURL = endpoint

	// A profile selected together with a different explicit endpoint is a
	// cross-environment mix. Refuse it rather than sending that profile's
	// cached bearer to another deployment.
	if profile.Name != "" && profile.Endpoint != "" && endpoint != "" && !sameEndpoint(profile.Endpoint, endpoint) {
		if cfg.ProfileSet || cfg.EndpointSource == "cli" || cfg.EndpointSource == "env" {
			// Do not echo either endpoint here: URLs may contain user info,
			// credentials, queries, or fragments. Keep the actionable profile
			// mismatch diagnostic compact and redacted.
			return cfg, warnings, fmt.Errorf("profile %q is bound to a different SAS Viya endpoint than the selected endpoint; refusing to mix profile %q with another environment. Run the official sas-viya login for this endpoint, pass --access-token explicitly, or pass --profile for the matching endpoint", profile.Name, profile.Name)
		}
	}

	cfg.ClientID = firstNonEmpty(cfg.ClientID, env("VIYA_CLIENT_ID", "SAS_CLIENT_ID"), lookupAny(legacy, "clientID", "clientId", "client_id"), profile.ClientID, "go-viya")
	cfg.ClientSecret = firstNonEmpty(cfg.ClientSecret, env("VIYA_CLIENT_SECRET", "SAS_CLIENT_SECRET"), lookupAny(legacy, "clientSecret", "client_secret"), profile.ClientSecret)
	cfg.Username = firstNonEmpty(cfg.Username, env("VIYA_USERNAME", "SAS_USERNAME", "SAS_USER"), lookupAny(legacy, "username", "user", "userid", "userId"), profile.Username)
	cfg.Password = firstNonEmpty(cfg.Password, env("VIYA_PASSWORD", "SAS_PASSWORD"), lookupAny(legacy, "password", "pass"), profile.Password)

	explicitToken := firstNonEmpty(cfg.AccessToken, env("VIYA_ACCESS_TOKEN", "SAS_ACCESS_TOKEN", "ACCESS_TOKEN"))
	legacyToken := lookupAny(legacy, "accessToken", "access_token", "token")
	officialToken := ""
	if hasOfficialProfile {
		officialToken = profile.AccessToken
	}
	cachedToken, cachedTokenSource := "", ""
	switch {
	case officialToken != "":
		cachedToken, cachedTokenSource = officialToken, "official-cache"
	case legacyToken != "":
		cachedToken, cachedTokenSource = legacyToken, "legacy-cache"
	}
	explicitCredential := credentialSource(cfg, "client-secret") == "cli" || credentialSource(cfg, "client-secret") == "env" ||
		credentialSource(cfg, "password") == "cli" || credentialSource(cfg, "password") == "env"
	switch {
	case cfg.AccessTokenSet || cfg.AccessToken != "":
		cfg.AuthSource = "cli"
		cfg.AuthMethod = "access-token"
	case explicitToken != "":
		cfg.AccessToken = explicitToken
		cfg.AuthSource = "env"
		cfg.AuthMethod = "access-token"
	case cachedToken != "" && !explicitCredential:
		cfg.AccessToken = cachedToken
		cfg.AuthSource = cachedTokenSource
		cfg.AuthMethod = cachedTokenSource
	}
	if cfg.AccessToken == "" {
		switch {
		case cfg.ClientSecret != "" && cfg.Username == "" && cfg.Password == "":
			cfg.AuthMethod = "client-credentials"
			cfg.AuthSource = credentialSource(cfg, "client-secret")
		case cfg.Username != "" && cfg.Password != "":
			cfg.AuthMethod = "password"
			cfg.AuthSource = credentialSource(cfg, "password")
		}
	}

	if cfg.AuthMethod == "official-cache" {
		cfg.TokenExpirySource = "official-cache"
		if profile.HasExpiry {
			cfg.TokenExpiry = profile.Expiry.UTC().Format(time.RFC3339)
			if time.Now().After(profile.Expiry) {
				cfg.TokenExpired = true
				warnings = append(warnings, fmt.Sprintf("cached access token for profile %q expired at %s; run the official sas-viya login for that profile or inject a fresh token. This CLI does not refresh tokens", profile.Name, cfg.TokenExpiry))
			}
		} else if profile.ExpiryRaw != "" {
			warnings = append(warnings, fmt.Sprintf("cached token for profile %q has an unverified expiry; confirm the official CLI cache format for the target version", profile.Name))
		}
	} else if cfg.AuthMethod == "legacy-cache" {
		cfg.TokenExpirySource = "legacy-cache"
		warnings = append(warnings, "cached token was read from the legacy profile layout; its expiry is not paired with this token and remains unverified")
	}

	contextID := firstNonEmpty(cfg.ContextID, env("VIYA_COMPUTE_CONTEXT_ID", "SAS_COMPUTE_CONTEXT_ID"))
	cfg.ContextIDSource = "env"
	if cfg.ContextIDSet || cfg.ContextID != "" {
		cfg.ContextIDSource = "cli"
		contextID = cfg.ContextID
	} else if lookupAny(legacy, "computeContextId", "contextId", "functionContextId") != "" {
		contextID = lookupAny(legacy, "computeContextId", "contextId", "functionContextId")
		cfg.ContextIDSource = "profile"
	}
	cfg.ContextID = contextID

	contextName := firstNonEmpty(cfg.ContextName, env("VIYA_COMPUTE_CONTEXT_NAME", "SAS_COMPUTE_CONTEXT_NAME"))
	cfg.ContextNameSource = "env"
	if cfg.ContextNameSet || cfg.ContextName != "" {
		cfg.ContextNameSource = "cli"
		contextName = cfg.ContextName
	} else if lookupAny(legacy, "computeContextName", "contextName", "functionContextName") != "" {
		contextName = lookupAny(legacy, "computeContextName", "contextName", "functionContextName")
		cfg.ContextNameSource = "profile"
	}
	cfg.ContextName = contextName

	return cfg, warnings, nil
}

func credentialSource(cfg cliConfig, kind string) string {
	if (kind == "client-secret" && (cfg.ClientSecretSet || cfg.ClientSecret != "")) || (kind == "password" && (cfg.PasswordSet || cfg.Password != "")) {
		return "cli"
	}
	for _, name := range []string{"VIYA_CLIENT_SECRET", "SAS_CLIENT_SECRET", "VIYA_PASSWORD", "SAS_PASSWORD"} {
		if os.Getenv(name) != "" {
			return "env"
		}
	}
	return "profile"
}

func selectProfile(cfg cliConfig, store *officialProfileStore, legacyConfig, legacyCredentials map[string]any) (string, string, error) {
	if cfg.ProfileSet && strings.TrimSpace(cfg.Profile) != "" {
		return requireProfile(cfg.Profile, store, legacyConfig, legacyCredentials, "cli")
	}
	if value := env("SAS_CLI_PROFILE"); value != "" {
		return requireProfile(value, store, legacyConfig, legacyCredentials, "SAS_CLI_PROFILE")
	}
	if value := env("VIYA_PROFILE", "SAS_PROFILE"); value != "" {
		return requireProfile(value, store, legacyConfig, legacyCredentials, "env")
	}
	if store.PreferredProfile != "" {
		return requireProfile(store.PreferredProfile, store, legacyConfig, legacyCredentials, "profile-cache")
	}
	if _, ok := store.Profiles[defaultOfficialProfile]; ok {
		return defaultOfficialProfile, "default", nil
	}
	if len(store.Profiles) == 1 {
		for name := range store.Profiles {
			return name, "only-candidate", nil
		}
	}
	if len(store.Profiles) > 1 {
		return "", "", fmt.Errorf("multiple official sas-viya profiles are available (%s); pass --profile or set SAS_CLI_PROFILE instead of relying on file order", store.describeProfiles())
	}
	names := legacyProfileNames(legacyConfig, legacyCredentials)
	if len(names) == 1 {
		return names[0], "legacy", nil
	}
	if len(names) > 1 {
		return "", "", fmt.Errorf("multiple legacy profiles are available (%s); pass --profile or set SAS_CLI_PROFILE instead of relying on file order", strings.Join(names, ", "))
	}
	return "", "flat", nil
}

func requireProfile(name string, store *officialProfileStore, legacyConfig, legacyCredentials map[string]any, source string) (string, string, error) {
	name = strings.TrimSpace(name)
	if _, ok := store.Profiles[name]; ok {
		return name, source, nil
	}
	for _, candidate := range legacyProfileNames(legacyConfig, legacyCredentials) {
		if candidate == name {
			return name, source, nil
		}
	}
	return "", "", fmt.Errorf("profile %q was not found; available official profiles: %s. Run the official sas-viya login for that profile or pass --profile with an existing name", name, store.describeProfiles())
}

func legacyProfileNames(configValues, credentialValues map[string]any) []string {
	seen := map[string]bool{}
	for _, values := range []map[string]any{configValues, credentialValues} {
		for _, container := range []string{"profiles", "contexts", "credentials"} {
			nested, ok := nestedMap(values[container])
			if !ok {
				continue
			}
			for name := range nested {
				seen[name] = true
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// legacyProfileValues returns merged flat and nested legacy values. When no
// profile is selected and several nested profiles exist, it reports ambiguity
// instead of selecting by map order.
func legacyProfileValues(configValues, credentialValues map[string]any, profile string) (map[string]any, bool) {
	merged := map[string]any{}
	for _, values := range []map[string]any{configValues, credentialValues} {
		if len(values) == 0 {
			continue
		}
		for key, value := range values {
			if key == "profiles" || key == "contexts" || key == "credentials" {
				continue
			}
			merged[key] = value
		}
	}
	for _, values := range []map[string]any{configValues, credentialValues} {
		for _, container := range []string{"profiles", "contexts", "credentials"} {
			nested, ok := nestedMap(values[container])
			if !ok {
				continue
			}
			if profile != "" {
				if values, ok := nestedMap(nested[profile]); ok {
					for key, value := range values {
						merged[key] = value
					}
				}
				continue
			}
			if len(nested) > 1 {
				return merged, true
			}
			for _, candidate := range nested {
				if values, ok := nestedMap(candidate); ok {
					for key, value := range values {
						merged[key] = value
					}
				}
			}
		}
	}
	return merged, false
}

func (c cliConfig) tokenProvider() (viya.TokenProvider, error) {
	return c.tokenProviderWithTLS(nil)
}

func (c cliConfig) tokenProviderWithTLS(tlsConfig *tls.Config) (viya.TokenProvider, error) {
	var tokenClient *http.Client
	if tlsConfig != nil {
		tokenClient = &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig.Clone()}}
	}
	return c.tokenProviderWithHTTPClient(tokenClient)
}

// tokenProviderWithHTTPClient creates the configured SDK token provider while
// allowing callers to supply the token HTTP client (for TLS or redirect
// policy). Passing nil preserves the SDK default client.
func (c cliConfig) tokenProviderWithHTTPClient(tokenClient *http.Client) (viya.TokenProvider, error) {
	if c.AccessToken != "" {
		return staticTokenProvider(c.AccessToken), nil
	}
	baseURL, err := url.Parse(c.BaseURL)
	if err != nil {
		return nil, err
	}
	tokenOptions := []viya.TokenProviderOption{}
	if tokenClient != nil {
		tokenOptions = append(tokenOptions, viya.WithTokenHTTPClient(tokenClient))
	}
	if c.ClientSecret != "" && c.Username == "" && c.Password == "" {
		return viya.NewClientCredentialsTokenProviderWithOptions(c.ClientID, c.ClientSecret, baseURL, tokenOptions...)
	}
	if c.Username != "" && c.Password != "" {
		tokenOptions = append(tokenOptions, viya.WithOAuthClient(c.ClientID, c.ClientSecret))
		return viya.NewPasswordTokenProvider(c.Username, c.Password, baseURL, tokenOptions...)
	}
	return nil, fmt.Errorf("credentials are required; run `viya-cli auth status`, complete the official sas-viya login for the selected profile, or inject VIYA_ACCESS_TOKEN, client credentials, or username/password. Password grant depends on the target deployment's SAS Logon configuration")
}

func configFromCommand(_ *cobra.Command, cfg cliConfig) cliConfig {
	return cfg
}

func lookupProfile(values map[string]any, profile string, keys ...string) string {
	nested, ambiguous := legacyProfileValues(nil, values, profile)
	if ambiguous {
		return ""
	}
	if value := lookupAny(nested, keys...); value != "" {
		return value
	}
	if profile != "" {
		if profileValues, ok := nestedMap(values[profile]); ok {
			if value := lookupAny(profileValues, keys...); value != "" {
				return value
			}
		}
	}
	for _, container := range []string{"profiles", "contexts", "credentials"} {
		containerValues, ok := nestedMap(values[container])
		if !ok {
			continue
		}
		if profile != "" {
			if profileValues, ok := nestedMap(containerValues[profile]); ok {
				if value := lookupAny(profileValues, keys...); value != "" {
					return value
				}
			}
			continue
		}
		if len(containerValues) == 1 {
			for _, candidate := range containerValues {
				if profileValues, ok := nestedMap(candidate); ok {
					if value := lookupAny(profileValues, keys...); value != "" {
						return value
					}
				}
			}
		}
	}
	return ""
}

func lookupAny(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key]; ok {
			if text := stringValue(value); text != "" {
				return text
			}
		}
	}
	return ""
}

func nestedMap(value any) (map[string]any, bool) {
	nested, ok := value.(map[string]any)
	return nested, ok
}

func stringValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	case json.Number:
		return v.String()
	case float64:
		return fmt.Sprintf("%v", v)
	default:
		return ""
	}
}

func env(names ...string) string {
	for _, name := range names {
		if value := os.Getenv(name); value != "" {
			return value
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func requireFlag(name string, value string) error {
	if strings.TrimSpace(value) == "" {
		return usageErrorf("--%s is required", name)
	}
	return nil
}
