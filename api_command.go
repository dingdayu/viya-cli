package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/dingdayu/go-viya"
	"github.com/itchyny/gojq"
	"github.com/spf13/cobra"
)

const maxAPIPageBytes = 32 * 1024 * 1024

type apiOptions struct {
	cfg cliConfig

	method    string
	methodSet bool
	headers   []string
	fields    []apiFieldSpec
	input     string
	inputSet  bool
	include   bool
	silent    bool
	paginate  bool
	slurp     bool
	maxPages  int
	maxSet    bool
	jqExpr    string
	jqSet     bool
	tmplText  string
	tmplSet   bool
}

type apiFieldSpec struct {
	typed bool
	raw   string
}

type apiFieldFlag struct {
	specs *[]apiFieldSpec
	typed bool
}

func (f *apiFieldFlag) Set(value string) error {
	*f.specs = append(*f.specs, apiFieldSpec{typed: f.typed, raw: value})
	return nil
}

func (f *apiFieldFlag) String() string { return "" }

func (f *apiFieldFlag) Type() string { return "key=value" }

func newAPICommand(ioStreams cliIO) *cobra.Command {
	opts := &apiOptions{
		cfg: cliConfig{Timeout: 5 * time.Minute},
	}
	cmd := &cobra.Command{
		Use:   "api <endpoint>",
		Short: "Make an authenticated SAS Viya REST request",
		Long: `Make an authenticated REST request to the configured SAS Viya deployment.

The endpoint is a Viya service path such as reports/reports (a leading slash is
optional). Complete URLs are not accepted. Without a method or body, the request
uses GET; fields or --input make the inferred method POST. Use -X GET explicitly
for queries so the method does not depend on the presence of fields.

Authentication, profile selection, CA handling, timeout, and OAuth reuse the
normal CLI configuration; service and OAuth requests use the same normalized
base URL including any gateway path prefix. Redirects are never followed for
service or OAuth requests, and write requests are not retried. Terminal output
is checked across the whole stream, while files and pipes keep exact bytes.
--silent still reads response bodies so read failures are reported; an HTTP
401/403 response keeps exit code 3 and reports both the status and body read
failure. Error diagnostics use local standard status text, never a server reason
phrase. Terminal protection applies only to an actual TTY, so files, pipes, and
empty devices keep exact bytes. --jq uses built-in gojq and --template uses Go
text/template: JSON numbers are classified by numeric value (2.0 and 2e0 are
integers); integer values in the signed 64-bit range compare as int64, ordinary
non-integer decimals compare as float64 when finite and not underflowing to
zero, and out-of-range integers or overflowing/underflowing decimals stay exact
text without silent rounding. A successful api request proves only that the
HTTP exchange and selected output mode succeeded; it is not job success, QC, or
delivery evidence.`,
		Example: `  viya-cli api reports/reports --profile demo -X GET \
    -F limit=20 -f 'filter=eq(name,"Example report")'
  viya-cli api files/files/example-id -i --silent
  viya-cli api files/files/example-id/content > example.bin
  viya-cli api reports/reports -X GET -F limit=50 --paginate --jq '.items[].name'
  viya-cli api reports/reports -X GET --paginate --slurp`,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.methodSet = cmd.Flags().Changed("method")
			opts.inputSet = cmd.Flags().Changed("input")
			opts.maxSet = cmd.Flags().Changed("max-pages")
			opts.jqSet = cmd.Flags().Changed("jq")
			opts.tmplSet = cmd.Flags().Changed("template")
			if len(args) != 1 {
				return failAPI(ioStreams, "exactly one endpoint argument is required", 2)
			}
			plan, err := prepareAPILocal(ioStreams, opts, args[0])
			if err != nil {
				return failAPI(ioStreams, err.Error(), 2)
			}
			if plan.inputCloser != nil {
				defer plan.inputCloser.Close()
			}

			resolved, tlsConfig, err := resolveConnectionConfig(opts.cfg)
			if err != nil {
				return failAPI(ioStreams, "authentication failed: "+err.Error(), 3)
			}
			baseURL, err := parseAPIBaseURL(resolved.BaseURL)
			if err != nil {
				return failAPI(ioStreams, "authentication failed: configured SAS Viya base URL is invalid", 3)
			}
			initialURL, err := buildInitialAPIURL(baseURL, plan.endpoint)
			if err != nil {
				return failAPI(ioStreams, err.Error(), 2)
			}
			appendAPIQueryFields(initialURL, plan.queryFields)
			if err := validateAPITargetURL(baseURL, initialURL); err != nil {
				return failAPI(ioStreams, "invalid endpoint: "+err.Error(), 2)
			}

			timeout := resolved.Timeout
			if timeout <= 0 {
				timeout = 5 * time.Minute
			}
			parent := cmd.Context()
			if parent == nil {
				parent = context.Background()
			}
			ctx, cancel := context.WithTimeout(parent, timeout)
			defer cancel()

			// The service URL and the SDK token provider must use the same
			// normalized base URL, including gateway path prefixes without a
			// trailing slash. Other commands keep their existing config path.
			authConfig := resolved
			authConfig.BaseURL = baseURL.String()
			tokenClient := newAPIHTTPClient(tlsConfig, timeout)
			provider, err := authConfig.tokenProviderWithHTTPClient(tokenClient)
			if err != nil {
				return failAPI(ioStreams, "authentication failed: "+err.Error(), 3)
			}
			serviceClient := newAPIHTTPClient(tlsConfig, 0)
			output := newAPIOutputWriter(ioStreams.stdout)
			execErr := executeAPIRequests(ctx, output, serviceClient, provider, baseURL, initialURL, plan)
			finishErr := output.Finish()
			finalErr := combineAPIExecutionAndFinishError(execErr, finishErr)
			if finalErr != nil {
				var apiErr apiCommandError
				if errors.As(finalErr, &apiErr) {
					return failAPI(ioStreams, apiErr.message, apiErr.code)
				}
				return failAPI(ioStreams, finalErr.Error(), apiErrorCode(finalErr))
			}
			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&opts.method, "method", "X", "", "HTTP method: GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
	flags.StringArrayVarP(&opts.headers, "header", "H", nil, "Extra request header in 'Name: value' form (repeatable)")
	flags.VarP(&apiFieldFlag{specs: &opts.fields, typed: false}, "raw-field", "f", "String field key=value (repeatable)")
	flags.VarP(&apiFieldFlag{specs: &opts.fields, typed: true}, "field", "F", "Typed field key=value; @file/@- reads text (repeatable)")
	flags.StringVar(&opts.input, "input", "", "Send a file as the complete request body, or - for stdin")
	flags.BoolVarP(&opts.include, "include", "i", false, "Include HTTP status line and response headers before the body")
	flags.BoolVar(&opts.silent, "silent", false, "Suppress the response body while keeping errors and exit codes")
	flags.BoolVar(&opts.paginate, "paginate", false, "Follow Viya collection next links until exhausted")
	flags.BoolVar(&opts.slurp, "slurp", false, "Wrap all paginated pages in one JSON array (requires --paginate)")
	flags.IntVar(&opts.maxPages, "max-pages", 1000, "Maximum number of pages to request with --paginate")
	flags.StringVarP(&opts.jqExpr, "jq", "q", "", "Format successful JSON responses with built-in gojq")
	flags.StringVarP(&opts.tmplText, "template", "t", "", "Format successful JSON responses with a Go text/template (int64/float64 by numeric value; out-of-range or underflowing values stay exact)")
	addConnectionFlags(flags, &opts.cfg)
	return cmd
}

func failAPI(ioStreams cliIO, message string, code int) error {
	if message != "" {
		fmt.Fprintln(ioStreams.stderr, "api: "+message)
	}
	return exitError{code: code}
}

type apiCommandError struct {
	code    int
	message string
}

func (e apiCommandError) Error() string { return e.message }

func newAPICommandError(code int, format string, args ...any) apiCommandError {
	return apiCommandError{code: code, message: fmt.Sprintf(format, args...)}
}

type apiEndpoint struct {
	escapedPath string
	rawQuery    string
}

func parseAPIEndpoint(raw string) (apiEndpoint, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return apiEndpoint{}, fmt.Errorf("endpoint is required")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return apiEndpoint{}, fmt.Errorf("endpoint contains invalid control characters")
	}
	if strings.Contains(raw, "#") {
		return apiEndpoint{}, fmt.Errorf("endpoint must not include a fragment")
	}
	if strings.HasPrefix(raw, "//") {
		return apiEndpoint{}, fmt.Errorf("endpoint must be a service path, not a network-path reference")
	}
	if strings.Contains(raw, "\\") {
		return apiEndpoint{}, fmt.Errorf("endpoint contains an ambiguous path separator")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return apiEndpoint{}, fmt.Errorf("endpoint is not a valid URL path")
	}
	if parsed.IsAbs() || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil || parsed.Opaque != "" || parsed.Fragment != "" {
		return apiEndpoint{}, fmt.Errorf("endpoint must be a Viya service path without scheme or host")
	}
	escapedPath := parsed.EscapedPath()
	if err := validateAPIPathText(escapedPath); err != nil {
		return apiEndpoint{}, fmt.Errorf("endpoint path is invalid: %v", err)
	}
	return apiEndpoint{escapedPath: escapedPath, rawQuery: parsed.RawQuery}, nil
}

func parseAPIBaseURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if parsed.Opaque != "" || parsed.User != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid base URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported base URL scheme")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, fmt.Errorf("base URL must not include a query or fragment")
	}
	parsed.Scheme = scheme
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if parsed.RawPath != "" {
		parsed.RawPath = strings.TrimRight(parsed.RawPath, "/")
	}
	if err := validateAPIURLPath(parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}

func validateAPIPathText(escapedPath string) error {
	if strings.Contains(escapedPath, "\\") {
		return fmt.Errorf("backslash separators are not allowed")
	}
	decoded, err := url.PathUnescape(escapedPath)
	if err != nil {
		return fmt.Errorf("malformed percent encoding")
	}
	if strings.Contains(decoded, "\\") {
		return fmt.Errorf("backslash separators are not allowed")
	}
	for _, r := range decoded {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("control characters are not allowed")
		}
	}
	for _, segment := range strings.Split(decoded, "/") {
		if segment == "." || segment == ".." {
			return fmt.Errorf("path traversal segments are not allowed")
		}
	}
	return nil
}

func validateAPIURLPath(u *url.URL) error {
	if u == nil || u.Opaque != "" || u.User != nil {
		return fmt.Errorf("invalid target URL")
	}
	return validateAPIPathText(u.EscapedPath())
}

func effectiveAPIPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func sameAPIOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectiveAPIPort(a) == effectiveAPIPort(b)
}

func checkAPIPrefix(base, target *url.URL) error {
	prefix := strings.TrimRight(base.Path, "/")
	if prefix == "" {
		if target.Path != "" && !strings.HasPrefix(target.Path, "/") {
			return fmt.Errorf("target path is not absolute")
		}
		return nil
	}
	if target.Path == prefix || strings.HasPrefix(target.Path, prefix+"/") {
		return nil
	}
	return fmt.Errorf("target path is outside the configured Viya base path prefix")
}

func validateAPITargetURL(base, target *url.URL) error {
	if target == nil || target.Opaque != "" || target.User != nil {
		return fmt.Errorf("target URL is invalid")
	}
	if target.Fragment != "" || target.RawFragment != "" {
		return fmt.Errorf("target URL must not include a fragment")
	}
	if !sameAPIOrigin(base, target) {
		return fmt.Errorf("target URL changes the configured origin")
	}
	if err := validateAPIURLPath(target); err != nil {
		return err
	}
	if err := checkAPIPrefix(base, target); err != nil {
		return err
	}
	return nil
}

func buildInitialAPIURL(base *url.URL, endpoint apiEndpoint) (*url.URL, error) {
	baseEscaped := strings.TrimRight(base.EscapedPath(), "/")
	epPath := endpoint.escapedPath
	epPath = strings.TrimPrefix(epPath, "/")
	combinedEscaped := baseEscaped + "/" + epPath
	decoded, err := url.PathUnescape(combinedEscaped)
	if err != nil {
		return nil, fmt.Errorf("endpoint path contains malformed percent encoding")
	}
	target := &url.URL{
		Scheme:   strings.ToLower(base.Scheme),
		Host:     base.Host,
		Path:     decoded,
		RawQuery: endpoint.rawQuery,
	}
	if combinedEscaped != "" {
		target.RawPath = combinedEscaped
	}
	if err := validateAPITargetURL(base, target); err != nil {
		return nil, fmt.Errorf("endpoint is outside the configured SAS Viya path: %v", err)
	}
	return target, nil
}

type apiQueryField struct {
	key   string
	value string
}

func appendAPIQueryFields(target *url.URL, fields []apiQueryField) {
	if target == nil || len(fields) == 0 {
		return
	}
	var query strings.Builder
	query.WriteString(target.RawQuery)
	for _, field := range fields {
		if query.Len() > 0 && !strings.HasSuffix(query.String(), "&") {
			query.WriteByte('&')
		}
		query.WriteString(url.QueryEscape(field.key))
		query.WriteByte('=')
		query.WriteString(url.QueryEscape(field.value))
	}
	target.RawQuery = query.String()
}

type apiRequestHeader struct {
	name  string
	value string
}

func isAPIHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func isForbiddenAPIHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "host", "cookie",
		"content-length", "transfer-encoding", "connection", "proxy-connection",
		"keep-alive", "upgrade", "te", "trailer", "set-cookie":
		return true
	default:
		return false
	}
}

func parseAPIHeader(raw string) (apiRequestHeader, error) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return apiRequestHeader{}, fmt.Errorf("header contains invalid newline or control characters")
	}
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return apiRequestHeader{}, fmt.Errorf("header must use 'Name: value' form")
	}
	name := strings.TrimSpace(raw[:colon])
	value := strings.TrimSpace(raw[colon+1:])
	if !isAPIHeaderName(name) {
		return apiRequestHeader{}, fmt.Errorf("invalid HTTP header name")
	}
	if isForbiddenAPIHeader(name) {
		return apiRequestHeader{}, fmt.Errorf("header %s cannot be overridden by --header", name)
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < 0x20 && c != '\t' || c == 0x7f {
			return apiRequestHeader{}, fmt.Errorf("header value contains invalid control characters")
		}
	}
	return apiRequestHeader{name: name, value: value}, nil
}

type apiFieldKeyKind int

const (
	apiFieldScalar apiFieldKeyKind = iota
	apiFieldArray
	apiFieldObject
)

type apiFieldKey struct {
	kind apiFieldKeyKind
	top  string
	sub  string
}

func parseAPIJSONFieldKey(key string) (apiFieldKey, error) {
	if key == "" {
		return apiFieldKey{}, fmt.Errorf("field key must not be empty")
	}
	open := strings.IndexByte(key, '[')
	if open < 0 {
		if strings.ContainsAny(key, "[]") {
			return apiFieldKey{}, fmt.Errorf("field key %q has malformed brackets", key)
		}
		return apiFieldKey{kind: apiFieldScalar, top: key}, nil
	}
	if open == 0 || !strings.HasSuffix(key, "]") {
		return apiFieldKey{}, fmt.Errorf("field key %q has malformed brackets", key)
	}
	top := key[:open]
	if strings.ContainsAny(top, "[]") {
		return apiFieldKey{}, fmt.Errorf("field key %q has malformed brackets", key)
	}
	inner := key[open+1 : len(key)-1]
	if strings.ContainsAny(inner, "[]") {
		return apiFieldKey{}, fmt.Errorf("field key %q has malformed brackets", key)
	}
	if inner == "" {
		return apiFieldKey{kind: apiFieldArray, top: top}, nil
	}
	return apiFieldKey{kind: apiFieldObject, top: top, sub: inner}, nil
}

func splitAPIFieldSpec(raw string) (key, value string, hasValue bool) {
	if idx := strings.IndexByte(raw, '='); idx >= 0 {
		return raw[:idx], raw[idx+1:], true
	}
	return raw, "", false
}

func readAPIFieldText(value string, stdin io.Reader) (string, bool, error) {
	if !strings.HasPrefix(value, "@") {
		if !utf8.ValidString(value) {
			return "", false, fmt.Errorf("field value must be valid UTF-8; use --input for arbitrary bytes")
		}
		return value, false, nil
	}
	path := value[1:]
	if path == "" {
		return "", false, fmt.Errorf("field @file requires a path or - for stdin")
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", false, fmt.Errorf("read field input: %v", err)
	}
	if !utf8.Valid(data) {
		return "", false, fmt.Errorf("field input must be valid UTF-8; use --input for arbitrary bytes")
	}
	return string(data), true, nil
}

func isAPIJSONInteger(value string) bool {
	if value == "" {
		return false
	}
	i := 0
	if value[0] == '-' {
		i++
		if i == len(value) {
			return false
		}
	}
	if value[i] == '0' {
		return i == len(value)-1
	}
	if value[i] < '1' || value[i] > '9' {
		return false
	}
	for i++; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func convertAPIJSONFieldValue(value string) any {
	switch value {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	}
	if isAPIJSONInteger(value) {
		return json.Number(value)
	}
	return value
}

type apiParsedJSONField struct {
	key        apiFieldKey
	value      any
	emptyArray bool
}

func buildAPIJSONBody(fields []apiParsedJSONField) ([]byte, error) {
	type node struct {
		kind          apiFieldKeyKind
		scalar        any
		array         []any
		emptyDeclared bool
		object        map[string]any
	}
	nodes := map[string]*node{}
	for _, field := range fields {
		top := field.key.top
		current := nodes[top]
		switch field.key.kind {
		case apiFieldScalar:
			if current != nil {
				return nil, fmt.Errorf("field %q conflicts with an earlier value or structure", top)
			}
			nodes[top] = &node{kind: apiFieldScalar, scalar: field.value}
		case apiFieldArray:
			if current == nil {
				current = &node{kind: apiFieldArray, array: []any{}}
				nodes[top] = current
			} else if current.kind != apiFieldArray {
				return nil, fmt.Errorf("field %q conflicts with an earlier value or structure", top)
			}
			if field.emptyArray {
				if current.emptyDeclared || len(current.array) > 0 {
					return nil, fmt.Errorf("empty array declaration for %q cannot be combined with other array fields", top)
				}
				current.emptyDeclared = true
			} else {
				if current.emptyDeclared {
					return nil, fmt.Errorf("array elements for %q cannot be combined with an empty array declaration", top)
				}
				current.array = append(current.array, field.value)
			}
		case apiFieldObject:
			if current == nil {
				current = &node{kind: apiFieldObject, object: map[string]any{}}
				nodes[top] = current
			} else if current.kind != apiFieldObject {
				return nil, fmt.Errorf("field %q conflicts with an earlier value or structure", top)
			}
			if _, exists := current.object[field.key.sub]; exists {
				return nil, fmt.Errorf("duplicate field %q", top+"["+field.key.sub+"]")
			}
			current.object[field.key.sub] = field.value
		}
	}
	root := make(map[string]any, len(nodes))
	for top, current := range nodes {
		switch current.kind {
		case apiFieldScalar:
			root[top] = current.scalar
		case apiFieldArray:
			if current.array == nil {
				current.array = []any{}
			}
			root[top] = current.array
		case apiFieldObject:
			root[top] = current.object
		}
	}
	return json.Marshal(root)
}

type apiFormatter struct {
	jqCode   *gojq.Code
	template *template.Template
	kind     string
}

func prepareAPIFormatter(opts *apiOptions) (*apiFormatter, error) {
	if opts.jqSet {
		query, err := gojq.Parse(opts.jqExpr)
		if err != nil {
			return nil, fmt.Errorf("invalid --jq expression: %v", err)
		}
		code, err := gojq.Compile(query)
		if err != nil {
			return nil, fmt.Errorf("invalid --jq expression: %v", err)
		}
		return &apiFormatter{jqCode: code, kind: "jq"}, nil
	}
	if opts.tmplSet {
		tmpl, err := template.New("api").Parse(opts.tmplText)
		if err != nil {
			return nil, fmt.Errorf("invalid --template: %v", err)
		}
		return &apiFormatter{template: tmpl, kind: "template"}, nil
	}
	return nil, nil
}

func (f *apiFormatter) format(ctx context.Context, decoded any) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.jqCode != nil {
		var out bytes.Buffer
		iter := f.jqCode.RunWithContext(ctx, decoded)
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value, ok := iter.Next()
			if !ok {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				break
			}
			if err, isErr := value.(error); isErr {
				var halt *gojq.HaltError
				if errors.As(err, &halt) && halt.Value() == nil {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return nil, ctxErr
					}
					break
				}
				return nil, err
			}
			if err := writeAPIJQValue(&out, value); err != nil {
				return nil, err
			}
		}
		return out.Bytes(), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := f.template.Execute(&out, prepareAPITemplateValue(decoded)); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// prepareAPITemplateValue converts JSON numbers into template-friendly Go
// values without mutating the decoded JSON used by jq or raw output.
//
// Numeric value, not spelling, decides whether a JSON number is an integer:
// integer-valued numbers (including 2.0 and 2e0) in the signed 64-bit range
// become int64. Other numbers use float64 only when parsing is finite and does
// not underflow to zero; out-of-range integers and overflowing/underflowing
// decimals remain exact json.Number text (printing exactly; numeric comparisons
// fail rather than silently rounding).
func prepareAPITemplateValue(value any) any {
	switch typed := value.(type) {
	case json.Number:
		text := string(typed)
		rational, ok := new(big.Rat).SetString(text)
		if !ok {
			return typed
		}
		if rational.IsInt() {
			if rational.Num().IsInt64() {
				return rational.Num().Int64()
			}
			return typed
		}
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
			return typed
		}
		if parsed == 0 && rational.Sign() != 0 {
			return typed
		}
		return parsed
	case map[string]any:
		converted := make(map[string]any, len(typed))
		for key, item := range typed {
			converted[key] = prepareAPITemplateValue(item)
		}
		return converted
	case []any:
		converted := make([]any, len(typed))
		for index, item := range typed {
			converted[index] = prepareAPITemplateValue(item)
		}
		return converted
	default:
		return value
	}
}

func writeAPIJQValue(w io.Writer, value any) error {
	switch typed := value.(type) {
	case string:
		_, err := fmt.Fprintln(w, typed)
		return err
	case nil:
		_, err := fmt.Fprintln(w)
		return err
	}
	encoded, err := gojq.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := w.Write(encoded); err != nil {
		return err
	}
	_, err = io.WriteString(w, "\n")
	return err
}

type apiLocalPlan struct {
	endpoint    apiEndpoint
	method      string
	headers     []apiRequestHeader
	queryFields []apiQueryField
	bodyJSON    []byte
	input       io.Reader
	inputCloser io.Closer
	inputLength int64
	include     bool
	silent      bool
	paginate    bool
	slurp       bool
	maxPages    int
	formatter   *apiFormatter
}

func countAPIStdinUses(opts *apiOptions) int {
	uses := 0
	if opts.inputSet && opts.input == "-" {
		uses++
	}
	for _, spec := range opts.fields {
		if !spec.typed {
			continue
		}
		_, value, hasValue := splitAPIFieldSpec(spec.raw)
		if hasValue && strings.HasPrefix(value, "@-") && len(value) == 2 {
			uses++
		}
	}
	return uses
}

func prepareAPILocal(ioStreams cliIO, opts *apiOptions, endpointRaw string) (*apiLocalPlan, error) {
	plan := &apiLocalPlan{
		include:  opts.include,
		silent:   opts.silent,
		paginate: opts.paginate,
		slurp:    opts.slurp,
		maxPages: opts.maxPages,
	}

	endpoint, err := parseAPIEndpoint(endpointRaw)
	if err != nil {
		return nil, err
	}
	plan.endpoint = endpoint

	method, err := resolveAPIMethod(opts)
	if err != nil {
		return nil, err
	}
	plan.method = method

	if opts.maxPages <= 0 {
		return nil, fmt.Errorf("--max-pages must be a positive number")
	}
	if opts.maxSet && !opts.paginate {
		return nil, fmt.Errorf("--max-pages requires --paginate")
	}
	if opts.paginate {
		if method != http.MethodGet {
			return nil, fmt.Errorf("--paginate requires GET")
		}
		if opts.inputSet {
			return nil, fmt.Errorf("--paginate cannot be used with --input")
		}
		if opts.include {
			return nil, fmt.Errorf("--include cannot be used with --paginate")
		}
	}
	if opts.slurp {
		if !opts.paginate {
			return nil, fmt.Errorf("--slurp requires --paginate")
		}
		if opts.include || opts.silent || opts.jqSet || opts.tmplSet {
			return nil, fmt.Errorf("--slurp cannot be combined with --include, --silent, --jq, or --template")
		}
	}
	if opts.jqSet && opts.tmplSet {
		return nil, fmt.Errorf("--jq and --template are mutually exclusive")
	}
	if opts.jqSet || opts.tmplSet {
		if opts.include || opts.silent {
			return nil, fmt.Errorf("--jq and --template cannot be combined with --include or --silent")
		}
	}
	if opts.inputSet {
		if method == http.MethodGet || method == http.MethodHead {
			return nil, fmt.Errorf("--input is not allowed with GET or HEAD")
		}
		if strings.TrimSpace(opts.input) == "" {
			return nil, fmt.Errorf("--input requires a file path or -")
		}
	}
	if countAPIStdinUses(opts) > 1 {
		return nil, fmt.Errorf("stdin can only be used by one --input - or -F key=@- in a command")
	}

	formatter, err := prepareAPIFormatter(opts)
	if err != nil {
		return nil, err
	}
	plan.formatter = formatter

	headers := make([]apiRequestHeader, 0, len(opts.headers)+2)
	hasAccept, hasContentType := false, false
	for _, raw := range opts.headers {
		header, err := parseAPIHeader(raw)
		if err != nil {
			return nil, err
		}
		switch strings.ToLower(header.name) {
		case "accept":
			hasAccept = true
		case "content-type":
			hasContentType = true
		}
		headers = append(headers, header)
	}

	if opts.inputSet {
		if opts.input == "-" {
			plan.input = ioStreams.stdin
			plan.inputLength = -1
		} else {
			file, err := os.Open(opts.input)
			if err != nil {
				return nil, fmt.Errorf("open input file: %v", err)
			}
			info, statErr := file.Stat()
			if statErr != nil {
				file.Close()
				return nil, fmt.Errorf("read input file: %v", statErr)
			}
			if info.IsDir() {
				file.Close()
				return nil, fmt.Errorf("--input path is a directory")
			}
			plan.input = file
			plan.inputCloser = file
			plan.inputLength = info.Size()
		}
	}

	hasFields := len(opts.fields) > 0
	queryMode := method == http.MethodGet || method == http.MethodHead || opts.inputSet || !hasFields
	var parsedBodyFields []apiParsedJSONField
	for _, spec := range opts.fields {
		keyText, valueText, hasValue := splitAPIFieldSpec(spec.raw)
		if !utf8.ValidString(keyText) {
			return nil, fmt.Errorf("field key must be valid UTF-8")
		}
		if queryMode {
			if !hasValue {
				return nil, fmt.Errorf("query field must use key=value form")
			}
			if keyText == "" {
				return nil, fmt.Errorf("field key must not be empty")
			}
			finalValue := valueText
			if spec.typed {
				var err error
				finalValue, _, err = readAPIFieldText(valueText, ioStreams.stdin)
				if err != nil {
					return nil, err
				}
			} else if !utf8.ValidString(valueText) {
				return nil, fmt.Errorf("field value must be valid UTF-8")
			}
			plan.queryFields = append(plan.queryFields, apiQueryField{key: keyText, value: finalValue})
			continue
		}

		fieldKey, err := parseAPIJSONFieldKey(keyText)
		if err != nil {
			return nil, err
		}
		if !hasValue && fieldKey.kind != apiFieldArray {
			return nil, fmt.Errorf("JSON field must use key=value form")
		}
		parsed := apiParsedJSONField{key: fieldKey}
		if !hasValue {
			parsed.emptyArray = true
			parsedBodyFields = append(parsedBodyFields, parsed)
			continue
		}
		finalValue := valueText
		fromFile := false
		if spec.typed {
			finalValue, fromFile, err = readAPIFieldText(valueText, ioStreams.stdin)
			if err != nil {
				return nil, err
			}
		} else if !utf8.ValidString(valueText) {
			return nil, fmt.Errorf("field value must be valid UTF-8")
		}
		if spec.typed && !fromFile {
			parsed.value = convertAPIJSONFieldValue(finalValue)
		} else {
			parsed.value = finalValue
		}
		parsedBodyFields = append(parsedBodyFields, parsed)
	}

	if queryMode {
		if !hasAccept {
			headers = append(headers, apiRequestHeader{name: "Accept", value: "*/*"})
		}
	} else {
		body, err := buildAPIJSONBody(parsedBodyFields)
		if err != nil {
			return nil, err
		}
		plan.bodyJSON = body
		if !hasAccept {
			headers = append(headers, apiRequestHeader{name: "Accept", value: "*/*"})
		}
		if !hasContentType {
			headers = append(headers, apiRequestHeader{name: "Content-Type", value: "application/json"})
		}
	}
	plan.headers = headers
	return plan, nil
}

func resolveAPIMethod(opts *apiOptions) (string, error) {
	if !opts.methodSet {
		if len(opts.fields) > 0 || opts.inputSet {
			return http.MethodPost, nil
		}
		return http.MethodGet, nil
	}
	method := strings.ToUpper(strings.TrimSpace(opts.method))
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method, nil
	default:
		return "", fmt.Errorf("unsupported HTTP method %q; use GET, HEAD, POST, PUT, PATCH, DELETE, or OPTIONS", opts.method)
	}
}

func newAPIHTTPClient(tlsConfig *tls.Config, timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if tlsConfig != nil {
		transport.TLSClientConfig = tlsConfig.Clone()
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func buildAPIRequest(ctx context.Context, method string, target *url.URL, plan *apiLocalPlan, includeBody bool) (*http.Request, error) {
	var body io.Reader
	contentLength := int64(0)
	if includeBody {
		switch {
		case plan.bodyJSON != nil:
			body = bytes.NewReader(plan.bodyJSON)
			contentLength = int64(len(plan.bodyJSON))
		case plan.input != nil:
			body = plan.input
			contentLength = plan.inputLength
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, fmt.Errorf("build request")
	}
	if includeBody && plan.input != nil && contentLength > 0 {
		req.ContentLength = contentLength
	}
	for _, header := range plan.headers {
		req.Header.Add(header.name, header.value)
	}
	// Never let net/http treat a write request as replayable. GET/HEAD/OPTIONS
	// remain read-only; other methods keep a non-replayable body even when an
	// Idempotency-Key header is present.
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		req.GetBody = nil
		if req.Body == nil && (len(req.Header.Values("Idempotency-Key")) > 0 || len(req.Header.Values("X-Idempotency-Key")) > 0) {
			req.Body = io.NopCloser(bytes.NewReader(nil))
			req.ContentLength = 0
			req.GetBody = nil
		}
	}
	return req, nil
}

func executeAPIRequests(ctx context.Context, stdout io.Writer, client *http.Client, provider viya.TokenProvider, base, initialURL *url.URL, plan *apiLocalPlan) error {
	currentURL := initialURL
	visited := map[string]bool{initialURL.String(): true}
	pageNumber := 0
	wroteSlurpPage := false

	for {
		pageNumber++
		if err := ctx.Err(); err != nil {
			return apiContextError(pageNumber, plan.paginate, err, false)
		}
		method := plan.method
		includeBody := pageNumber == 1
		if plan.paginate {
			method = http.MethodGet
			includeBody = false
		}
		req, err := buildAPIRequest(ctx, method, currentURL, plan, includeBody)
		if err != nil {
			return newAPICommandError(1, "%srequest failed", apiPagePrefix(pageNumber, plan.paginate))
		}
		token, err := provider.Token(ctx)
		if err != nil {
			return apiTokenError(ctx, err)
		}
		if token == "" {
			return newAPICommandError(3, "authentication failed: empty access token")
		}
		req.Header.Set("Authorization", "Bearer "+token)

		resp, err := client.Do(req)
		if err != nil {
			return apiTransportError(pageNumber, plan.paginate, err, ctx)
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			statusErr := apiHTTPStatusError(pageNumber, plan.paginate, resp.StatusCode)
			if plan.paginate {
				if plan.silent {
					drainErr := drainAPIResponseBody(ctx, resp.Body, "")
					resp.Body.Close()
					if drainErr != nil {
						return combineAPIHTTPStatusAndBodyError(statusErr, drainErr)
					}
				} else {
					resp.Body.Close()
				}
				return statusErr
			}
			handleErr := handleSingleAPIResponse(ctx, resp, stdout, plan, method, false)
			resp.Body.Close()
			if handleErr != nil {
				return combineAPIHTTPStatusAndBodyError(statusErr, handleErr)
			}
			return statusErr
		}

		if !plan.paginate {
			handleErr := handleSingleAPIResponse(ctx, resp, stdout, plan, method, true)
			resp.Body.Close()
			return handleErr
		}

		pageData, readErr := readAPIPageBody(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			if errors.Is(readErr, errAPIPageTooLarge) {
				return newAPICommandError(1, "page %d exceeds the 32 MiB page limit; reduce the page size or limit", pageNumber)
			}
			return apiReadFailure(ctx, fmt.Sprintf("page %d: ", pageNumber), readErr)
		}
		decoded, decodeErr := decodeAPIJSON(pageData)
		if decodeErr != nil {
			return newAPICommandError(1, "page %d: response is not valid JSON", pageNumber)
		}
		object, isObject := decoded.(map[string]any)
		if !isObject {
			if _, isArray := decoded.([]any); !isArray {
				return newAPICommandError(1, "page %d: response must be a JSON object or array", pageNumber)
			}
		}

		next, nextErr := nextAPIPageTarget(object, resp.Header, base, currentURL)
		if nextErr != nil {
			return newAPICommandError(1, "page %d: %v", pageNumber, nextErr)
		}
		if err := outputAPIPaginatedPage(ctx, stdout, plan, decoded, pageData, pageNumber, &wroteSlurpPage); err != nil {
			return err
		}
		if next == nil {
			if plan.slurp && wroteSlurpPage && !plan.silent {
				if _, err := io.WriteString(stdout, "]\n"); err != nil {
					return apiOutputWriteError(err, "")
				}
			}
			return nil
		}
		if pageNumber >= plan.maxPages {
			return newAPICommandError(1, "page %d: maximum pages (%d) reached while a next link is present", pageNumber, plan.maxPages)
		}
		key := next.String()
		if visited[key] {
			return newAPICommandError(1, "page %d: next link repeats a previously visited page", pageNumber)
		}
		visited[key] = true
		currentURL = next
	}
}

var errAPIPageTooLarge = errors.New("page too large")

func readAPIPageBody(r io.Reader) ([]byte, error) {
	return readAPIPageBodyLimit(r, maxAPIPageBytes)
}

func readAPIPageBodyLimit(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errAPIPageTooLarge
	}
	return data, nil
}

func decodeAPIJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("multiple JSON documents")
		}
		return nil, err
	}
	return value, nil
}

func compactAPIJSON(data []byte) ([]byte, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, data); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func handleSingleAPIResponse(ctx context.Context, resp *http.Response, stdout io.Writer, plan *apiLocalPlan, method string, success bool) error {
	if plan.include {
		if err := writeAPIIncludeHeaders(stdout, resp); err != nil {
			return apiOutputWriteError(err, "")
		}
	}
	if method == http.MethodHead || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if plan.silent {
		return drainAPIResponseBody(ctx, resp.Body, "")
	}
	if success && plan.formatter != nil {
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return apiReadFailure(ctx, "", err)
		}
		if len(data) == 0 {
			return nil
		}
		decoded, err := decodeAPIJSON(data)
		if err != nil {
			return newAPICommandError(1, "response is not valid JSON")
		}
		output, err := plan.formatter.format(ctx, decoded)
		if err != nil {
			return apiFormatEvaluationError(ctx, plan.formatter.kind, err, "")
		}
		if len(output) > 0 {
			if _, err := stdout.Write(output); err != nil {
				return apiOutputWriteError(err, "")
			}
		}
		return nil
	}
	return streamAPIBody(ctx, stdout, resp.Body)
}

type apiOutputWriter struct {
	dst      io.Writer
	terminal bool
	pending  []byte
}

var errAPIUnsafeTerminalOutput = errors.New("unsafe terminal output")

func newAPIOutputWriter(dst io.Writer) *apiOutputWriter {
	return &apiOutputWriter{dst: dst, terminal: isTerminalWriter(dst)}
}

func (w *apiOutputWriter) Write(p []byte) (int, error) {
	if w == nil || w.dst == nil {
		return 0, fmt.Errorf("output writer is unavailable")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if !w.terminal {
		n, err := w.dst.Write(p)
		if n < len(p) && err == nil {
			err = io.ErrShortWrite
		}
		return n, err
	}

	hadPending := len(w.pending)
	data := p
	if hadPending > 0 {
		combined := make([]byte, 0, hadPending+len(p))
		combined = append(combined, w.pending...)
		combined = append(combined, p...)
		data = combined
	}
	completeLen, err := terminalSafePrefix(data)
	if err != nil {
		w.pending = nil
		return 0, err
	}
	pending := append([]byte(nil), data[completeLen:]...)
	if completeLen == 0 {
		w.pending = pending
		return len(p), nil
	}
	written, writeErr := writeAllAPIOutput(w.dst, data[:completeLen])
	if writeErr != nil {
		w.pending = nil
		consumed := written - hadPending
		if consumed < 0 {
			consumed = 0
		}
		if consumed > len(p) {
			consumed = len(p)
		}
		return consumed, writeErr
	}
	w.pending = pending
	return len(p), nil
}

func (w *apiOutputWriter) Finish() error {
	if w == nil || !w.terminal {
		return nil
	}
	if len(w.pending) == 0 {
		return nil
	}
	w.pending = nil
	return fmt.Errorf("%w: incomplete UTF-8 sequence at end of output", errAPIUnsafeTerminalOutput)
}

func writeAllAPIOutput(dst io.Writer, data []byte) (int, error) {
	total := 0
	for total < len(data) {
		n, err := dst.Write(data[total:])
		if n > 0 {
			total += n
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func terminalSafePrefix(data []byte) (int, error) {
	index := 0
	for index < len(data) {
		if !utf8.FullRune(data[index:]) {
			return index, nil
		}
		r, size := utf8.DecodeRune(data[index:])
		if r == utf8.RuneError && size == 1 {
			return 0, fmt.Errorf("%w: invalid UTF-8", errAPIUnsafeTerminalOutput)
		}
		if isUnsafeTerminalRune(r) {
			return 0, fmt.Errorf("%w: terminal control character", errAPIUnsafeTerminalOutput)
		}
		index += size
	}
	return index, nil
}

func isUnsafeTerminalRune(r rune) bool {
	if r == 0x1b || r == 0x7f {
		return true
	}
	if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
		return true
	}
	return r >= 0x80 && r <= 0x9f
}

func apiOutputWriteError(err error, prefix string) error {
	if errors.Is(err, errAPIUnsafeTerminalOutput) {
		return newAPICommandError(1, "%srefusing to write binary or terminal escape output directly to a terminal; redirect stdout to a file or pipe", prefix)
	}
	return newAPICommandError(1, "%swrite output failed", prefix)
}

func apiErrorCode(err error) int {
	var apiErr apiCommandError
	if errors.As(err, &apiErr) {
		return apiErr.code
	}
	return exitCodeForError(err)
}

// combineAPIExecutionAndFinishError preserves an existing request/response
// error (including the 401/403 exit code and body read diagnostic) and only
// appends a terminal-finish diagnostic. A finish error stands alone only when
// no earlier execution error exists.
func combineAPIExecutionAndFinishError(execErr, finishErr error) error {
	if finishErr == nil {
		return execErr
	}
	finishCommand := apiOutputWriteError(finishErr, "")
	if execErr == nil {
		return finishCommand
	}
	var execAPI, finishAPI apiCommandError
	if errors.As(execErr, &execAPI) && errors.As(finishCommand, &finishAPI) {
		message := execAPI.message
		if finishAPI.message != "" {
			if message != "" {
				message += "; "
			}
			message += finishAPI.message
		}
		return newAPICommandError(execAPI.code, "%s", message)
	}
	return newAPICommandError(apiErrorCode(execErr), "%v; %v", execErr, finishCommand)
}

func apiFormatEvaluationError(ctx context.Context, kind string, err error, prefix string) error {
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return newAPICommandError(1, "%s%s evaluation timed out", prefix, kind)
	}
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		return newAPICommandError(1, "%s%s evaluation interrupted", prefix, kind)
	}
	return newAPICommandError(1, "%s%s evaluation failed", prefix, kind)
}

func apiReadFailure(ctx context.Context, prefix string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return newAPICommandError(1, "%sresponse read timed out", prefix)
	}
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		return newAPICommandError(1, "%sresponse read interrupted", prefix)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(strings.ToLower(err.Error()), "unexpected eof") {
		return newAPICommandError(1, "%sresponse body truncated", prefix)
	}
	return newAPICommandError(1, "%sfailed to read response", prefix)
}

func copyAPIStream(dst io.Writer, src io.Reader, buf []byte) (readErr error, writeErr error) {
	for {
		n, err := src.Read(buf)
		if n > 0 {
			written, writeFailure := dst.Write(buf[:n])
			if writeFailure != nil {
				return nil, writeFailure
			}
			if written != n {
				return nil, io.ErrShortWrite
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, nil
			}
			return err, nil
		}
	}
}

func streamAPIBody(ctx context.Context, stdout io.Writer, body io.Reader) error {
	if body == nil {
		return nil
	}
	buf := make([]byte, 32*1024)
	readErr, writeErr := copyAPIStream(stdout, body, buf)
	if writeErr != nil {
		return apiOutputWriteError(writeErr, "")
	}
	if readErr != nil {
		return apiReadFailure(ctx, "", readErr)
	}
	return nil
}

func drainAPIResponseBody(ctx context.Context, body io.Reader, prefix string) error {
	if body == nil {
		return nil
	}
	buf := make([]byte, 32*1024)
	readErr, _ := copyAPIStream(io.Discard, body, buf)
	if readErr != nil {
		return apiReadFailure(ctx, prefix, readErr)
	}
	return nil
}

func isTerminalWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok || file == nil {
		return false
	}
	return isTerminalFile(file)
}

func looksUnsafeForTerminal(data []byte) bool {
	_, err := terminalSafePrefix(data)
	return err != nil
}

func writeAPIIncludeHeaders(w io.Writer, resp *http.Response) error {
	proto := resp.Proto
	if proto == "" {
		proto = "HTTP/1.1"
	}
	status := resp.Status
	if status == "" {
		status = fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "%s %s\r\n", proto, status)
	keys := make([]string, 0, len(resp.Header))
	for key := range resp.Header {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if isSensitiveAPIResponseHeader(key) {
			continue
		}
		for _, value := range resp.Header.Values(key) {
			fmt.Fprintf(&out, "%s: %s\r\n", key, value)
		}
	}
	out.WriteString("\r\n")
	_, err := w.Write(out.Bytes())
	return err
}

func isSensitiveAPIResponseHeader(name string) bool {
	switch strings.ToLower(name) {
	case "set-cookie", "set-cookie2", "authorization", "proxy-authorization", "cookie":
		return true
	default:
		return false
	}
}

func outputAPIPaginatedPage(ctx context.Context, stdout io.Writer, plan *apiLocalPlan, decoded any, raw []byte, pageNumber int, wroteSlurp *bool) error {
	if plan.silent {
		return nil
	}
	prefix := fmt.Sprintf("page %d: ", pageNumber)
	if plan.formatter != nil {
		output, err := plan.formatter.format(ctx, decoded)
		if err != nil {
			return apiFormatEvaluationError(ctx, plan.formatter.kind, err, prefix)
		}
		if len(output) > 0 {
			if _, err := stdout.Write(output); err != nil {
				return apiOutputWriteError(err, prefix)
			}
		}
		return nil
	}
	compact, err := compactAPIJSON(raw)
	if err != nil {
		return newAPICommandError(1, "page %d: response is not valid JSON", pageNumber)
	}
	if plan.slurp {
		if *wroteSlurp {
			if _, err := io.WriteString(stdout, ","); err != nil {
				return apiOutputWriteError(err, prefix)
			}
		} else {
			if _, err := io.WriteString(stdout, "["); err != nil {
				return apiOutputWriteError(err, prefix)
			}
			*wroteSlurp = true
		}
		if _, err := stdout.Write(compact); err != nil {
			return apiOutputWriteError(err, prefix)
		}
		return nil
	}
	if _, err := stdout.Write(compact); err != nil {
		return apiOutputWriteError(err, prefix)
	}
	if _, err := stdout.Write([]byte{'\n'}); err != nil {
		return apiOutputWriteError(err, prefix)
	}
	return nil
}

func nextAPIPageTarget(page map[string]any, headers http.Header, base, current *url.URL) (*url.URL, error) {
	var bodyTarget *url.URL
	if page != nil {
		if rawLinks, exists := page["links"]; exists && rawLinks != nil {
			links, ok := rawLinks.([]any)
			if !ok {
				return nil, fmt.Errorf("response links field is not an array")
			}
			for _, raw := range links {
				link, ok := raw.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("response contains a malformed link")
				}
				rel, _ := link["rel"].(string)
				if !apiLinkRelHas(rel, "next") {
					continue
				}
				if method, _ := link["method"].(string); strings.TrimSpace(method) != "" && !strings.EqualFold(strings.TrimSpace(method), http.MethodGet) {
					return nil, fmt.Errorf("next link declares a non-GET method")
				}
				href, _ := link["href"].(string)
				uri, _ := link["uri"].(string)
				targetText := strings.TrimSpace(href)
				if targetText == "" {
					targetText = strings.TrimSpace(uri)
				}
				if targetText == "" {
					return nil, fmt.Errorf("next link has neither href nor uri")
				}
				target, err := resolveAPINextTarget(base, current, targetText)
				if err != nil {
					return nil, err
				}
				if bodyTarget != nil && bodyTarget.String() != target.String() {
					return nil, fmt.Errorf("response declares multiple different next links")
				}
				bodyTarget = target
			}
		}
	}
	if bodyTarget != nil {
		return bodyTarget, nil
	}

	entries, err := parseAPIHTTPLinkHeaders(headers.Values("Link"))
	if err != nil {
		return nil, err
	}
	var headerTarget *url.URL
	for _, entry := range entries {
		if !apiLinkRelHas(entry.rel, "next") {
			continue
		}
		if strings.TrimSpace(entry.method) != "" && !strings.EqualFold(strings.TrimSpace(entry.method), http.MethodGet) {
			return nil, fmt.Errorf("next link declares a non-GET method")
		}
		if strings.TrimSpace(entry.target) == "" {
			return nil, fmt.Errorf("next link has no target")
		}
		target, err := resolveAPINextTarget(base, current, entry.target)
		if err != nil {
			return nil, err
		}
		if headerTarget != nil && headerTarget.String() != target.String() {
			return nil, fmt.Errorf("response declares multiple different next links")
		}
		headerTarget = target
	}
	return headerTarget, nil
}

func resolveAPINextTarget(base, current *url.URL, raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("next link is empty")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, fmt.Errorf("next link contains invalid control characters")
	}
	if strings.Contains(raw, "#") {
		return nil, fmt.Errorf("next link must not include a fragment")
	}
	if strings.Contains(raw, "\\") {
		return nil, fmt.Errorf("next link contains an ambiguous path separator")
	}
	reference, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("next link is not a valid URL reference")
	}
	if reference.User != nil {
		return nil, fmt.Errorf("next link must not include user information")
	}
	if reference.Opaque != "" {
		return nil, fmt.Errorf("next link uses an unsupported opaque URL")
	}
	if reference.Scheme != "" && !strings.EqualFold(reference.Scheme, base.Scheme) {
		return nil, fmt.Errorf("next link changes the configured scheme")
	}
	if reference.Fragment != "" || reference.RawFragment != "" {
		return nil, fmt.Errorf("next link must not include a fragment")
	}
	if err := validateAPIPathText(reference.EscapedPath()); err != nil {
		return nil, fmt.Errorf("next link path is unsafe: %v", err)
	}
	resolved := current.ResolveReference(reference)
	if resolved.User != nil {
		return nil, fmt.Errorf("next link must not include user information")
	}
	if err := validateAPITargetURL(base, resolved); err != nil {
		return nil, fmt.Errorf("next link is not allowed: %v", err)
	}
	return resolved, nil
}

func apiLinkRelHas(rel, wanted string) bool {
	for _, field := range strings.Fields(rel) {
		if strings.EqualFold(field, wanted) {
			return true
		}
	}
	return false
}

type apiHTTPLinkEntry struct {
	target string
	rel    string
	method string
}

func parseAPIHTTPLinkHeaders(values []string) ([]apiHTTPLinkEntry, error) {
	var entries []apiHTTPLinkEntry
	for _, raw := range values {
		value := raw
		i := 0
		for {
			for i < len(value) && (value[i] == ' ' || value[i] == '\t' || value[i] == ',') {
				i++
			}
			if i >= len(value) {
				break
			}
			if value[i] != '<' {
				return nil, fmt.Errorf("malformed HTTP Link header")
			}
			i++
			start := i
			for i < len(value) && value[i] != '>' {
				i++
			}
			if i >= len(value) {
				return nil, fmt.Errorf("malformed HTTP Link header")
			}
			entry := apiHTTPLinkEntry{target: strings.TrimSpace(value[start:i])}
			i++
			for i < len(value) {
				for i < len(value) && (value[i] == ' ' || value[i] == '\t') {
					i++
				}
				if i >= len(value) || value[i] == ',' {
					if i < len(value) {
						i++
					}
					break
				}
				if value[i] != ';' {
					return nil, fmt.Errorf("malformed HTTP Link header")
				}
				i++
				for i < len(value) && (value[i] == ' ' || value[i] == '\t') {
					i++
				}
				nameStart := i
				for i < len(value) && value[i] != '=' && value[i] != ';' && value[i] != ',' {
					i++
				}
				name := strings.ToLower(strings.TrimSpace(value[nameStart:i]))
				if name == "" {
					return nil, fmt.Errorf("malformed HTTP Link header")
				}
				paramValue := ""
				if i < len(value) && value[i] == '=' {
					i++
					for i < len(value) && (value[i] == ' ' || value[i] == '\t') {
						i++
					}
					if i < len(value) && value[i] == '"' {
						i++
						var builder strings.Builder
						closed := false
						for i < len(value) {
							c := value[i]
							i++
							if c == '\\' && i < len(value) {
								builder.WriteByte(value[i])
								i++
								continue
							}
							if c == '"' {
								closed = true
								break
							}
							builder.WriteByte(c)
						}
						if !closed {
							return nil, fmt.Errorf("malformed HTTP Link header")
						}
						paramValue = builder.String()
					} else {
						valueStart := i
						for i < len(value) && value[i] != ',' && value[i] != ';' {
							i++
						}
						paramValue = strings.TrimSpace(value[valueStart:i])
					}
				}
				switch name {
				case "rel":
					entry.rel = paramValue
				case "method":
					entry.method = paramValue
				}
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func apiPagePrefix(page int, paginate bool) string {
	if paginate {
		return fmt.Sprintf("page %d: ", page)
	}
	return ""
}

func apiTokenError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return newAPICommandError(3, "authentication failed: timed out obtaining access token")
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return newAPICommandError(3, "authentication failed: interrupted while obtaining access token")
	}
	return newAPICommandError(3, "authentication failed: unable to obtain an access token")
}

func apiContextError(page int, paginate bool, err error, authentication bool) error {
	code := 1
	prefix := apiPagePrefix(page, paginate)
	if authentication {
		code = 3
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return newAPICommandError(code, "%srequest timed out", prefix)
	}
	if errors.Is(err, context.Canceled) {
		return newAPICommandError(code, "%srequest interrupted", prefix)
	}
	return newAPICommandError(code, "%srequest failed", prefix)
}

func apiTransportError(page int, paginate bool, err error, ctx context.Context) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return newAPICommandError(1, "%srequest timed out", apiPagePrefix(page, paginate))
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return newAPICommandError(1, "%srequest interrupted", apiPagePrefix(page, paginate))
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "connection failed"
	}
	return newAPICommandError(1, "%srequest failed: %s", apiPagePrefix(page, paginate), message)
}

func apiHTTPStatusError(page int, paginate bool, statusCode int) error {
	code := 1
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		code = 3
	}
	prefix := apiPagePrefix(page, paginate)
	label := fmt.Sprintf("HTTP %d", statusCode)
	if text := http.StatusText(statusCode); text != "" {
		label += " " + text
	}
	return newAPICommandError(code, "%s%s", prefix, label)
}

func combineAPIHTTPStatusAndBodyError(statusErr, bodyErr error) error {
	if statusErr == nil {
		return bodyErr
	}
	if bodyErr == nil {
		return statusErr
	}
	var statusAPI, bodyAPI apiCommandError
	if errors.As(statusErr, &statusAPI) && errors.As(bodyErr, &bodyAPI) {
		code := statusAPI.code
		if code != 3 && bodyAPI.code == 3 {
			code = bodyAPI.code
		}
		message := statusAPI.message
		if bodyAPI.message != "" {
			if message != "" {
				message += "; "
			}
			message += bodyAPI.message
		}
		return newAPICommandError(code, "%s", message)
	}
	return newAPICommandError(1, "%v; %v", statusErr, bodyErr)
}
