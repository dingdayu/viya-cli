package main

import "strings"

type sasDiagnostic struct {
	Severity string `json:"severity"`
	// Line is the legacy alias for LogLine, kept so existing consumers keep
	// working. LogLine is always the line number in the collected SAS log.
	Line    int    `json:"line,omitempty"`
	LogLine int    `json:"logLine"`
	Message string `json:"message"`
	// SourceFile and SourceLine are populated only when a verified mapping from
	// the SAS log to submitted source exists. An unmapped diagnostic leaves
	// them empty rather than guessing.
	SourceFile string `json:"sourceFile,omitempty"`
	SourceLine int    `json:"sourceLine,omitempty"`
}

func newSASDiagnostic(severity string, logLine int, message string) sasDiagnostic {
	return sasDiagnostic{Severity: severity, Line: logLine, LogLine: logLine, Message: message}
}

func parseSASDiagnostics(log string, includeNotes bool) []sasDiagnostic {
	lines := strings.Split(log, "\n")
	diagnostics := make([]sasDiagnostic, 0)
	for i, line := range lines {
		severity := diagnosticPrefixSeverity(line, includeNotes)
		if severity == "" {
			continue
		}
		diagnostics = append(diagnostics, newSASDiagnostic(severity, i+1, strings.TrimSpace(line)))
	}
	return diagnostics
}
