package main

import (
	"fmt"
	"strings"
)

// cliResultSchemaVersion versions the machine-readable result envelope. Bump it
// when a field is removed or its meaning changes; adding fields is compatible.
const cliResultSchemaVersion = 1

// Execution and QC states are intentionally separate. A finished SAS job is not
// automatically a QC pass, and a QC pass does not approve a statistical result.
const (
	statusAccepted   = "accepted"
	statusSucceeded  = "succeeded"
	statusWarning    = "warning"
	statusFailed     = "failed"
	statusCanceled   = "canceled"
	statusTimedOut   = "timedOut"
	statusUnknown    = "unknown"
	statusBlocked    = "blocked"
	statusNotStarted = "not_started"
	statusSkipped    = "skipped"

	qcPassed     = "passed"
	qcFailed     = "failed"
	qcIncomplete = "incomplete"
	qcNotRun     = "not_run"

	evidenceComplete     = "complete"
	evidencePartial      = "partial"
	evidenceEmpty        = "empty"
	evidenceMissing      = "missing"
	evidenceReference    = "reference"
	evidenceAmbiguous    = "ambiguous"
	evidenceNotRequested = "not_requested"
)

// QC policies. "errors" is the default: a SAS ERROR fails the run even when the
// Compute job itself reports state completed. "warnings" (also selected by the
// legacy --fail-on-warning flag) adds warnings. "strict" additionally requires
// complete log evidence. "off" records diagnostics without gating.
const (
	qcPolicyOff      = "off"
	qcPolicyErrors   = "errors"
	qcPolicyWarnings = "warnings"
	qcPolicyStrict   = "strict"
)

type qcSummary struct {
	Policy   string   `json:"policy"`
	Status   string   `json:"status"`
	Errors   int      `json:"errors"`
	Warnings int      `json:"warnings"`
	Messages []string `json:"messages,omitempty"`
}

type evidencePart struct {
	Status string `json:"status"`
	Source string `json:"source,omitempty"`
	Lines  int    `json:"lines,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Error  string `json:"error,omitempty"`
}

type evidenceBundle struct {
	Log     evidencePart `json:"log"`
	Listing evidencePart `json:"listing"`
}

type resumeInfo struct {
	ContextID    string `json:"contextId,omitempty"`
	ContextName  string `json:"contextName,omitempty"`
	JobRequestID string `json:"jobRequestId,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	JobID        string `json:"jobId,omitempty"`
	FileSetID    string `json:"fileSetId,omitempty"`
	ExportJobURL string `json:"exportJobUrl,omitempty"`
}

func newEvidencePart(status string) evidencePart {
	return evidencePart{Status: status}
}

func normalizeQCPolicy(value string, failOnWarning bool) (string, error) {
	if value == "" {
		if failOnWarning {
			return qcPolicyWarnings, nil
		}
		return qcPolicyErrors, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case qcPolicyOff:
		return qcPolicyOff, nil
	case qcPolicyErrors:
		return qcPolicyErrors, nil
	case qcPolicyWarnings:
		return qcPolicyWarnings, nil
	case qcPolicyStrict:
		return qcPolicyStrict, nil
	default:
		return "", usageErrorf("unsupported --qc policy %q; use off, errors, warnings, or strict", value)
	}
}

// classifyComputeStatus maps the Compute job state and log diagnostics to an
// execution status. It never treats "completed" alone as success: a completed
// job with a SAS ERROR is failed, and a completed job whose log could not be
// read is unknown rather than silently successful.
func classifyComputeStatus(state string, diagnostics []sasDiagnostic, logEvidence evidencePart) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed":
		hasError, hasWarning := diagnosticCounts(diagnostics)
		switch {
		case hasError > 0:
			return statusFailed
		case logEvidence.Status == evidenceMissing || logEvidence.Status == evidencePartial ||
			logEvidence.Status == evidenceReference || logEvidence.Status == evidenceAmbiguous:
			return statusUnknown
		case logEvidence.Status == evidenceEmpty:
			return statusUnknown
		case hasWarning > 0:
			return statusWarning
		default:
			return statusSucceeded
		}
	case "failed", "error":
		return statusFailed
	case "warning":
		return statusWarning
	case "canceled", "cancelled":
		return statusCanceled
	case "timedout", "timed_out":
		return statusTimedOut
	case "pending", "running", "submitted", "accepted":
		return statusAccepted
	default:
		return statusUnknown
	}
}

func diagnosticCounts(diagnostics []sasDiagnostic) (errors int, warnings int) {
	for _, diagnostic := range diagnostics {
		switch diagnostic.Severity {
		case "error":
			errors++
		case "warning":
			warnings++
		}
	}
	return errors, warnings
}

// mergeDiagnostics combines official typed-line diagnostics with a separate
// text parse without double-counting the same line. Notes are retained only
// when the caller asked for them.
func mergeDiagnostics(primary, secondary []sasDiagnostic, includeNotes bool) []sasDiagnostic {
	combined := make([]sasDiagnostic, 0, len(primary)+len(secondary))
	seen := map[string]struct{}{}
	appendUnique := func(items []sasDiagnostic) {
		for _, item := range items {
			if item.Severity == "note" && !includeNotes {
				continue
			}
			lineNumber := item.LogLine
			if lineNumber == 0 {
				lineNumber = item.Line
			}
			key := fmt.Sprintf("%s\x00%d\x00%s", item.Severity, lineNumber, item.Message)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			combined = append(combined, item)
		}
	}
	appendUnique(primary)
	appendUnique(secondary)
	return combined
}

// sysccSeverity maps a SAS system condition code to a severity. SYSCC uses bit
// flags: 4 is a warning and 8 is an error; a code with both bits (12) is an
// error. SYSCC=4 must not fail an otherwise clean run.
func sysccSeverity(syscc int) string {
	if syscc&8 != 0 || syscc >= 16 {
		return "error"
	}
	if syscc&4 != 0 || syscc > 0 {
		return "warning"
	}
	return ""
}

// computeGateResult is the shared execution/QC decision for Compute jobs. Both
// run and workflow tasks use it so remote warnings, SYSCC, log warnings,
// and evidence quality have one meaning.
type computeGateResult struct {
	Status         string
	QC             qcSummary
	RemoteWarnings []string
}

// evaluateComputeGate applies SYSCC and remote-warning semantics on top of the
// selected QC policy. Under "errors" a remote warning is reported but does not
// fail QC; under "warnings" or "strict" it does. Strict additionally requires
// a reported jobConditionCode and complete log evidence.
func evaluateComputeGate(state string, diagnostics []sasDiagnostic, logEvidence evidencePart, sysccKnown bool, syscc int, policy string) computeGateResult {
	gate := computeGateResult{Status: classifyComputeStatus(state, diagnostics, logEvidence)}
	if sysccKnown {
		severity := sysccSeverity(syscc)
		switch {
		case severity == "error" && (gate.Status == statusSucceeded || gate.Status == statusWarning):
			gate.Status = statusFailed
		case severity == "warning" && gate.Status == statusSucceeded:
			gate.Status = statusWarning
		}
		if severity == "warning" {
			gate.RemoteWarnings = append(gate.RemoteWarnings, fmt.Sprintf("SYSCC is %d (warning)", syscc))
		}
	}
	if strings.EqualFold(strings.TrimSpace(state), "warning") {
		gate.RemoteWarnings = append(gate.RemoteWarnings, "Compute job state is warning")
	}

	gate.QC = evaluateQC(policy, diagnostics, logEvidence)
	if len(gate.RemoteWarnings) > 0 {
		gate.QC.Warnings += len(gate.RemoteWarnings)
		for _, message := range gate.RemoteWarnings {
			gate.QC.Messages = append(gate.QC.Messages, "remote warning: "+message)
		}
		if policy == qcPolicyWarnings || policy == qcPolicyStrict {
			gate.QC.Status = qcFailed
			gate.QC.Messages = append(gate.QC.Messages, "remote warnings are not permitted by the selected QC policy")
		}
	}
	if policy == qcPolicyStrict && !sysccKnown {
		if gate.QC.Status != qcFailed {
			gate.QC.Status = qcFailed
		}
		gate.QC.Messages = append(gate.QC.Messages, "strict QC requires a reported jobConditionCode; SYSCC is unknown, not zero")
	}
	return gate
}

// evaluateQC applies one policy consistently across run and workflow tasks,
// job, and batch. Missing or partial log evidence is incomplete; strict QC
// fails it.
func evaluateQC(policy string, diagnostics []sasDiagnostic, logEvidence evidencePart, extraMessages ...string) qcSummary {
	summary := qcSummary{Policy: policy, Status: qcNotRun}
	errors, warnings := diagnosticCounts(diagnostics)
	summary.Errors = errors
	summary.Warnings = warnings
	summary.Messages = append(summary.Messages, extraMessages...)

	switch policy {
	case qcPolicyOff:
		return summary
	case qcPolicyErrors, qcPolicyWarnings, qcPolicyStrict:
	default:
		policy = qcPolicyErrors
		summary.Policy = policy
	}

	summary.Status = qcPassed
	if errors > 0 {
		summary.Status = qcFailed
		summary.Messages = append(summary.Messages, fmt.Sprintf("SAS log contains %d ERROR diagnostic(s)", errors))
	}
	if (policy == qcPolicyWarnings || policy == qcPolicyStrict) && warnings > 0 {
		summary.Status = qcFailed
		summary.Messages = append(summary.Messages, fmt.Sprintf("SAS log contains %d WARNING diagnostic(s); warnings are not permitted by the selected QC policy", warnings))
	}
	if logEvidence.Status == evidenceMissing || logEvidence.Status == evidencePartial ||
		logEvidence.Status == evidenceEmpty || logEvidence.Status == evidenceReference || logEvidence.Status == evidenceAmbiguous {
		summary.Status = qcFailed
		summary.Messages = append(summary.Messages, "SAS log evidence is "+logEvidence.Status+"; QC cannot pass on incomplete evidence")
	} else if policy == qcPolicyStrict && logEvidence.Status != evidenceComplete {
		summary.Status = qcFailed
		summary.Messages = append(summary.Messages, "strict QC requires a complete SAS log; evidence is "+logEvidence.Status)
	}
	return summary
}

func statusOK(executionStatus string, qc qcSummary) bool {
	if qc.Status == qcFailed {
		return false
	}
	switch executionStatus {
	case statusSucceeded, statusWarning, statusAccepted:
		return true
	default:
		return false
	}
}

func exitCodeFor(outcome string) int {
	switch {
	case strings.HasPrefix(outcome, "usage"), strings.HasPrefix(outcome, "preflight"):
		return 2
	case strings.HasPrefix(outcome, "auth"):
		return 3
	case strings.HasPrefix(outcome, "qc"):
		return 4
	case strings.HasPrefix(outcome, "artifact"):
		return 5
	case strings.HasPrefix(outcome, "evidence"):
		return 5
	case strings.HasPrefix(outcome, "verify"):
		return 5
	case outcome == "collect":
		return 5
	default:
		return 1
	}
}
