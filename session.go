package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
)

type sessionOptions struct {
	cfg cliConfig
}

type sessionCleanupResult struct {
	OK      bool                `json:"ok"`
	DryRun  bool                `json:"dryRun,omitempty"`
	Matched []sessionCleanupRow `json:"matched,omitempty"`
	Deleted []string            `json:"deleted,omitempty"`
	Failed  []sessionCleanupRow `json:"failed,omitempty"`
	Skipped []sessionCleanupRow `json:"skipped,omitempty"`
	Error   string              `json:"error,omitempty"`
}

type sessionCleanupRow struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	State   string `json:"state,omitempty"`
	Created string `json:"created,omitempty"`
	Error   string `json:"error,omitempty"`
}

func newSessionCommand(ioStreams cliIO) *cobra.Command {
	opts := &sessionOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "session",
		Short: "List, inspect, and reclaim Compute sessions",
		Long: `List, inspect, and delete Compute sessions.

run and compute plan delete the sessions they create unless --keep-session is set.
Use this command group to find and reclaim sessions that were intentionally
kept, or sessions left behind by interrupted runs.`,
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newSessionListCommand(ioStreams, opts))
	cmd.AddCommand(newSessionGetCommand(ioStreams, opts))
	cmd.AddCommand(newSessionDeleteCommand(ioStreams, opts))
	cmd.AddCommand(newSessionCleanupCommand(ioStreams, opts))
	cmd.AddCommand(newSessionEvidenceCommand(ioStreams, opts))
	return cmd
}

func newSessionListCommand(ioStreams cliIO, opts *sessionOptions) *cobra.Command {
	var limit int
	var filterName string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Compute sessions",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				sessions, err := listComputeSessions(ctx, client, limit, filterName)
				if err != nil {
					return nil, err
				}
				return sessions, nil
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum sessions to return")
	cmd.Flags().StringVar(&filterName, "filter-name", "", "Case-insensitive session name substring filter")
	return cmd
}

func newSessionGetCommand(ioStreams cliIO, opts *sessionOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "get",
		Short: "Get Compute session metadata and state",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetComputeSessionInfo(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Compute session ID")
	return cmd
}

func newSessionDeleteCommand(ioStreams cliIO, opts *sessionOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a Compute session",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if err := client.DeleteComputeSession(ctx, id); err != nil {
					return nil, err
				}
				return fmt.Sprintf("Session %s deleted.", id), nil
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Compute session ID")
	return cmd
}

func newSessionCleanupCommand(ioStreams cliIO, opts *sessionOptions) *cobra.Command {
	var filterName string
	var olderThan time.Duration
	var limit int
	var apply bool
	var dryRun bool
	var allowUnknownOwner bool
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Preview or delete Compute sessions selected by name and age",
		Long: `Preview Compute sessions that match a name substring and/or age, then delete
them only with --apply.

At least one selector is required so an accidental cleanup cannot delete every
session visible to the caller. Deletion requires --apply; --dry-run=false alone
is an error. Only sessions owned by the current identity in a verified safe
state are deleted. A non-empty owner from another user, an unknown owner, or a
session that becomes active between listing and deletion is skipped and listed.
A name prefix is not treated as proof of ownership.`,
		Example: `  viya-cli session cleanup --filter-name viya-cli- --dry-run
  viya-cli session cleanup --filter-name viya-cli- --older-than 2h
  viya-cli session cleanup --older-than 24h --limit 20 --apply -o json
  viya-cli session evidence --session-id <session-id> --job-id <job-id> --artifact-dir ./artifacts/recover-001`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(filterName) == "" && olderThan <= 0 {
				err := usageErrorf("pass --filter-name, --older-than, or both so cleanup is scoped")
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if limit < 1 {
				err := usageErrorf("--limit must be at least 1")
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if cmd.Flags().Changed("dry-run") && dryRun && apply {
				err := usageErrorf("--dry-run and --apply are mutually exclusive")
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if cmd.Flags().Changed("dry-run") && !dryRun && !apply {
				err := usageErrorf("--dry-run=false alone does not delete sessions; pass --apply to authorize deletion")
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			preview := !apply
			client, ctx, cancel, cfg, err := newConfiguredClient(opts.cfg)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			defer cancel()
			result, err := cleanupComputeSessions(ctx, client, filterName, olderThan, limit, preview, allowUnknownOwner)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
			}
			if err := writeSessionCleanupOutput(ioStreams.stdout, cfg.Output, result); err != nil {
				return err
			}
			if !result.OK {
				return exitError{code: 1}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&filterName, "filter-name", "", "Case-insensitive session name substring filter")
	cmd.Flags().DurationVar(&olderThan, "older-than", 0, "Only sessions created at least this long ago")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum sessions to delete")
	cmd.Flags().BoolVar(&apply, "apply", false, "Delete the matched sessions; without this flag cleanup only previews")
	cmd.Flags().BoolVar(&dryRun, "dry-run", true, "Preview matching sessions without deleting them (default)")
	cmd.Flags().BoolVar(&allowUnknownOwner, "allow-unknown-owner", false, "Delete sessions whose owner is not reported by the deployment (default: skip them)")
	return cmd
}

type sessionEvidenceResult struct {
	SchemaVersion     int             `json:"schemaVersion"`
	OK                bool            `json:"ok"`
	SessionID         string          `json:"sessionId"`
	JobID             string          `json:"jobId"`
	State             string          `json:"state,omitempty"`
	Status            string          `json:"status,omitempty"`
	JobConditionKnown bool            `json:"jobConditionKnown"`
	JobConditionCode  int             `json:"jobConditionCode"`
	SYSCC             *int            `json:"syscc,omitempty"`
	Diagnostics       []sasDiagnostic `json:"diagnostics,omitempty"`
	Evidence          evidenceBundle  `json:"evidence"`
	Log               string          `json:"log,omitempty"`
	Listing           string          `json:"listing,omitempty"`
	ArtifactDir       string          `json:"artifactDir,omitempty"`
	ArtifactError     string          `json:"artifactError,omitempty"`
	ErrorCode         string          `json:"errorCode,omitempty"`
	Phase             string          `json:"phase,omitempty"`
	Error             string          `json:"error,omitempty"`
	Warnings          []string        `json:"warnings,omitempty"`
}

func newSessionEvidenceCommand(ioStreams cliIO, opts *sessionOptions) *cobra.Command {
	var sessionID string
	var jobID string
	var artifactDir string
	var includeOutput bool
	cmd := &cobra.Command{
		Use:   "evidence",
		Short: "Recover log and listing evidence for an existing Compute session job",
		Long: `Read an existing Compute job by session and job ID and recover its log,
listing, state, and SYSCC evidence. This command never creates a session or
resubmits a job; it is the recovery path after a local timeout or interruption.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("session-id", sessionID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("job-id", jobID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			artifact, err := prepareArtifactDir(artifactDir)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if artifact != nil {
				defer artifact.Close()
			}
			client, ctx, cancel, cfg, err := newConfiguredClientContext(cmd.Context(), opts.cfg)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
			}
			defer cancel()
			result := sessionEvidenceResult{
				SchemaVersion: cliResultSchemaVersion,
				SessionID:     sessionID,
				JobID:         jobID,
				Evidence:      evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
			}
			jobInfo, err := client.GetComputeJobInfo(ctx, sessionID, jobID)
			if err != nil {
				result.Error = err.Error()
				result.ErrorCode = "evidence.job_unreadable"
				result.Phase = "query"
				return writeSessionEvidenceResult(ioStreams, cfg.Output, result, 1)
			}
			result.State = jobInfo.State
			result.Status = classifyComputeStatus(jobInfo.State, nil, evidencePart{Status: evidenceMissing})
			if jobInfo.JobConditionKnown {
				result.JobConditionKnown = true
				result.JobConditionCode = jobInfo.JobConditionCode
				code := jobInfo.JobConditionCode
				result.SYSCC = &code
			}
			evidenceCtx, cancelEvidence := context.WithTimeout(context.Background(), 2*time.Minute)
			evidence, logText, listingText, diagnostics, warnings := collectComputeEvidence(evidenceCtx, client, sessionID, jobID, true, true)
			cancelEvidence()
			result.Evidence = evidence
			result.Diagnostics = diagnostics
			result.Warnings = append(result.Warnings, warnings...)
			if includeOutput {
				result.Log = logText
				result.Listing = listingText
			}
			result.Status = classifyComputeStatus(jobInfo.State, diagnostics, evidence.Log)
			result.OK = evidence.Log.Status == evidenceComplete
			if !result.OK {
				result.ErrorCode = "evidence.incomplete"
				result.Phase = "evidence"
				result.Error = "SAS log evidence is " + evidence.Log.Status + "; recovery is incomplete"
			}
			if artifact != nil {
				dir, writeErr := writeSessionEvidenceArtifacts(artifact.Dir, result, logText, listingText)
				if writeErr != nil {
					result.OK = false
					result.ArtifactError = writeErr.Error()
					result.ErrorCode = "artifact.failed"
					result.Phase = "artifacts"
					result.Error = strings.TrimSpace(result.Error + "; artifacts: " + writeErr.Error())
				} else {
					result.ArtifactDir = dir
				}
			}
			code := 0
			if !result.OK {
				code = exitCodeFor(result.Phase)
			}
			return writeSessionEvidenceResult(ioStreams, cfg.Output, result, code)
		},
	}
	cmd.Flags().StringVar(&sessionID, "session-id", "", "Compute session ID")
	cmd.Flags().StringVar(&jobID, "job-id", "", "Compute job ID to recover")
	cmd.Flags().StringVar(&artifactDir, "artifact-dir", "", "New or empty directory for recovered evidence")
	cmd.Flags().BoolVar(&includeOutput, "include-output", false, "Include raw log/listing text in the result (artifacts still contain it)")
	return cmd
}

func writeSessionEvidenceResult(ioStreams cliIO, output string, result sessionEvidenceResult, code int) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if err := writeJSON(ioStreams.stdout, result); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(ioStreams.stdout, "session: %s\njob: %s\nstate: %s\nstatus: %s\n", result.SessionID, result.JobID, result.State, result.Status)
		fmt.Fprintf(ioStreams.stdout, "log evidence: %s\n", result.Evidence.Log.Status)
		if result.ArtifactDir != "" {
			fmt.Fprintf(ioStreams.stdout, "artifacts: %s\n", result.ArtifactDir)
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(ioStreams.stdout, "warning: %s\n", warning)
		}
		if result.Error != "" {
			fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
		}
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
}

func listComputeSessions(ctx context.Context, client *viya.Client, limit int, filterName string) (viya.ComputeSessionsResponse, error) {
	filterName = strings.ToLower(strings.TrimSpace(filterName))
	if filterName == "" {
		return client.GetComputeSessionsList(ctx, viya.ListOptions{Limit: limit})
	}

	var sessions viya.ComputeSessionsResponse
	for session, err := range viya.ListAll[viya.ComputeSession](ctx, client, "/compute/sessions", viya.ListOptions{Limit: 100}) {
		if err != nil {
			return sessions, err
		}
		if !strings.Contains(strings.ToLower(session.Name), filterName) {
			continue
		}
		sessions.Items = append(sessions.Items, session)
		sessions.Count++
		if limit > 0 && len(sessions.Items) >= limit {
			break
		}
	}
	return sessions, nil
}

func cleanupComputeSessions(ctx context.Context, client *viya.Client, filterName string, olderThan time.Duration, limit int, dryRun bool, allowUnknownOwner bool) (sessionCleanupResult, error) {
	result := sessionCleanupResult{OK: true, DryRun: dryRun}
	filterName = strings.ToLower(strings.TrimSpace(filterName))
	cutoff := time.Time{}
	if olderThan > 0 {
		cutoff = time.Now().Add(-olderThan)
	}

	identity, identityErr := client.GetCurrentIdentityUser(ctx)
	if identityErr != nil {
		result.OK = false
		result.Error = "cannot verify session ownership because the current identity is unavailable: " + identityErr.Error()
		if !dryRun {
			return result, nil
		}
	}

	var matched []viya.ComputeSession
	for session, err := range viya.ListAll[viya.ComputeSession](ctx, client, "/compute/sessions", viya.ListOptions{Limit: 100}) {
		if err != nil {
			return result, err
		}
		if filterName != "" && !strings.Contains(strings.ToLower(session.Name), filterName) {
			continue
		}
		if !cutoff.IsZero() && (session.CreationTimeStamp.IsZero() || session.CreationTimeStamp.After(cutoff)) {
			continue
		}
		matched = append(matched, session)
		if len(matched) >= limit {
			break
		}
	}

	for _, session := range matched {
		row := sessionCleanupRow{
			ID:      session.ID,
			Name:    session.Name,
			State:   session.State,
			Created: formatSessionTime(session.CreationTimeStamp),
		}
		result.Matched = append(result.Matched, row)
		if reason := cleanupSkipReason(session, identity, identityErr, allowUnknownOwner); reason != "" {
			row.Error = reason
			result.Skipped = append(result.Skipped, row)
			continue
		}
		if dryRun {
			continue
		}
		// Re-read immediately before deletion: a session may have started work
		// after the listing. Unknown or active states are never deleted.
		current, err := client.GetComputeSessionInfo(ctx, session.ID)
		if err != nil {
			row.Error = "re-check before delete failed: " + err.Error()
			result.Failed = append(result.Failed, row)
			continue
		}
		if reason := cleanupSkipReason(current, identity, nil, allowUnknownOwner); reason != "" {
			row.Error = reason
			result.Skipped = append(result.Skipped, row)
			continue
		}
		if err := client.DeleteComputeSession(ctx, current.ID); err != nil {
			row.Error = err.Error()
			result.Failed = append(result.Failed, row)
			continue
		}
		result.Deleted = append(result.Deleted, current.ID)
	}
	if len(result.Failed) > 0 {
		result.OK = false
		result.Error = fmt.Sprintf("%d session delete(s) failed", len(result.Failed))
	}
	if !dryRun && len(result.Skipped) > 0 {
		result.OK = false
		if result.Error != "" {
			result.Error += "; "
		}
		result.Error += fmt.Sprintf("%d matched session(s) were skipped and not deleted", len(result.Skipped))
	}
	if identityErr != nil && !dryRun {
		result.OK = false
	}
	return result, nil
}

func cleanupSkipReason(session viya.ComputeSession, identity viya.IdentityUser, identityErr error, allowUnknownOwner bool) string {
	if strings.TrimSpace(session.ID) == "" {
		return "session has no ID"
	}
	switch strings.ToLower(strings.TrimSpace(session.State)) {
	case "running", "pending", "active", "started":
		return "session is active; refusing to delete running work"
	case "idle", "stopped", "completed":
	default:
		return fmt.Sprintf("session state %q is not a verified safe state; refusing to delete it", session.State)
	}
	if identityErr != nil {
		return "current identity is unavailable; ownership cannot be verified"
	}
	owner := strings.TrimSpace(session.Owner)
	if owner == "" {
		if allowUnknownOwner {
			return ""
		}
		return "session owner is not reported; ownership cannot be verified. Pass --allow-unknown-owner only after confirming the session is yours"
	}
	if !strings.EqualFold(owner, identity.ID) && !strings.EqualFold(owner, identity.Name) {
		return fmt.Sprintf("session is owned by %q, not the current identity %q; refusing to delete another user's session", owner, firstNonEmpty(identity.ID, identity.Name))
	}
	return ""
}

func formatSessionTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(time.RFC3339)
}

func writeSessionCleanupOutput(w io.Writer, format string, result sessionCleanupResult) error {
	format, err := normalizeOutput(format)
	if err != nil {
		return err
	}
	if format == "json" {
		return writeJSON(w, result)
	}
	return writeSessionCleanupText(w, result)
}
