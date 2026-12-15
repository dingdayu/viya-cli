package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/dingdayu/go-viya"
)

const (
	computeEvidencePageSize = 1000
	// computeEvidenceMaxPages bounds a single log/listing collection even when a
	// deployment keeps reporting more pages. The caller's context deadline is
	// the primary bound; this cap prevents an unbounded loop after a bad page.
	computeEvidenceMaxPages = 1000
)

// collectComputeEvidence reads Compute log and listing output through the
// documented typed collection first and falls back to the text endpoint for
// deployments whose media negotiation differs.
//
// The returned parts distinguish:
//   - complete: the typed collection was read through its last page, or a
//     non-HTML text response was accepted as a compatibility fallback;
//   - empty: the endpoint answered successfully with no content;
//   - partial: paging stopped early, count/items disagreed, a page was
//     duplicated or misaligned, or the local page bound was reached;
//   - missing: the endpoint returned 404, an unsupported media type, or failed
//     before any content.
//
// Diagnostics come from the official line type for typed responses. The text
// fallback has no line types, so it parses ERROR/WARNING prefixes separately.
func collectComputeEvidence(ctx context.Context, client *viya.Client, sessionID, jobID string, wantLog, wantListing bool) (bundle evidenceBundle, logText, listingText string, diagnostics []sasDiagnostic, warnings []string) {
	bundle = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}

	if wantLog {
		var err error
		logText, bundle.Log, diagnostics, err = collectComputeOutput(ctx, client, sessionID, jobID, "log")
		if err != nil {
			warnings = append(warnings, "get log: "+err.Error())
		} else if bundle.Log.Status == evidencePartial {
			warnings = append(warnings, "SAS log evidence is partial; diagnostics may be incomplete")
		}
	}
	if wantListing {
		var err error
		listingText, bundle.Listing, _, err = collectComputeOutput(ctx, client, sessionID, jobID, "listing")
		if err != nil {
			warnings = append(warnings, "get listing: "+err.Error())
		} else if bundle.Listing.Status == evidencePartial {
			warnings = append(warnings, "SAS listing evidence is partial")
		}
	}
	return bundle, logText, listingText, diagnostics, warnings
}

func collectComputeOutput(ctx context.Context, client *viya.Client, sessionID, jobID, kind string) (string, evidencePart, []sasDiagnostic, error) {
	lines := make([]string, 0)
	var diagnostics []sasDiagnostic
	start := 0
	count := -1
	previousPage := ""
	for pageNumber := 0; ; pageNumber++ {
		if pageNumber >= computeEvidenceMaxPages {
			text := strings.Join(lines, "\n")
			part := evidenceTextPart(text, evidencePartial, "typed")
			part.Error = fmt.Sprintf("log/listing exceeds the local page limit of %d pages", computeEvidenceMaxPages)
			return text, part, diagnostics, nil
		}
		page, err := getComputeOutputPage(ctx, client, sessionID, jobID, kind, start)
		if err != nil {
			if start == 0 {
				return collectComputeOutputTextFallback(ctx, client, sessionID, jobID, kind, err)
			}
			text := strings.Join(lines, "\n")
			part := evidenceTextPart(text, evidencePartial, "typed")
			part.Error = err.Error()
			return text, part, diagnostics, nil
		}
		if page.Start != 0 && page.Start != start {
			text := strings.Join(lines, "\n")
			part := evidenceTextPart(text, evidencePartial, "typed")
			part.Error = fmt.Sprintf("page starts at %d, expected %d", page.Start, start)
			return text, part, diagnostics, nil
		}
		if page.CountPresent && !page.CountNull {
			if page.Count < 0 {
				text := strings.Join(lines, "\n")
				part := evidenceTextPart(text, evidencePartial, "typed")
				part.Error = fmt.Sprintf("page at offset %d reports a negative count: %d", start, page.Count)
				return text, part, diagnostics, nil
			}
			if count < 0 {
				count = page.Count
			} else if page.Count != count {
				text := strings.Join(lines, "\n")
				part := evidenceTextPart(text, evidencePartial, "typed")
				part.Error = fmt.Sprintf("page count changed from %d to %d at offset %d; the collection cannot be proven complete", count, page.Count, start)
				return text, part, diagnostics, nil
			}
		}
		if len(page.Items) == 0 {
			if count > 0 && len(lines) < count {
				text := strings.Join(lines, "\n")
				part := evidenceTextPart(text, evidencePartial, "typed")
				part.Error = fmt.Sprintf("typed page is empty at %d but count reports %d items", start, count)
				return text, part, diagnostics, nil
			}
			break
		}
		pageText := computePageText(page.Items)
		if previousPage != "" && pageText == previousPage && (count < 0 || len(lines) < count) {
			text := strings.Join(lines, "\n")
			part := evidenceTextPart(text, evidencePartial, "typed")
			part.Error = fmt.Sprintf("page at %d repeats the previous page", start)
			return text, part, diagnostics, nil
		}
		previousPage = pageText
		for _, item := range page.Items {
			lines = append(lines, item.Line)
			diagnostics = append(diagnostics, typedLineDiagnostics(item, len(lines))...)
		}
		collected := len(lines)
		if count >= 0 && collected > count {
			text := strings.Join(lines, "\n")
			part := evidenceTextPart(text, evidencePartial, "typed")
			part.Error = fmt.Sprintf("collected %d lines but the reported count is %d; the collection is inconsistent", collected, count)
			return text, part, diagnostics, nil
		}
		if count > 0 && collected == count {
			break
		}
		pageSize := page.Limit
		if pageSize <= 0 {
			pageSize = len(page.Items)
		}
		if len(page.Items) < pageSize {
			// A short page ends the collection. If count still reports more,
			// the next status is partial rather than complete.
			break
		}
		start += len(page.Items)
		if start > 1_000_000 {
			text := strings.Join(lines, "\n")
			part := evidenceTextPart(text, evidencePartial, "typed")
			part.Error = "log exceeds the local collection limit"
			return text, part, diagnostics, nil
		}
	}

	text := strings.Join(lines, "\n")
	status := evidenceComplete
	if count >= 0 && len(lines) != count {
		status = evidencePartial
	}
	if len(lines) == 0 && count == 0 {
		status = evidenceEmpty
	}
	if len(lines) == 0 && count < 0 {
		// Some deployments return a text body with HTTP 200 for the typed
		// Accept. An empty typed page is not proof of an empty log; try the
		// documented text representation once before declaring it empty.
		fallbackText, fallbackPart, fallbackDiagnostics, fallbackErr := collectComputeOutputTextFallback(ctx, client, sessionID, jobID, kind, nil)
		if fallbackErr == nil && strings.TrimSpace(fallbackText) != "" {
			return fallbackText, fallbackPart, fallbackDiagnostics, nil
		}
		if fallbackPart.Status == evidenceMissing {
			return "", fallbackPart, nil, fallbackErr
		}
		status = evidenceEmpty
	}
	return text, evidenceTextPart(text, status, "typed"), diagnostics, nil
}

func computePageText(items []viya.ComputeLogLine) string {
	var builder strings.Builder
	for _, item := range items {
		builder.WriteString(item.Type)
		builder.WriteByte(0)
		builder.WriteString(item.Line)
		builder.WriteByte('\n')
	}
	return builder.String()
}

// typedLineDiagnostics uses the official Compute line type as the diagnostic
// source. A line explicitly typed error is an error even when its text has no
// ERROR prefix. For compatibility with deployments that label every row
// "line", the text prefix is checked only when the type is absent or generic.
func typedLineDiagnostics(line viya.ComputeLogLine, lineNumber int) []sasDiagnostic {
	severity := ""
	switch strings.ToLower(strings.TrimSpace(line.Type)) {
	case "error":
		severity = "error"
	case "warning":
		severity = "warning"
	case "note":
		severity = "note"
	case "", "line", "log", "text":
		severity = diagnosticPrefixSeverity(line.Line, false)
	}
	if severity == "" {
		return nil
	}
	return []sasDiagnostic{{Severity: severity, Line: lineNumber, Message: strings.TrimSpace(line.Line)}}
}

func diagnosticPrefixSeverity(line string, includeNotes bool) string {
	text := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(text, "ERROR"):
		return "error"
	case strings.HasPrefix(text, "WARNING"):
		return "warning"
	case includeNotes && strings.HasPrefix(text, "NOTE"):
		return "note"
	default:
		return ""
	}
}

func getComputeOutputPage(ctx context.Context, client *viya.Client, sessionID, jobID, kind string, start int) (viya.ComputeOutputPage, error) {
	opts := viya.ListOptions{Start: start, Limit: computeEvidencePageSize}
	if kind == "listing" {
		return client.GetComputeJobListingPageWithMetadata(ctx, sessionID, jobID, opts)
	}
	return client.GetComputeJobLogPageWithMetadata(ctx, sessionID, jobID, opts)
}

func collectComputeOutputTextFallback(ctx context.Context, client *viya.Client, sessionID, jobID, kind string, typedErr error) (string, evidencePart, []sasDiagnostic, error) {
	// A missing resource is missing in both representations. Do not turn a 404
	// into an empty but "complete" log.
	if viya.IsNotFound(typedErr) {
		part := newEvidencePart(evidenceMissing)
		part.Error = typedErr.Error()
		return "", part, nil, nil
	}
	if viya.IsUnauthorized(typedErr) || viya.IsForbidden(typedErr) {
		part := newEvidencePart(evidenceMissing)
		part.Error = typedErr.Error()
		return "", part, nil, typedErr
	}

	var text string
	var contentType string
	var err error
	if kind == "listing" {
		text, contentType, err = client.GetComputeJobListingTextInfo(ctx, sessionID, jobID)
	} else {
		text, contentType, err = client.GetComputeJobLogTextInfo(ctx, sessionID, jobID)
	}
	if err != nil {
		if viya.IsNotFound(err) {
			part := newEvidencePart(evidenceMissing)
			part.Error = err.Error()
			return "", part, nil, nil
		}
		part := newEvidencePart(evidenceMissing)
		part.Error = err.Error()
		return "", part, nil, err
	}
	if !isSupportedComputeTextMediaType(contentType) {
		part := newEvidencePart(evidenceMissing)
		part.Error = fmt.Sprintf("unexpected media type %q for %s; refusing to treat it as SAS output", contentType, kind)
		return "", part, nil, fmt.Errorf("%s", part.Error)
	}
	status := evidenceComplete
	if strings.TrimSpace(text) == "" {
		status = evidenceEmpty
	}
	part := evidenceTextPart(text, status, "text-fallback")
	return text, part, diagnosticsFromText(text), nil
}

func isSupportedComputeTextMediaType(contentType string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch mediaType {
	case "", "text/plain", "text/csv", "application/octet-stream":
		return true
	default:
		return false
	}
}

func diagnosticsFromText(text string) []sasDiagnostic {
	if text == "" {
		return nil
	}
	return parseSASDiagnostics(text, false)
}

func evidenceTextPart(text string, status string, source string) evidencePart {
	part := evidencePart{
		Status: status,
		Source: source,
		Bytes:  len(text),
		SHA256: sha256Hex(text),
	}
	if text != "" {
		part.Lines = strings.Count(text, "\n") + 1
	}
	return part
}
