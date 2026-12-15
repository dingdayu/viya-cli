package main

import "strings"

type sasDiagnostic struct {
	Severity string `json:"severity"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
}

func parseSASDiagnostics(log string, includeNotes bool) []sasDiagnostic {
	lines := strings.Split(log, "\n")
	diagnostics := make([]sasDiagnostic, 0)
	for i, line := range lines {
		severity := diagnosticPrefixSeverity(line, includeNotes)
		if severity == "" {
			continue
		}
		diagnostics = append(diagnostics, sasDiagnostic{Severity: severity, Line: i + 1, Message: strings.TrimSpace(line)})
	}
	return diagnostics
}
