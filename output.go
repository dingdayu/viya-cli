package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dingdayu/go-viya"
)

func writeFailure(w io.Writer, output string, result runResult) error {
	result.OK = false
	if err := writeRunOutput(w, output, result); err != nil {
		return err
	}
	return exitError{code: 1}
}

func writeCASFailure(w io.Writer, output string, err error) error {
	if writeErr := writeCommandOutput(w, output, commandResult{OK: false, Error: err.Error()}); writeErr != nil {
		return writeErr
	}
	return exitError{code: exitCodeForError(err)}
}

func writeCommandFailure(w io.Writer, output string, err error) error {
	if writeErr := writeCommandOutput(w, output, commandResult{OK: false, Error: err.Error()}); writeErr != nil {
		return writeErr
	}
	return exitError{code: exitCodeForError(err)}
}

// exitCodeForError maps typed CLI errors to the documented exit codes. Plain
// command errors remain general failures.
func exitCodeForError(err error) int {
	if err == nil {
		return 0
	}
	var usage usageError
	if errors.As(err, &usage) {
		return 2
	}
	var auth authError
	if errors.As(err, &auth) || errors.Is(err, viya.ErrViyaAuthFailed) || viya.IsUnauthorized(err) || viya.IsForbidden(err) {
		return 3
	}
	return 1
}

func writeRunOutput(w io.Writer, output string, result runResult) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		return writeJSON(w, result)
	}
	return writeRunText(w, result)
}

func writeCASOutput(w io.Writer, output string, data any) error {
	return writeCommandOutput(w, output, data)
}

func writeCommandOutput(w io.Writer, output string, data any) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if result, ok := data.(commandResult); ok {
			return writeJSON(w, result)
		}
		if result, ok := data.(casResult); ok {
			return writeJSON(w, result)
		}
		if result, ok := data.(jobLogResult); ok {
			return writeJSON(w, result)
		}
		if result, ok := data.(jobSubmitResult); ok {
			return writeJSON(w, result)
		}
		return writeJSON(w, commandResult{OK: true, Data: data})
	}
	if result, ok := data.(commandResult); ok && !result.OK {
		_, err := fmt.Fprintf(w, "error: %s\n", result.Error)
		return err
	}
	if result, ok := data.(casResult); ok && !result.OK {
		_, err := fmt.Fprintf(w, "error: %s\n", result.Error)
		return err
	}
	return writeCASText(w, data)
}

func normalizeOutput(output string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(output)) {
	case "", "text":
		return "text", nil
	case "json":
		return "json", nil
	default:
		return "", usageErrorf("unsupported output format %q; use text or json", output)
	}
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writeRunText(w io.Writer, result runResult) error {
	if !result.OK && result.Error != "" {
		if _, err := fmt.Fprintf(w, "error: %s\n", result.Error); err != nil {
			return err
		}
	}

	// Full output is present only when the caller requested --print-log or an
	// artifact/JSON option; print it even on failure so a SAS error can be read
	// without a second query.
	if result.Log != "" {
		if _, err := fmt.Fprint(w, result.Log); err != nil {
			return err
		}
		if !strings.HasSuffix(result.Log, "\n") {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
	}
	if result.Listing != "" {
		if _, err := fmt.Fprint(w, result.Listing); err != nil {
			return err
		}
		if !strings.HasSuffix(result.Listing, "\n") {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
	}

	// The bounded summary is what agents and CI logs should read. Full SAS
	// output is printed above only when the caller requested --print-log or the
	// command intentionally streams a listing.
	if result.Status != "" {
		if _, err := fmt.Fprintf(w, "status: %s", result.Status); err != nil {
			return err
		}
		if result.State != "" && result.State != result.Status {
			if _, err := fmt.Fprintf(w, " (state: %s)", result.State); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	if result.QC.Status != "" {
		if _, err := fmt.Fprintf(w, "qc: %s (policy: %s, errors: %d, warnings: %d)\n", result.QC.Status, result.QC.Policy, result.QC.Errors, result.QC.Warnings); err != nil {
			return err
		}
	}
	printedDiagnostics := 0
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Severity == "note" {
			continue
		}
		if printedDiagnostics >= 20 {
			if _, err := fmt.Fprintf(w, "diagnostics: ... more diagnostics omitted; use -o json\n"); err != nil {
				return err
			}
			break
		}
		printedDiagnostics++
		line := diagnostic.LogLine
		if line == 0 {
			line = diagnostic.Line
		}
		if diagnostic.SourceFile != "" && diagnostic.SourceLine > 0 {
			if _, err := fmt.Fprintf(w, "%s: %s:%d (log line %d): %s\n", diagnostic.Severity, diagnostic.SourceFile, diagnostic.SourceLine, line, diagnostic.Message); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintf(w, "%s (log line %d): %s\n", diagnostic.Severity, line, diagnostic.Message); err != nil {
			return err
		}
	}
	if result.ContextID != "" || result.ContextName != "" {
		if _, err := fmt.Fprintf(w, "context: %s (%s)\n", result.ContextName, result.ContextID); err != nil {
			return err
		}
	}
	if result.SessionID != "" {
		if _, err := fmt.Fprintf(w, "session: %s\n", result.SessionID); err != nil {
			return err
		}
	}
	if result.JobID != "" {
		if _, err := fmt.Fprintf(w, "job: %s\n", result.JobID); err != nil {
			return err
		}
	}
	if result.RunID != "" {
		if _, err := fmt.Fprintf(w, "run: %s\n", result.RunID); err != nil {
			return err
		}
	}
	if result.ArtifactDir != "" {
		if _, err := fmt.Fprintf(w, "artifacts: %s\n", result.ArtifactDir); err != nil {
			return err
		}
	}
	if result.ArtifactError != "" {
		if _, err := fmt.Fprintf(w, "artifact error: %s\n", result.ArtifactError); err != nil {
			return err
		}
	}
	for _, warning := range result.Warnings {
		if _, err := fmt.Fprintf(w, "warning: %s\n", warning); err != nil {
			return err
		}
	}
	return nil
}

func writeSessionCleanupText(w io.Writer, result sessionCleanupResult) error {
	verb := "deleted"
	if result.DryRun {
		verb = "matched (dry run)"
	}
	for _, row := range result.Matched {
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", row.ID, row.Name, row.State, row.Created); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "%d session(s) %s", len(result.Matched), verb); err != nil {
		return err
	}
	if len(result.Failed) > 0 {
		if _, err := fmt.Fprintf(w, ", %d failed", len(result.Failed)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	for _, row := range result.Failed {
		if _, err := fmt.Fprintf(w, "error: session %s: %s\n", row.ID, row.Error); err != nil {
			return err
		}
	}
	for _, row := range result.Skipped {
		if _, err := fmt.Fprintf(w, "skipped: session %s: %s\n", row.ID, row.Error); err != nil {
			return err
		}
	}
	return nil
}

func writeBatchRunText(w io.Writer, result batchRunResult) error {
	if result.Error != "" {
		if _, err := fmt.Fprintf(w, "error: %s\n", result.Error); err != nil {
			return err
		}
	}
	for _, warning := range result.Warnings {
		if _, err := fmt.Fprintf(w, "warning: %s\n", warning); err != nil {
			return err
		}
	}
	if result.JobID != "" {
		if _, err := fmt.Fprintf(w, "job: %s\n", result.JobID); err != nil {
			return err
		}
	}
	if result.State != "" {
		if _, err := fmt.Fprintf(w, "state: %s\n", result.State); err != nil {
			return err
		}
	}
	if result.Status != "" {
		if _, err := fmt.Fprintf(w, "status: %s\n", result.Status); err != nil {
			return err
		}
	}
	if result.QC.Status != "" {
		if _, err := fmt.Fprintf(w, "qc: %s\n", result.QC.Status); err != nil {
			return err
		}
	}
	if result.Deliverables.Status != "" && result.Deliverables.Status != deliverableNotRequested {
		if _, err := fmt.Fprintf(w, "deliverables: %s (%d/%d collected)\n", result.Deliverables.Status, result.Deliverables.Collected, result.Deliverables.Expected); err != nil {
			return err
		}
	}
	if result.ArtifactDir != "" {
		if _, err := fmt.Fprintf(w, "artifacts: %s\n", result.ArtifactDir); err != nil {
			return err
		}
	}
	if result.ReturnCode != 0 {
		if _, err := fmt.Fprintf(w, "return code: %d\n", result.ReturnCode); err != nil {
			return err
		}
	}
	if result.FileSetID != "" {
		if _, err := fmt.Fprintf(w, "file set: %s\n", result.FileSetID); err != nil {
			return err
		}
	}
	if result.ContextName != "" && result.ContextID != "" {
		if _, err := fmt.Fprintf(w, "context: %s (%s)\n", result.ContextName, result.ContextID); err != nil {
			return err
		}
	} else if result.ContextName != "" {
		if _, err := fmt.Fprintf(w, "context: %s\n", result.ContextName); err != nil {
			return err
		}
	} else if result.ContextID != "" {
		if _, err := fmt.Fprintf(w, "context: %s\n", result.ContextID); err != nil {
			return err
		}
	}
	for _, line := range result.Output {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	for _, line := range result.Errors {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func writeCASText(w io.Writer, data any) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	switch v := data.(type) {
	case viya.CASServersResponse:
		fmt.Fprintln(tw, "NAME\tID\tDESCRIPTION")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", item.Name, item.ID, item.Description)
		}
	case viya.CASLibsResponse:
		fmt.Fprintln(tw, "NAME\tTYPE\tDESCRIPTION")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", item.Name, item.Type, item.Description)
		}
	case viya.CASTablesResponse:
		fmt.Fprintln(tw, "NAME\tROWS\tCOLUMNS\tSCOPE")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", item.Name, item.RowCount, item.ColumnCount, item.Scope)
		}
	case viya.CASTable:
		fmt.Fprintln(tw, "NAME\tCASLIB\tROWS\tCOLUMNS\tSCOPE")
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n", v.Name, v.CaslibName, v.RowCount, v.ColumnCount, v.Scope)
	case viya.CASTableColumnsResponse:
		fmt.Fprintln(tw, "NAME\tTYPE\tLENGTH\tLABEL\tFORMAT")
		for _, item := range v.Items {
			length := item.Length
			if length == 0 {
				length = item.RawLength
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", item.Name, item.Type, length, item.Label, item.Format)
		}
	case viya.CASTableRowsResponse:
		for i, column := range v.Columns {
			if i > 0 {
				fmt.Fprint(tw, "\t")
			}
			fmt.Fprint(tw, column)
		}
		fmt.Fprintln(tw)
		for _, row := range v.Rows {
			for i, column := range v.Columns {
				if i > 0 {
					fmt.Fprint(tw, "\t")
				}
				fmt.Fprint(tw, row[column])
			}
			fmt.Fprintln(tw)
		}
	case viya.ViyaFilesResponse:
		fmt.Fprintln(tw, "ID\tNAME\tCONTENT TYPE\tSIZE")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", item.ID, item.Name, item.ContentType, item.Size)
		}
	case viya.ViyaFile:
		fmt.Fprintln(tw, "ID\tNAME\tCONTENT TYPE\tSIZE")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", v.ID, v.Name, v.ContentType, v.Size)
	case viya.JobExecutionJobsResponse:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tCREATED")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.ID, item.Name, item.State, item.CreationTimeStamp.Format(time.RFC3339))
		}
	case viya.JobExecutionJob:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tCREATED")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.ID, v.Name, v.State, v.CreationTimeStamp.Format(time.RFC3339))
	case viya.ReportsResponse:
		fmt.Fprintln(tw, "ID\tNAME\tMODIFIED")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", item.ID, item.Name, item.ModifiedTimeStamp.Format(time.RFC3339))
		}
	case viya.ComputeSessionsResponse:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tCREATED")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.ID, item.Name, item.State, formatSessionTime(item.CreationTimeStamp))
		}
	case viya.ComputeSession:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tCREATED")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.ID, v.Name, v.State, formatSessionTime(v.CreationTimeStamp))
	case sessionCleanupResult:
		return writeSessionCleanupText(w, v)
	case viya.BatchContextsResponse:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tQUEUE")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.ID, item.Name, item.State, item.QueueName)
		}
	case viya.BatchContext:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tQUEUE")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.ID, v.Name, v.State, v.QueueName)
	case viya.BatchFileSetsResponse:
		fmt.Fprintln(tw, "ID\tCONTEXT\tCREATED")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", item.ID, item.ContextID, item.CreationTimeStamp.Format(time.RFC3339))
		}
	case viya.BatchFileSet:
		fmt.Fprintln(tw, "ID\tCONTEXT\tCREATED")
		fmt.Fprintf(tw, "%s\t%s\t%s\n", v.ID, v.ContextID, v.CreationTimeStamp.Format(time.RFC3339))
	case viya.BatchFilesResponse:
		fmt.Fprintln(tw, "NAME\tSIZE\tMODIFIED")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%d\t%s\n", item.Name, item.Size, item.ModifiedTimeStamp.Format(time.RFC3339))
		}
	case viya.BatchFile:
		fmt.Fprintln(tw, "NAME\tSIZE\tMODIFIED")
		fmt.Fprintf(tw, "%s\t%d\t%s\n", v.Name, v.Size, v.ModifiedTimeStamp.Format(time.RFC3339))
	case viya.BatchJobsResponse:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tRETURN\tCREATED")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", item.ID, item.Name, item.State, item.ReturnCode, item.CreationTimeStamp.Format(time.RFC3339))
		}
	case viya.BatchJob:
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tRETURN\tCREATED")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", v.ID, v.Name, v.State, v.ReturnCode, v.CreationTimeStamp.Format(time.RFC3339))
	case viya.BatchServersResponse:
		fmt.Fprintln(tw, "ID\tCONTEXT\tHOST\tSTATE")
		for _, item := range v.Items {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.ID, item.ContextID, item.HostName, item.State)
		}
	case viya.BatchServer:
		fmt.Fprintln(tw, "ID\tCONTEXT\tHOST\tSTATE")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.ID, v.ContextID, v.HostName, v.State)
	case viya.BatchJobOutput:
		for _, line := range v.Output {
			fmt.Fprintln(w, line)
		}
		for _, line := range v.Errors {
			fmt.Fprintln(w, line)
		}
		return nil
	case batchRunResult:
		return writeBatchRunText(w, v)
	case viya.ReportDefinitionResponse:
		fmt.Fprintln(tw, "ID\tNAME")
		id, _ := v.Metadata["id"].(string)
		name, _ := v.Metadata["name"].(string)
		fmt.Fprintf(tw, "%s\t%s\n", id, name)
	case string:
		_, err := fmt.Fprint(w, v)
		if err != nil || strings.HasSuffix(v, "\n") {
			return err
		}
		_, err = fmt.Fprintln(w)
		return err
	case []byte:
		_, err := w.Write(v)
		return err
	default:
		return writeJSON(w, data)
	}
	return tw.Flush()
}
