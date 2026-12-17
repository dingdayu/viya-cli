package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/dingdayu/viya-cli/internal/project"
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
	mountList, err := parseStorageMounts(opts.mounts)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.invalid_input", err)
	}
	mountSet := project.NewMountSet(mountList)
	for _, issue := range mountSet.Issues() {
		if issue.Severity == "error" {
			return failRun(ioStreams, cfg.Output, result, "preflight", "preflight.failed", fmt.Errorf("%s", issue.Message))
		}
	}
	var manifest *project.Manifest
	if strings.TrimSpace(opts.projectFile) != "" {
		loaded, issues, loadErr := project.Load(opts.projectFile)
		if loadErr != nil {
			return failRun(ioStreams, cfg.Output, result, "preflight", "preflight.failed", loadErr)
		}
		if project.HasErrors(issues) {
			return failRun(ioStreams, cfg.Output, result, "preflight", "preflight.failed", fmt.Errorf("project manifest is invalid: %s", projectIssueSummary(issues)))
		}
		manifest = &loaded
	}

	rawCode, err := readCode(opts.code, opts.file, ioStreams.stdin)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.read_input", err)
	}
	if strings.TrimSpace(rawCode) == "" {
		return failRun(ioStreams, cfg.Output, result, "usage", "usage.empty_input", fmt.Errorf("SAS code is empty"))
	}
	programSource, err := newProgramSource(opts.code, opts.file, rawCode, rawCode, manifest, mountSet)
	if err != nil {
		return failRun(ioStreams, cfg.Output, result, "preflight", "preflight.failed", err)
	}
	setProgramActualPodRead(&programSource, "compute-job-code", "")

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
	runID := ""
	if artifact != nil {
		runID = artifact.RunID
	} else {
		runID = newRunID()
		result.RunID = runID
	}
	sasCode := rawCode
	var computeVariables map[string]any
	bindingValues := map[string]string{}
	if manifest != nil {
		values, bindErr := programBindingValues(manifest, mountSet, runID, programSource)
		if bindErr != nil {
			return failRun(ioStreams, cfg.Output, result, "preflight", "preflight.failed", bindErr)
		}
		bindingValues = values
	}
	preamble, preambleErr := buildSASBindingPreamble(bindingValues, standardViyaBindingNames())
	if preambleErr != nil {
		return failRun(ioStreams, cfg.Output, result, "preflight", "preflight.failed", preambleErr)
	}
	if preamble != "" {
		sasCode = preamble + "\n" + rawCode
	}
	if manifest != nil {
		computeVariables = map[string]any{}
		for _, name := range standardViyaBindingNames() {
			computeVariables[name] = bindingValues[name]
		}
		for name, value := range bindingValues {
			computeVariables[name] = value
		}
	}
	// Record the hash of the exact code payload sent as Compute code lines.
	programSource.SubmittedCodeSHA256 = sha256Hex(strings.Join(splitCodeLines(sasCode), "\n"))
	result.Source = &programSource
	stateDir := ""
	if artifact != nil {
		stateDir = artifact.Dir
	}
	recorder, recordErr := newRunRecorder(stateDir, "run", runID)
	if recordErr != nil {
		result.OK = false
		result.Error = recordErr.Error()
		result.ErrorCode = "record.failed"
		result.Phase = "record"
		result.SubmissionStatus = submissionNotSubmitted
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, nil)
	}
	if recorder.Path() != "" && artifact == nil {
		// A state-directory record is still discoverable from the JSON result.
		result.RunRecord = recorder.Path()
	} else {
		result.RunRecord = recorder.Path()
	}
	_ = recorder.Update(func(record *runRecord) {
		record.Backend = "compute"
		record.Phase = "auth"
		record.QCPolicy = qcPolicy
		record.Source = runSource{
			Operation:     "run",
			ProgramFile:   opts.file,
			ProgramServer: programSource.DerivedPodPath,
			CodeSHA256:    sha256Hex(sasCode),
			ProgramSHA256: sha256Hex(sasCode),
			ProgramSource: programSourceRecordFields(programSource),
		}
		record.ArtifactDir = stateDir
	})
	recordFailure := func(phase, code string, err error, keepReason string) error {
		_ = recorder.Update(func(record *runRecord) {
			record.Phase = phase
			record.ErrorCode = code
			record.Error = err.Error()
			if keepReason != "" {
				record.Warnings = append(record.Warnings, keepReason)
			}
		})
		if result.ErrorCode == "" {
			result.ErrorCode = code
			result.Phase = phase
			result.Error = err.Error()
		} else {
			result.Warnings = append(result.Warnings, err.Error())
		}
		if keepReason != "" {
			result.Warnings = append(result.Warnings, keepReason)
		}
		result.OK = false
		result.SubmissionStatus = recorder.Snapshot().Status
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, nil)
	}

	client, runCtx, cancel, resolved, err := newConfiguredClientContext(ctx, cfg)
	cfg = resolved
	if cancel != nil {
		defer cancel()
	}
	result.Warnings = append(result.Warnings, cfg.Warnings...)
	if err != nil {
		_ = recorder.Update(func(record *runRecord) {
			record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
			record.Environment.Profile = cfg.Profile
			record.Phase = "auth"
			record.ErrorCode = "auth.failed"
			record.Error = err.Error()
		})
		return failRun(ioStreams, cfg.Output, result, "auth", "auth.failed", err)
	}
	_ = recorder.Update(func(record *runRecord) {
		record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
		record.Environment.Profile = cfg.Profile
		record.Environment.Backend = "compute"
		record.Phase = "context"
	})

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
			_ = recorder.Update(func(record *runRecord) {
				record.Phase = "context"
				record.ErrorCode = "context.resolve_failed"
				record.Error = err.Error()
			})
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: cfg.ContextID, ContextName: cfg.ContextName}), "context", "context.resolve_failed", err)
		}
	}
	result.ContextID = selected.ID
	result.ContextName = selected.Name
	result.ContextSource = selected.Source
	_ = recorder.Update(func(record *runRecord) {
		record.Environment.ContextID = selected.ID
		record.Environment.ContextName = selected.Name
		record.IDs.ContextID = selected.ID
		record.Phase = "execute"
	})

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
			_ = recorder.Update(func(record *runRecord) {
				record.Phase = "execute"
				record.ErrorCode = "session.create_failed"
				record.Error = createErr.Error()
			})
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: selected.ID}), "execute", "session.create_failed", createErr)
		}
		if strings.TrimSpace(session.ID) == "" {
			return failRun(ioStreams, cfg.Output, withResume(result, resumeInfo{ContextID: selected.ID}), "execute", "session.create_failed", fmt.Errorf("Compute service did not return a session ID"))
		}
		sessionID = session.ID
		result.SessionID = sessionID
		if err := recorder.Update(func(record *runRecord) {
			record.IDs.SessionID = sessionID
			record.Status = submissionNotSubmitted
			record.Phase = "execute"
		}); err != nil {
			// The session already exists. Do not submit a job whose recovery
			// record could not be persisted; keep the session.
			return recordFailure("record", "record.failed", err, fmt.Sprintf("session %s kept because the run record could not be written before job submission", sessionID))
		}
	}
	result.Resume = &resumeInfo{ContextID: result.ContextID, ContextName: result.ContextName, SessionID: result.SessionID}
	if err := recorder.Update(func(record *runRecord) {
		record.IDs.SessionID = result.SessionID
		record.IDs.ContextID = result.ContextID
		record.Phase = "execute"
	}); err != nil {
		return recordFailure("record", "record.failed", err, fmt.Sprintf("session %s kept because the run record could not be updated before job submission", result.SessionID))
	}
	if artifact != nil {
		checkpoint := map[string]any{
			"kind":      "compute-run",
			"runId":     result.RunID,
			"contextId": result.ContextID,
			"sessionId": result.SessionID,
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		}
		if checkpointErr := writeRunCheckpoint(artifact.Dir, "session", checkpoint); checkpointErr != nil {
			return recordFailure("record", "record.failed", fmt.Errorf("write session checkpoint: %w", checkpointErr), fmt.Sprintf("session %s kept because the session checkpoint could not be written", result.SessionID))
		}
	}

	if err := recorder.Update(func(record *runRecord) {
		record.Status = submissionSubmitting
		record.Phase = "submit"
	}); err != nil {
		return recordFailure("record", "record.failed", err, fmt.Sprintf("session %s kept because the pre-submit record could not be persisted; no job was submitted", result.SessionID))
	}
	job, err := client.CreateComputeJob(runCtx, sessionID, viya.CreateComputeJobRequest{
		Code:      splitCodeLines(sasCode),
		Variables: computeVariables,
		Version:   3,
	})
	submissionLost := func(code string, submitStatus string, submitErr error) error {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceMissing), Listing: newEvidencePart(evidenceNotRequested)}
		result.Status = statusUnknown
		result.SubmissionStatus = submitStatus
		result.ErrorCode = code
		result.Phase = "submit"
		result.Error = submitErr.Error()
		result.OK = false
		_ = recorder.Update(func(record *runRecord) {
			record.Status = submitStatus
			record.Phase = "submit"
			record.ErrorCode = code
			record.Error = submitErr.Error()
			record.IDs.SessionID = result.SessionID
			record.IDs.JobID = result.JobID
		})
		if submitStatus == submissionRejected {
			// The service explicitly rejected the request; no job exists.
			cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, "completed", &result)
		} else {
			// The request may have been accepted, so keep the session.
			cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, "unknown", &result)
		}
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, nil)
	}
	if err != nil {
		submitStatus := classifySubmitError(err)
		code := "submit.failed"
		if submitStatus == submissionRejected {
			code = "submit.rejected"
		}
		return submissionLost(code, submitStatus, err)
	}
	if strings.TrimSpace(job.ID) == "" {
		return submissionLost("submit.missing_job_id", submissionUnknown, fmt.Errorf("Compute service did not return a job ID; this is not a successful submission"))
	}
	result.Accepted = true
	result.SubmissionStatus = submissionAccepted
	result.JobID = job.ID
	result.Resume.JobID = job.ID
	if err := recorder.Update(func(record *runRecord) {
		record.IDs.JobID = result.JobID
		record.IDs.SessionID = result.SessionID
		record.Status = submissionAccepted
		record.Phase = "execute"
	}); err != nil {
		// The job may already be running. Preserve the session/job IDs and
		// report the record failure instead of deleting or resubmitting.
		result.Warnings = append(result.Warnings, fmt.Sprintf("job %s accepted but the run record could not be updated; session and job kept", result.JobID))
		result.Error = err.Error()
		result.ErrorCode = "record.failed"
		result.Phase = "record"
		result.OK = false
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, nil)
	}
	if artifact != nil {
		checkpoint := map[string]any{
			"kind":        "compute-run",
			"runId":       result.RunID,
			"sessionId":   result.SessionID,
			"jobId":       result.JobID,
			"contextId":   result.ContextID,
			"submittedAt": time.Now().UTC().Format(time.RFC3339),
		}
		if checkpointErr := writeRunCheckpoint(artifact.Dir, "submitted-job", checkpoint); checkpointErr != nil {
			result.Warnings = append(result.Warnings, "write submission checkpoint: "+checkpointErr.Error())
			result.Error = "write submission checkpoint: " + checkpointErr.Error()
			result.ErrorCode = "record.failed"
			result.Phase = "record"
			result.OK = false
			return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, nil)
		}
	}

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
			result.SubmissionStatus = submissionAccepted
		} else {
			result.Status = classifyComputeStatus(result.State, nil, evidencePart{Status: evidenceMissing})
			result.SubmissionStatus = submissionAccepted
			if isTerminalComputeState(result.State) {
				result.SubmissionStatus = submissionRemoteTerminated
			}
		}
		result.ErrorCode = "execute.wait_failed"
		result.Phase = "execute"
		result.Error = waitErr.Error()
		result.OK = false
		_ = recorder.Update(func(record *runRecord) {
			record.State = result.State
			record.Status = result.SubmissionStatus
			record.Phase = result.Phase
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
			record.JobConditionKnown = result.JobConditionKnown
			record.JobConditionCode = result.JobConditionCode
			record.SYSCC = result.SYSCC
		})
		cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession || recorder.Err() != nil, result.State, &result)
		return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, nil)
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
	if terminal {
		result.SubmissionStatus = submissionRemoteTerminated
	} else {
		result.SubmissionStatus = submissionAccepted
	}
	recordErr = recorder.Update(func(record *runRecord) {
		record.State = result.State
		record.Status = result.SubmissionStatus
		record.Phase = result.Phase
		record.ErrorCode = result.ErrorCode
		record.Error = result.Error
		record.Warnings = result.Warnings
		record.QCPolicy = qcPolicy
		record.JobConditionKnown = result.JobConditionKnown
		record.JobConditionCode = result.JobConditionCode
		record.SYSCC = result.SYSCC
		record.LogSHA256 = result.Evidence.Log.SHA256
	})
	if recordErr != nil {
		result.Warnings = append(result.Warnings, "run record could not be updated after execution; session kept for recovery: "+recordErr.Error())
		if result.ErrorCode == "" {
			result.ErrorCode = "record.failed"
			result.Phase = "record"
			result.Error = recordErr.Error()
		}
		result.OK = false
	}

	cleanup := func() {
		if recordErr != nil || recorder.Err() != nil {
			if result.SessionID != "" && !sessionReused {
				result.SessionKept = true
				result.SessionCleanup = "kept: run record could not be written"
				result.Warnings = append(result.Warnings, fmt.Sprintf("session %s kept because the run record could not be written", result.SessionID))
			}
			return
		}
		cleanupCreatedSession(client, result.SessionID, sessionReused, cfg.KeepSession, result.State, &result)
	}
	return finishRun(ioStreams, cfg, opts, sasCode, &result, artifact, cleanup)
}

func withResume(result runResult, resume resumeInfo) runResult {
	result.Resume = &resume
	return result
}

func cleanupCreatedSession(client *viya.Client, sessionID string, reused, keep bool, state string, result *runResult) {
	if sessionID == "" || reused || keep {
		if sessionID != "" && (reused || keep) {
			result.SessionKept = true
			if reused {
				result.SessionCleanup = "kept: caller-provided session is never deleted"
			} else {
				result.SessionCleanup = "kept by request"
			}
		}
		return
	}
	if !isTerminalComputeState(state) {
		result.SessionKept = true
		result.SessionCleanup = fmt.Sprintf("kept: remote job state %q is not terminal", state)
		result.Warnings = append(result.Warnings, fmt.Sprintf("session %s kept because the remote job state is %q; reclaim it with `viya-cli session delete --id %s`", sessionID, state, sessionID))
		return
	}
	// A finished job is not enough: if required log evidence was not collected
	// (missing, partial, empty, or never fetched after a wait failure), keep
	// the session so the caller can recover it with `session evidence`.
	evidenceStatus := result.Evidence.Log.Status
	if evidenceStatus != evidenceComplete && evidenceStatus != evidenceNotRequested {
		result.SessionKept = true
		result.SessionCleanup = "kept: required log evidence is " + evidenceStatus
		result.Warnings = append(result.Warnings, fmt.Sprintf("session %s kept because required log evidence is %s; recover it with `viya-cli session evidence --session-id %s --job-id %s` before reclaiming the session", sessionID, evidenceStatus, sessionID, result.JobID))
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := client.DeleteComputeSession(cleanupCtx, sessionID); err != nil {
		result.SessionKept = true
		result.SessionCleanup = "delete failed: " + err.Error()
		result.Warnings = append(result.Warnings, fmt.Sprintf("delete session %s: %v", sessionID, err))
		return
	}
	result.SessionDeleted = true
	result.SessionCleanup = "deleted"
}

func isTerminalComputeState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "failed", "error", "canceled", "cancelled", "timedout", "timed_out", "warning":
		return true
	default:
		return false
	}
}

func finishRun(ioStreams cliIO, cfg cliConfig, opts *runOptions, sasCode string, result *runResult, artifact *artifactSession, cleanup func()) error {
	diagnostics := result.Diagnostics
	artifactFailed := false
	if artifact != nil {
		dir, artifactErr := writeSASArtifacts(artifact.Dir, "run", sasCode, *result, diagnostics)
		result.ArtifactDir = dir
		if artifactErr != nil {
			artifactFailed = true
			result.ArtifactError = artifactErr.Error()
			result.OK = false
			if result.Error == "" {
				result.Error = artifactErr.Error()
				result.ErrorCode = "artifact.failed"
				result.Phase = "artifacts"
			} else {
				result.Warnings = append(result.Warnings, "artifact persistence failed: "+artifactErr.Error())
				result.Error = result.Error + "; artifacts: " + artifactErr.Error()
			}
		}
	}
	if cleanup != nil {
		if artifactFailed {
			// Do not delete a self-created session when its evidence could not
			// be saved; the caller may need the session to recover it.
			if result.SessionID != "" {
				result.SessionKept = true
				result.SessionCleanup = "kept: artifact persistence failed"
				result.Warnings = append(result.Warnings, fmt.Sprintf("session %s was kept because artifact persistence failed; this CLI did not delete it", result.SessionID))
			}
		} else {
			beforeWarnings := len(result.Warnings)
			cleanup()
			if artifact != nil && len(result.Warnings) != beforeWarnings {
				// Re-persist the result/manifest so the final cleanup decision
				// and recovery warning are recorded in the run directory.
				if _, rewriteErr := writeSASArtifacts(artifact.Dir, "run", sasCode, *result, diagnostics); rewriteErr != nil {
					result.ArtifactError = rewriteErr.Error()
					result.OK = false
					if result.Error == "" {
						result.Error = rewriteErr.Error()
						result.ErrorCode = "artifact.failed"
						result.Phase = "artifacts"
					} else {
						result.Error = result.Error + "; artifacts: " + rewriteErr.Error()
						result.Warnings = append(result.Warnings, "artifact rewrite failed: "+rewriteErr.Error())
					}
				}
			}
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
	case "artifact.failed", "artifact.preflight_failed", "evidence.incomplete", "record.failed":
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
	if result.QC.Status == "" {
		result.QC.Status = qcNotRun
	}
	if result.SubmissionStatus == "" {
		result.SubmissionStatus = submissionNotSubmitted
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
	case "artifact.failed", "artifact.preflight_failed", "evidence.incomplete", "record.failed":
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
