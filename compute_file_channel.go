package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/dingdayu/go-viya"
)

const maxComputeFileReadBytes = maxBatchDeliverableBytes

type computeFileReadResult struct {
	Content       []byte
	Bytes         int64
	SHA256        string
	ContentType   string
	ContentLength int64
	ETag          string
}

// validateComputeFileIdentity verifies that Compute file properties describe
// the requested file. Real deployments return either the complete file path in
// path or the parent directory in path plus the single file name in name
// (expandPath does not change that shape). Both representations are accepted
// only when they resolve exactly to the declared absolute file path; an empty
// or unsafe path/name, a different parent, or a different file name is rejected.
func validateComputeFileIdentity(requested, reportedPath, reportedName string) error {
	rawPath := strings.TrimSpace(reportedPath)
	if rawPath == "" {
		return fmt.Errorf("Compute file properties did not report a path or parent directory for requested path %q; refusing to treat an unidentified file as the declared output", requested)
	}
	if strings.ContainsAny(rawPath, "\x00\r\n\\") {
		return fmt.Errorf("Compute file properties reported unsafe path %q for requested path %q", reportedPath, requested)
	}
	if !strings.HasPrefix(rawPath, "/") {
		return fmt.Errorf("Compute file properties reported non-absolute path %q for requested path %q", reportedPath, requested)
	}
	for _, segment := range strings.Split(rawPath, "/") {
		if segment == "." || segment == ".." {
			return fmt.Errorf("Compute file properties reported path %q with dot segments for requested path %q", reportedPath, requested)
		}
	}
	reportedCleaned := path.Clean(rawPath)
	name := reportedName
	if strings.TrimSpace(name) == "" {
		name = ""
	}
	if name != "" {
		if name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00\r\n") || path.Base(name) != name {
			return fmt.Errorf("Compute file properties reported unsafe name %q for requested path %q", reportedName, requested)
		}
	}
	switch {
	case reportedCleaned == requested:
		if name != "" && name != path.Base(requested) {
			return fmt.Errorf("Compute file properties reported name %q for full path %q; refusing to treat a different file as the declared output", reportedName, requested)
		}
		return nil
	case name != "":
		joined := path.Join(reportedCleaned, name)
		if joined == requested {
			return nil
		}
		return fmt.Errorf("Compute file properties reported parent %q and name %q (resolved path %q) for requested path %q; refusing to treat a different file as the declared output", reportedPath, reportedName, joined, requested)
	default:
		return fmt.Errorf("Compute file properties reported path %q for requested path %q; refusing to treat a different file as the declared output", reportedPath, requested)
	}
}

// readComputeFileViaSession reads a declared file through the documented
// Compute session file API in the same authorized environment. The caller must
// already have a session ID that is allowed to read the path. Scope, size,
// content type/body, completeness, and hash are checked here; callers still
// apply deliverable PDF/RTF/log format rules.
func readComputeFileViaSession(ctx context.Context, client *viya.Client, sessionID, serverPath string, maxBytes int64) (computeFileReadResult, error) {
	var result computeFileReadResult
	if strings.TrimSpace(sessionID) == "" {
		return result, fmt.Errorf("a Compute session ID is required for the Compute file read channel")
	}
	serverPath = strings.TrimSpace(serverPath)
	if serverPath == "" || !strings.HasPrefix(serverPath, "/") || strings.ContainsAny(serverPath, "\x00\r\n\\") {
		return result, fmt.Errorf("declared Pod path %q must be an absolute forward-slash path inside the authorized storage root", serverPath)
	}
	for _, segment := range strings.Split(serverPath, "/") {
		if segment == ".." || segment == "." {
			return result, fmt.Errorf("declared Pod path %q must not contain dot segments", serverPath)
		}
	}
	cleaned := path.Clean(serverPath)
	if cleaned != serverPath {
		return result, fmt.Errorf("declared Pod path %q must be a clean absolute path", serverPath)
	}
	if maxBytes <= 0 {
		maxBytes = maxComputeFileReadBytes
	}
	if !sdkSupportsComputeFileRead(client) {
		return result, errComputeFileChannelUnsupported
	}

	info, infoErr := sdkGetComputeFileProperties(ctx, client, sessionID, cleaned)
	if infoErr != nil {
		return result, fmt.Errorf("read Compute file properties for %s: %w", cleaned, infoErr)
	}
	if info.IsDirectory {
		return result, fmt.Errorf("declared Pod path %s is a directory, not a file", cleaned)
	}
	if info.Size < 0 {
		return result, fmt.Errorf("Compute file properties reported a negative size for %s", cleaned)
	}
	if info.Size > maxBytes {
		return result, fmt.Errorf("declared file %s size %d exceeds the %d byte local limit", cleaned, info.Size, maxBytes)
	}
	if err := validateComputeFileIdentity(cleaned, info.Path, info.Name); err != nil {
		return result, err
	}

	content, contentErr := sdkGetComputeFileContentBounded(ctx, client, sessionID, cleaned, maxBytes)
	if contentErr != nil {
		return result, fmt.Errorf("read Compute file content for %s: %w", cleaned, contentErr)
	}
	if !content.Complete {
		return result, fmt.Errorf("Compute file content for %s is incomplete", cleaned)
	}
	if content.ContentRange != "" || content.StatusCode == 206 {
		return result, fmt.Errorf("Compute file content for %s returned partial/range response metadata", cleaned)
	}
	if content.ContentLength >= 0 && content.BytesRead != content.ContentLength {
		return result, fmt.Errorf("Compute file content for %s read %d of advertised %d bytes", cleaned, content.BytesRead, content.ContentLength)
	}
	if int64(len(content.Content)) > maxBytes {
		return result, fmt.Errorf("Compute file content for %s exceeds the %d byte local limit", cleaned, maxBytes)
	}
	if content.BytesRead > 0 && int64(len(content.Content)) != content.BytesRead {
		return result, fmt.Errorf("Compute file content for %s buffered %d bytes but the SDK reported %d bytes read", cleaned, len(content.Content), content.BytesRead)
	}
	if isHTMLContentType(content.ContentType) || looksLikeHTMLBytes(content.Content) {
		return result, fmt.Errorf("Compute file content for %s is an HTML page, not the declared file", cleaned)
	}
	if looksLikeJSONErrorBody(content.Content) {
		return result, fmt.Errorf("Compute file content for %s is a JSON error document, not the declared file", cleaned)
	}
	if info.Size > 0 && int64(len(content.Content)) != info.Size {
		return result, fmt.Errorf("Compute file content for %s has %d bytes but properties reported %d", cleaned, len(content.Content), info.Size)
	}
	result = computeFileReadResult{
		Content:       content.Content,
		Bytes:         int64(len(content.Content)),
		SHA256:        sha256HexBytes(content.Content),
		ContentType:   content.ContentType,
		ContentLength: content.ContentLength,
		ETag:          content.ETag,
	}
	return result, nil
}

var errComputeFileChannelUnsupported = fmt.Errorf("linked SDK does not support the Compute file read channel")

func isHTMLContentType(contentType string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return mediaType == "text/html" || mediaType == "application/xhtml+xml"
}

func looksLikeHTMLBytes(content []byte) bool {
	lower := strings.ToLower(strings.TrimSpace(string(content)))
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
}

func looksLikeJSONErrorBody(content []byte) bool {
	trimmed := strings.TrimSpace(string(content))
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var payload map[string]any
	if json.Unmarshal([]byte(trimmed), &payload) != nil {
		return false
	}
	for _, key := range []string{"httpStatusCode", "errorCode", "error", "message", "details"} {
		if _, exists := payload[key]; exists {
			return true
		}
	}
	return false
}

func validateComputeFileFormat(name string, content []byte, contentType string) error {
	if len(content) == 0 {
		return fmt.Errorf("declared file %s is empty", name)
	}
	prefix := content
	if len(prefix) > 1024 {
		prefix = prefix[:1024]
	}
	tail := content
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	return validateBatchDeliverable(name, contentType, prefix, tail, int64(len(content)))
}
