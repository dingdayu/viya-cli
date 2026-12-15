package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
)

func runCASCommand(ioStreams cliIO, opts *casOptions, call func(context.Context, *viya.Client) (any, error)) error {
	return runViyaCommand(ioStreams, opts.cfg, call)
}

func runViyaCommand(ioStreams cliIO, cfg cliConfig, call func(context.Context, *viya.Client) (any, error)) error {
	return runViyaCommandContext(context.Background(), ioStreams, cfg, call)
}

func runViyaCommandContext(parent context.Context, ioStreams cliIO, cfg cliConfig, call func(context.Context, *viya.Client) (any, error)) error {
	return runViyaCommandWithConfig(parent, ioStreams, cfg, func(ctx context.Context, client *viya.Client, _ cliConfig) (any, error) {
		return call(ctx, client)
	})
}

func runViyaCommandWithConfig(parent context.Context, ioStreams cliIO, cfg cliConfig, call func(context.Context, *viya.Client, cliConfig) (any, error)) error {
	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, cfg)
	if err != nil {
		return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
	}
	defer cancel()

	data, err := call(ctx, client, cfg)
	if err != nil {
		return writeCommandFailure(ioStreams.stdout, cfg.Output, err)
	}

	return writeCommandOutput(ioStreams.stdout, cfg.Output, data)
}

func validateCodeSource(code, file string) error {
	if strings.TrimSpace(code) != "" && strings.TrimSpace(file) != "" {
		return usageErrorf("pass exactly one of --code or --file, not both")
	}
	if strings.TrimSpace(code) == "" && strings.TrimSpace(file) == "" {
		return usageErrorf("SAS code is required; pass --code, --file, or --file - for stdin")
	}
	return nil
}

func runSAS(ctx context.Context, ioStreams cliIO, opts *runOptions) error {
	cfg := opts.cfg
	if cfg.Output == "" {
		cfg.Output = "text"
	}
	result := runResult{
		SchemaVersion: cliResultSchemaVersion,
		Evidence:      evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
	}

	if err := validateCodeSource(opts.code, opts.file); err != nil {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.invalid_input", err)
	}
	qcPolicy, err := normalizeQCPolicy(opts.qcPolicy, opts.failOnWarning)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.invalid_qc_policy", err)
	}

	sasCode, err := readCode(opts.code, opts.file, ioStreams.stdin)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.read_input", err)
	}
	if strings.TrimSpace(sasCode) == "" {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.empty_input", fmt.Errorf("SAS code is empty"))
	}

	// Preflight the artifact directory before any remote call so a bad path
	// cannot leave a job running without a place to record evidence.
	artifact, err := prepareArtifactDir(opts.artifactDir)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "artifacts", "artifact.preflight_failed", err)
	}
	if artifact != nil {
		result.RunID = artifact.RunID
		defer artifact.Close()
	}

	client, runCtx, cancel, resolved, err := newConfiguredClientContext(ctx, cfg)
	cfg = resolved
	if cancel != nil {
		defer cancel()
	}
	result.Warnings = append(result.Warnings, cfg.Warnings...)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "auth", "auth.failed", err)
	}

	selected := resolvedContext{}
	if cfg.SessionID == "" || cfg.ContextID != "" || cfg.ContextName != "" {
		selected, err = resolveComputeContext(runCtx, client, contextSelection{
			ID:           cfg.ContextID,
			Name:         cfg.ContextName,
			IDSource:     cfg.ContextIDSource,
			NameSource:   cfg.ContextNameSource,
			IDExplicit:   cfg.ContextIDSet,
			NameExplicit: cfg.ContextNameSet,
		})
		if err != nil {
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: cfg.ContextID, ContextName: cfg.ContextName}), "context", "context.resolve_failed", err)
		}
	}
	result.ContextID = selected.ID
	result.ContextName = selected.Name
	result.ContextSource = selected.Source

	sessionID := cfg.SessionID
	sessionReused := sessionID != ""
	if sessionReused {
		session, actual, adoptErr := adoptComputeSession(runCtx, client, sessionID, selected)
		if adoptErr != nil {
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: selected.ID, SessionID: sessionID}), "context", "context.session_mismatch", adoptErr)
		}
		result.ContextID = actual.ID
		result.ContextName = actual.Name
		result.ContextSource = actual.Source
		result.SessionID = session.ID
		result.SessionReused = true
		if actual.Source == "session-unverified" {
			result.Warnings = append(result.Warnings, "adopted session context is unverified: this deployment does not expose its context in the Compute session representation; confirm it on the target Viya version")
		}
	} else {
		session, createErr := client.CreateComputeSession(runCtx, selected.ID, viya.CreateComputeSessionRequest{
			Name: fmt.Sprintf("viya-cli-%d", time.Now().Unix()),
		})
		if createErr != nil {
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: selected.ID}), "execute", "session.create_failed", createErr)
		}
		if strings.TrimSpace(session.ID) == "" {
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: selected.ID}), "execute", "session.create_failed", fmt.Errorf("Compute service did not return a session ID"))
		}
		sessionID = session.ID
		result.SessionID = sessionID
	}
	result.Resume = &resumeInfo{ContextID: result.ContextID, ContextName: result.ContextName, SessionID: result.SessionID}

	job, err := client.CreateComputeJob(runCtx, sessionID, viya.CreateComputeJobRequest{
		Code:    splitCodeLines(sasCode),
		Version: 3,
	})
	if err != nil {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceMissing), Listing: newEvidencePart(evidenceNotRequested)}
		result.Status = statusUnknown
		result.ErrorCode = "submit.failed"
		result.Phase = "submit"
		result.Error = err.Error()
		result.OK = false
		cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, "completed", &result)
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact)
	}
	if strings.TrimSpace(job.ID) == "" {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceMissing), Listing: newEvidencePart(evidenceNotRequested)}
		result.Status = statusUnknown
		result.ErrorCode = "submit.missing_job_id"
		result.Phase = "submit"
		result.Error = "Compute service did not return a job ID; this is not a successful submission"
		result.OK = false
		cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, "completed", &result)
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact)
	}
	result.JobID = job.ID
	result.Resume.JobID = job.ID

	state, waitErr := waitComputeJob(runCtx, client, sessionID, job.ID, cfg.PollInterval)
	result.State = state
	infoCtx, cancelInfo := context.WithTimeout(context.Background(), 30*time.Second)
	jobInfo, infoErr := client.GetComputeJobInfo(infoCtx, sessionID, job.ID)
	cancelInfo()
	if infoErr == nil {
		if jobInfo.JobConditionKnown {
			result.JobConditionKnown = true
			code := jobInfo.JobConditionCode
			result.JobConditionCode = code
			result.SYSCC = &code
		} else {
			result.Warnings = append(result.Warnings, "jobConditionCode is absent from the Compute job response; SYSCC is unknown, not zero")
		}
		if result.State == "" {
			result.State = jobInfo.State
		}
	} else {
		result.Warnings = append(result.Warnings, "job condition code (SYSCC) is unknown: "+infoErr.Error())
	}

	if waitErr != nil {
		result.Warnings = append(result.Warnings, "wait: "+waitErr.Error())
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceMissing), Listing: newEvidencePart(evidenceNotRequested)}
		if runCtx.Err() != nil {
			if runCtx.Err() == context.DeadlineExceeded {
				result.Status = statusTimedOut
			} else {
				result.Status = statusCanceled
			}
			result.Warnings = append(result.Warnings, "local wait stopped; the remote Compute job may still be running. Re-query with `viya-cli session get --id "+result.SessionID+"`; this CLI did not cancel the remote job")
		} else {
			result.Status = classifyComputeStatus(result.State, nil, evidencePart{Status: evidenceMissing})
		}
		result.ErrorCode = "execute.wait_failed"
		result.Phase = "execute"
		result.Error = waitErr.Error()
		result.OK = false
		cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, result.State, &result)
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact)
	}

	terminal := isTerminalComputeState(result.State)
	wantLog := qcPolicy != qcPolicyOff || cfg.IncludeOutput || opts.artifactDir != "" || opts.printLog
	wantListing := cfg.IncludeOutput || opts.artifactDir != ""
	var collectedDiagnostics []sasDiagnostic
	if terminal && (wantLog || wantListing) {
		evidenceCtx, cancelEvidence := context.WithTimeout(context.Background(), 2*time.Minute)
		evidence, logText, listingText, diagnostics, evidenceWarnings := collectComputeEvidence(evidenceCtx, client, sessionID, job.ID, wantLog, wantListing)
		cancelEvidence()
		result.Evidence = evidence
		result.Log = logText
		result.Listing = listingText
		collectedDiagnostics = diagnostics
		result.Warnings = append(result.Warnings, evidenceWarnings...)
	} else {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}

	result.Diagnostics = mergeDiagnostics(collectedDiagnostics, parseSASDiagnostics(result.Log, opts.includeNotes), opts.includeNotes)
	gate := evaluateComputeGate(result.State, result.Diagnostics, result.Evidence.Log, result.JobConditionKnown, result.JobConditionCode, qcPolicy)
	result.Status = gate.Status
	result.QC = gate.QC
	result.OK = statusOK(result.Status, result.QC)
	if result.Status == statusFailed {
		if result.QC.Errors > 0 {
			result.ErrorCode = "qc.sas_error"
			result.Phase = "qc"
			result.Error = "SAS log contains ERROR diagnostics; the job finished but did not pass QC"
		} else {
			result.ErrorCode = "execute.failed"
			result.Phase = "execute"
			result.Error = fmt.Sprintf("SAS execution finished with status %q", result.Status)
		}
	} else if result.Status == statusUnknown {
		result.ErrorCode = "evidence.incomplete"
		result.Phase = "collect"
		result.Error = "Compute job state or required SAS log evidence is unknown; success cannot be asserted"
	} else if result.QC.Status == qcFailed {
		result.ErrorCode = "qc.failed"
		result.Phase = "qc"
		result.Error = strings.Join(result.QC.Messages, "; ")
	} else if result.Status == statusWarning {
		result.Warnings = append(result.Warnings, "SAS log or remote job reports warnings; QC policy "+qcPolicy+" allows the run to pass")
	}

	cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, result.State, &result)
	return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact)
}

func withResume(result runResult, resume resumeInfo) runResult {
	result.Resume = &resume
	return result
}

func cleanupCreatedSession(client *viya.Client, sessionID string, reused, keep bool, state string, result *runResult) {
	if sessionID == "" || reused || keep {
		return
	}
	if !isTerminalComputeState(state) {
		result.Warnings = append(result.Warnings, fmt.Sprintf("session %s kept because the remote job state is %q; reclaim it with `viya-cli session delete --id %s`", sessionID, state, sessionID))
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := client.DeleteComputeSession(cleanupCtx, sessionID); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("delete session %s: %v", sessionID, err))
	}
}

func isTerminalComputeState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "failed", "error", "canceled", "cancelled", "timedout", "timed_out", "warning":
		return true
	default:
		return false
	}
}

func finishRun(ioStreams cliIO, cfg cliConfig, opts *runOptions, sasCode string, result *runResult, artifact *artifactSession) error {
	diagnostics := result.Diagnostics
	if artifact != nil {
		dir, artifactErr := writeSASArtifacts(artifact.Dir, "run", sasCode, *result, diagnostics)
		result.ArtifactDir = dir
		if artifactErr != nil {
			result.ArtifactError = artifactErr.Error()
			result.OK = false
			if result.Error == "" {
				result.Error = artifactErr.Error()
			} else {
				result.Error = result.Error + "; artifacts: " + artifactErr.Error()
			}
			result.ErrorCode = "artifact.failed"
			result.Phase = "artifacts"
		}
	}
	if !cfg.IncludeOutput {
		if cfg.Output == "json" || !opts.printLog {
			result.Log = ""
			result.Listing = ""
		}
	}
	if err := renderRunResult(ioStreams, cfg.Output, *result); err != nil {
		return err
	}
	return finishRunExit(*result)
}

func finishRunExit(result runResult) error {
	if result.OK {
		return nil
	}
	code := 1
	switch result.ErrorCode {
	case "usage.invalid_input", "usage.invalid_qc_policy", "usage.read_input", "usage.empty_input":
		code = 2
	case "auth.failed":
		code = 3
	case "qc.sas_error", "qc.failed":
		code = 4
	case "artifact.failed", "artifact.preflight_failed", "evidence.incomplete":
		code = 5
	}
	return exitError{code: code}
}

func failRun(ioStreams cliIO, output string, result runResult, phase, code string, err error) error {
	result.OK = false
	result.Phase = phase
	result.ErrorCode = code
	if err != nil {
		result.Error = err.Error()
	}
	if result.Status == "" {
		result.Status = statusUnknown
	}
	if result.QC.Policy == "" {
		result.QC = qcSummary{Policy: qcPolicyErrors, Status: qcNotRun}
	}
	if result.Evidence.Log.Status == "" {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
	if writeErr := renderRunResult(ioStreams, output, result); writeErr != nil {
		return writeErr
	}
	return exitError{code: exitCodeFor(phase)}
}

func renderRunResult(ioStreams cliIO, output string, result runResult) error {
	if err := writeRunOutput(ioStreams.stdout, output, result); err != nil {
		return err
	}
	if result.OK {
		return nil
	}
	code := 1
	switch result.ErrorCode {
	case "usage.invalid_input", "usage.invalid_qc_policy", "usage.read_input", "usage.empty_input":
		code = 2
	case "auth.failed":
		code = 3
	case "qc.sas_error", "qc.failed":
		code = 4
	case "artifact.failed", "artifact.preflight_failed", "evidence.incomplete":
		code = 5
	}
	return exitError{code: code}
}

func readCode(code string, file string, stdin io.Reader) (string, error) {
	if code != "" {
		return code, nil
	}
	if file == "" {
		return "", nil
	}
	if file == "-" {
		content, err := io.ReadAll(stdin)
		return string(content), err
	}
	content, err := os.ReadFile(file)
	return string(content), err
}

func splitCodeLines(code string) []string {
	code = strings.ReplaceAll(code, "\r\n", "\n")
	code = strings.ReplaceAll(code, "\r", "\n")
	lines := strings.Split(code, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func waitComputeJob(ctx context.Context, client *viya.Client, sessionID string, jobID string, interval time.Duration) (string, error) {
	job, err := client.WaitComputeJobCompleted(ctx, sessionID, jobID, interval)
	if err != nil {
		return job.State, err
	}
	return job.State, nil
}
