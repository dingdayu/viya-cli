package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
	"github.com/spf13/cobra"
)

const (
	recoverOutcomeQuerySucceeded                  = "query_succeeded"
	recoverOutcomeStillRunning                    = "still_running"
	recoverOutcomeExecutionFailedEvidenceComplete = "execution_failed_evidence_complete"
	recoverOutcomeIncomplete                      = "incomplete"
	recoverOutcomeSubmissionUnknown               = "submission_unknown"
	recoverOutcomeNotRun                          = "not_run"
	recoverOutcomeNotTriggered                    = "not_triggered"
)

type recoverTaskResult struct {
	ID                string            `json:"id"`
	SessionID         string            `json:"sessionId,omitempty"`
	JobID             string            `json:"jobId,omitempty"`
	State             string            `json:"state,omitempty"`
	Status            string            `json:"status,omitempty"`
	SubmissionStatus  string            `json:"submissionStatus,omitempty"`
	RecoveryStatus    string            `json:"recoveryStatus,omitempty"`
	ExecutionStatus   string            `json:"executionStatus,omitempty"`
	LogGateStatus     string            `json:"logGateStatus,omitempty"`
	ArtifactStatus    string            `json:"artifactStatus,omitempty"`
	JobConditionKnown bool              `json:"jobConditionKnown,omitempty"`
	JobConditionCode  int               `json:"jobConditionCode,omitempty"`
	SYSCC             *int              `json:"syscc,omitempty"`
	QC                qcSummary         `json:"qc"`
	Evidence          evidenceBundle    `json:"evidence"`
	Diagnostics       []sasDiagnostic   `json:"diagnostics,omitempty"`
	Outputs           []runRecordOutput `json:"outputs,omitempty"`
	LogPath           string            `json:"logPath,omitempty"`
	ListingPath       string            `json:"listingPath,omitempty"`
	LogSHA256         string            `json:"logSha256,omitempty"`
	ListingSHA256     string            `json:"listingSha256,omitempty"`
	ArtifactDir       string            `json:"artifactDir,omitempty"`
	ErrorCode         string            `json:"errorCode,omitempty"`
	Phase             string            `json:"phase,omitempty"`
	Error             string            `json:"error,omitempty"`
	Log               string            `json:"log,omitempty"`
	Listing           string            `json:"listing,omitempty"`

	rawLog     string
	rawListing string
	rawSet     bool
}

type recoverResult struct {
	SchemaVersion       int                     `json:"schemaVersion"`
	OK                  bool                    `json:"ok"`
	ReadOnly            bool                    `json:"readOnly"`
	Recovered           bool                    `json:"recovered"`
	RecoveryStatus      string                  `json:"recoveryStatus,omitempty"`
	Kind                string                  `json:"kind"`
	RunID               string                  `json:"runId,omitempty"`
	RunRecord           string                  `json:"runRecord"`
	Backend             string                  `json:"backend,omitempty"`
	Endpoint            string                  `json:"endpoint,omitempty"`
	EnvironmentVerified bool                    `json:"environmentVerified"`
	ProjectVerified     bool                    `json:"projectVerified"`
	Limitations         []string                `json:"limitations,omitempty"`
	SubmissionStatus    string                  `json:"submissionStatus,omitempty"`
	Status              string                  `json:"status,omitempty"`
	State               string                  `json:"state,omitempty"`
	JobConditionKnown   bool                    `json:"jobConditionKnown,omitempty"`
	JobConditionCode    int                     `json:"jobConditionCode,omitempty"`
	SYSCC               *int                    `json:"syscc,omitempty"`
	QC                  qcSummary               `json:"qc"`
	SessionID           string                  `json:"sessionId,omitempty"`
	JobID               string                  `json:"jobId,omitempty"`
	FileSetID           string                  `json:"fileSetId,omitempty"`
	RequestID           string                  `json:"requestId,omitempty"`
	SourceVerification  string                  `json:"sourceVerification,omitempty"`
	WorkflowScope       *runRecordWorkflowScope `json:"workflowScope,omitempty"`
	Tasks               []recoverTaskResult     `json:"tasks,omitempty"`
	Deliverables        deliverableBundle       `json:"deliverables"`
	LogFile             string                  `json:"logFile,omitempty"`
	Log                 *deliverableFile        `json:"logDeliverable,omitempty"`
	Evidence            evidenceBundle          `json:"evidence"`
	Diagnostics         []sasDiagnostic         `json:"diagnostics,omitempty"`
	LogPath             string                  `json:"logPath,omitempty"`
	ListingPath         string                  `json:"listingPath,omitempty"`
	LogSHA256           string                  `json:"logSha256,omitempty"`
	ListingSHA256       string                  `json:"listingSha256,omitempty"`
	ArtifactDir         string                  `json:"artifactDir,omitempty"`
	ArtifactError       string                  `json:"artifactError,omitempty"`
	RecoveredAt         string                  `json:"recoveredAt"`
	Warnings            []string                `json:"warnings,omitempty"`
	ErrorCode           string                  `json:"errorCode,omitempty"`
	Phase               string                  `json:"phase,omitempty"`
	Error               string                  `json:"error,omitempty"`
	LogText             string                  `json:"log,omitempty"`
	ListingText         string                  `json:"listing,omitempty"`

	rawLog            string
	rawListing        string
	topLogAlreadyDone bool
	logArtifactName   string
	listingName       string
}

type recoverOptions struct {
	cfg           cliConfig
	runRecord     string
	artifactDir   string
	projectFile   string
	mountValues   []string
	includeOutput bool
}

func newRecoverCommand(ioStreams cliIO) *cobra.Command {
	opts := &recoverOptions{cfg: cliConfig{Timeout: 5 * time.Minute}}
	cmd := &cobra.Command{
		Use:   "recover",
		Short: "Read-only recovery from a persisted viya-cli run record",
		Long: `Read the original environment and IDs from a persisted run-record.json and
collect existing Compute, Batch, or Job Execution evidence without resubmitting.
The recorded endpoint, backend, plan/project identity, and resource IDs are
checked before any read. A new local NAS mapping may be supplied with --mount;
the SAS-side paths and run ID stay unchanged. This command never submits,
cancels, or deletes remote work.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(opts.runRecord) == "" {
				result := newRecoverResult()
				result.RunRecord = opts.runRecord
				result.RecoveryStatus = recoverOutcomeIncomplete
				result.ErrorCode = "usage.invalid_input"
				result.Phase = "usage"
				result.Error = "--run-record is required"
				return writeRecoverOutput(ioStreams, opts.cfg.Output, result, 2)
			}
			opts.cfg = configFromCommand(cmd, opts.cfg)
			result, code := runRecover(cmd.Context(), opts)
			return writeRecoverOutput(ioStreams, opts.cfg.Output, result, code)
		},
	}
	addConfigFlags(cmd.Flags(), &opts.cfg)
	opts.cfg.Output = "text"
	cmd.Flags().StringVar(&opts.runRecord, "run-record", "", "Path to run-record.json or the artifact directory containing it")
	cmd.Flags().StringVar(&opts.artifactDir, "artifact-dir", "", "New or empty directory for recovered evidence")
	cmd.Flags().StringVar(&opts.projectFile, "project", "", "Project manifest to verify against the recorded project identity")
	cmd.Flags().StringArrayVar(&opts.mountValues, "mount", nil, "New local NAS mapping storage=/local/path (repeatable)")
	cmd.Flags().BoolVar(&opts.includeOutput, "include-output", false, "Include recovered raw log/listing text in JSON output")
	return cmd
}

func newRecoverResult() recoverResult {
	return recoverResult{
		SchemaVersion: cliResultSchemaVersion, ReadOnly: true,
		Deliverables: newDeliverableBundle(),
		Evidence:     evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
		QC:           qcSummary{Policy: "not_recorded", Status: qcNotRun},
		RecoveredAt:  time.Now().UTC().Format(time.RFC3339),
	}
}

func validateRecordEnvironment(record runRecord) error {
	if strings.TrimSpace(record.Environment.Endpoint) == "" {
		return fmt.Errorf("run record has no recorded endpoint; cannot verify the original environment without guessing")
	}
	parsed, err := url.Parse(record.Environment.Endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("run record endpoint %q is not a valid absolute URL", record.Environment.Endpoint)
	}
	if strings.TrimSpace(record.RunID) == "" {
		return fmt.Errorf("run record has no runId; refusing an ambiguous recovery identity")
	}
	if envBackend := strings.TrimSpace(record.Environment.Backend); envBackend != "" && envBackend != record.Backend {
		return fmt.Errorf("run record environment backend %q does not match record backend %q; refusing to switch execution backend", envBackend, record.Backend)
	}
	return nil
}

func runRecover(parent context.Context, opts *recoverOptions) (recoverResult, int) {
	result := newRecoverResult()
	result.RunRecord = opts.runRecord
	fail := func(code, phase string, err error, exit int) (recoverResult, int) {
		result.OK = false
		result.Recovered = false
		if result.RecoveryStatus == "" {
			result.RecoveryStatus = recoverOutcomeIncomplete
		}
		if result.ErrorCode == "" {
			result.ErrorCode = code
			result.Phase = phase
			result.Error = err.Error()
		} else {
			result.Warnings = append(result.Warnings, err.Error())
		}
		return result, exit
	}
	record, recordPath, err := loadRunRecord(opts.runRecord)
	if err != nil {
		return fail("recover.invalid_record", "preflight", err, 2)
	}
	result.RunRecord = recordPath
	result.Kind = record.Kind
	if record.Kind == "sas-workflow" && record.WorkflowScope != nil {
		result.WorkflowScope = record.WorkflowScope
	}
	result.RunID = record.RunID
	result.Backend = record.Backend
	result.Endpoint = record.Environment.Endpoint
	result.SubmissionStatus = record.Status
	result.SessionID = record.IDs.SessionID
	result.JobID = record.IDs.JobID
	result.FileSetID = record.IDs.FileSetID
	result.RequestID = record.IDs.RequestID
	if err := validateRecordEnvironment(record); err != nil {
		return fail("recover.missing_environment", "preflight", err, 2)
	}
	if strings.TrimSpace(record.Environment.Backend) == "" {
		result.Limitations = append(result.Limitations, "run record environment backend field is missing; backend consistency was checked only from the top-level backend")
	}
	mounts, err := parseStorageMounts(opts.mountValues)
	if err != nil {
		return fail("usage.invalid_input", "usage", err, 2)
	}
	// Resolve the local configuration and validate the recorded environment
	// before constructing a client or making any network request.
	resolvedCfg, _, cfgErr := resolveConfig(opts.cfg)
	if cfgErr != nil {
		return fail("auth.failed", "auth", cfgErr, 3)
	}
	if strings.TrimSpace(resolvedCfg.BaseURL) == "" {
		return fail("auth.failed", "auth", fmt.Errorf("SAS Viya base URL is required to verify the recorded environment"), 3)
	}
	if normalizeEndpoint(resolvedCfg.BaseURL) != normalizeEndpoint(record.Environment.Endpoint) {
		return fail("recover.environment_mismatch", "preflight",
			fmt.Errorf("run record is bound to %s, not %s; refusing to read the original IDs in a different environment", record.Environment.Endpoint, normalizeEndpoint(resolvedCfg.BaseURL)), 2)
	}
	result.EnvironmentVerified = true
	if err := verifyRecoverProjectIdentity(record, opts.projectFile, &result); err != nil {
		return fail("recover.project_mismatch", "preflight", err, 2)
	}
	if record.Kind == "sas-workflow" {
		if err := verifyRecoverWorkflowIdentity(record, &result); err != nil {
			return fail("recover.project_mismatch", "preflight", err, 2)
		}
	}
	if artifact, artifactErr := prepareArtifactDir(opts.artifactDir); artifactErr != nil {
		return fail("artifact.preflight_failed", "artifacts", artifactErr, 5)
	} else if artifact != nil {
		defer artifact.Close()
		result.ArtifactDir = artifact.Dir
		opts.artifactDir = artifact.Dir
	}
	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, opts.cfg)
	if err != nil {
		return fail("auth.failed", "auth", err, 3)
	}
	defer cancel()
	if normalizeEndpoint(cfg.BaseURL) != normalizeEndpoint(record.Environment.Endpoint) {
		return fail("recover.environment_mismatch", "preflight",
			fmt.Errorf("run record is bound to %s, not %s; refusing to read the original IDs", record.Environment.Endpoint, normalizeEndpoint(cfg.BaseURL)), 2)
	}

	switch record.Kind {
	case "run":
		recoverComputeRun(ctx, client, record, opts, &result)
	case "sas-workflow":
		recoverWorkflow(ctx, client, record, opts, mounts, &result)
	case "batch-run", "batch-collect":
		recoverBatch(ctx, client, record, opts, mounts, &result)
	case "job-execute":
		recoverJobExecution(ctx, client, record, opts, &result)
	default:
		return fail("recover.unsupported_kind", "preflight", fmt.Errorf("run record kind %q is not supported by read-only recovery", record.Kind), 2)
	}
	if opts.artifactDir == "" {
		hasRecoveredLogs := result.rawLog != "" || result.rawListing != ""
		for _, task := range result.Tasks {
			if task.rawLog != "" || task.rawListing != "" {
				hasRecoveredLogs = true
			}
		}
		if hasRecoveredLogs {
			result.Limitations = append(result.Limitations, "no --artifact-dir supplied; recovered logs/listings were read but not persisted to disk")
		}
	}
	if opts.artifactDir != "" {
		persistRecoverTopEvidence(opts.artifactDir, &result)
	}
	finalizeRecoverResult(&result, opts.includeOutput)
	if opts.artifactDir != "" {
		if err := writeRecoverResultArtifacts(opts.artifactDir, &result); err != nil {
			recordRecoverArtifactError(&result, err)
		}
		finalizeRecoverResult(&result, opts.includeOutput)
	}
	code := recoverExitCode(result)
	return result, code
}

func recoverExitCode(result recoverResult) int {
	if result.OK {
		return 0
	}
	if result.ArtifactError != "" || strings.HasPrefix(result.ErrorCode, "artifact.") ||
		result.ErrorCode == "recover.incomplete" || result.ErrorCode == "recover.inconsistent" ||
		result.ErrorCode == "evidence.incomplete" || result.ErrorCode == "deliverables.incomplete" ||
		result.ErrorCode == "execute.wait_incomplete" {
		return 5
	}
	switch {
	case strings.HasPrefix(result.ErrorCode, "usage"), strings.HasPrefix(result.ErrorCode, "preflight"),
		result.ErrorCode == "recover.environment_mismatch", result.ErrorCode == "recover.project_mismatch",
		result.ErrorCode == "recover.missing_environment", result.ErrorCode == "recover.invalid_record",
		result.ErrorCode == "recover.unsupported_kind", result.ErrorCode == "batch.file_set_mismatch",
		result.ErrorCode == "batch.source_unverified":
		return 2
	case result.ErrorCode == "auth.failed":
		return 3
	default:
		return 1
	}
}

func verifyRecoverProjectIdentity(record runRecord, projectFile string, result *recoverResult) error {
	recordedSHA := strings.TrimSpace(record.Source.ProjectSHA256)
	checkFile := func(path string) (string, error) {
		content, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return sha256HexBytes(content), nil
	}
	if strings.TrimSpace(projectFile) != "" {
		sha, err := checkFile(projectFile)
		if err != nil {
			return fmt.Errorf("read project manifest %s: %w", projectFile, err)
		}
		if recordedSHA != "" && sha != recordedSHA {
			return fmt.Errorf("project manifest %s has SHA-256 %s, but the run record is bound to %s; refusing to switch project", projectFile, sha, recordedSHA)
		}
		if recordedSHA == "" {
			if record.Source.ProjectPath != "" {
				absRecorded, _ := filepath.Abs(record.Source.ProjectPath)
				absGiven, _ := filepath.Abs(projectFile)
				if absRecorded != absGiven {
					return fmt.Errorf("run record uses project %s, not %s; no project SHA-256 was recorded to prove equivalence", record.Source.ProjectPath, projectFile)
				}
			}
			result.Limitations = append(result.Limitations, "run record has no project SHA-256; project content identity could not be verified")
			return nil
		}
		result.ProjectVerified = true
		return nil
	}
	if strings.TrimSpace(record.Source.ProjectPath) == "" && recordedSHA == "" {
		return nil
	}
	if strings.TrimSpace(record.Source.ProjectPath) != "" {
		if _, err := os.Stat(record.Source.ProjectPath); err != nil {
			if recordedSHA != "" {
				result.Limitations = append(result.Limitations, "recorded project manifest is not present on this client; project content identity could not be verified")
			}
			return nil
		}
		if recordedSHA == "" {
			result.Limitations = append(result.Limitations, "run record has no project SHA-256; project content identity could not be verified")
			return nil
		}
		sha, readErr := checkFile(record.Source.ProjectPath)
		if readErr != nil {
			return readErr
		}
		if sha != recordedSHA {
			return fmt.Errorf("recorded project manifest %s has changed (SHA-256 %s, recorded %s); pass the same manifest or restore the original", record.Source.ProjectPath, sha, recordedSHA)
		}
		result.ProjectVerified = true
	} else if recordedSHA != "" {
		result.Limitations = append(result.Limitations, "run record has a project SHA-256 but no project path; project identity could not be verified")
	}
	return nil
}

// verifyRecoverWorkflowIdentity checks the recorded single workflow file when
// it is still present locally, mirroring project identity verification without
// requiring the workflow file to exist on a different recovery machine.
func verifyRecoverWorkflowIdentity(record runRecord, result *recoverResult) error {
	recordedSHA := strings.TrimSpace(record.Source.PlanSHA256)
	if strings.TrimSpace(record.Source.PlanPath) == "" {
		if recordedSHA != "" {
			result.Limitations = append(result.Limitations, "run record has a workflow SHA-256 but no workflow path; workflow content identity could not be verified")
		}
		return nil
	}
	info, err := os.Stat(record.Source.PlanPath)
	if err != nil {
		if os.IsNotExist(err) {
			if recordedSHA != "" {
				result.Limitations = append(result.Limitations, "recorded workflow file is not present on this client; workflow content identity could not be verified")
			}
			return nil
		}
		return fmt.Errorf("inspect recorded workflow %s: %w", record.Source.PlanPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("recorded workflow path %s is a directory, not a file", record.Source.PlanPath)
	}
	if recordedSHA == "" {
		result.Limitations = append(result.Limitations, "run record has no workflow SHA-256; workflow content identity could not be verified")
		return nil
	}
	content, err := os.ReadFile(record.Source.PlanPath)
	if err != nil {
		return fmt.Errorf("read recorded workflow %s: %w", record.Source.PlanPath, err)
	}
	sha := sha256HexBytes(content)
	if sha != recordedSHA {
		return fmt.Errorf("recorded workflow %s has changed (SHA-256 %s, recorded %s); restore the original workflow file or recover from another copy with the same record", record.Source.PlanPath, sha, recordedSHA)
	}
	result.ProjectVerified = true
	return nil
}

func evaluateRecoveredComputeGate(state string, diagnostics []sasDiagnostic, logEvidence evidencePart, sysccKnown bool, syscc int, policy string, limitations *[]string) (string, qcSummary) {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case qcPolicyOff, qcPolicyErrors, qcPolicyWarnings, qcPolicyStrict:
		gate := evaluateComputeGate(state, diagnostics, logEvidence, sysccKnown, syscc, strings.ToLower(strings.TrimSpace(policy)))
		return gate.Status, gate.QC
	}
	// Legacy records may lack the original QC policy. Do not fabricate a QC
	// result; still apply SYSCC severity to the execution status.
	if limitations != nil {
		*limitations = append(*limitations, "run record does not contain the original QC policy; QC gate was not re-evaluated")
	}
	status := classifyComputeStatus(state, diagnostics, logEvidence)
	if sysccKnown {
		switch sysccSeverity(syscc) {
		case "error":
			if status == statusSucceeded || status == statusWarning {
				status = statusFailed
			}
		case "warning":
			if status == statusSucceeded {
				status = statusWarning
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(state), "warning") && status == statusSucceeded {
		status = statusWarning
	}
	errors, warnings := diagnosticCounts(diagnostics)
	qc := qcSummary{
		Policy:   "not_recorded",
		Status:   qcNotRun,
		Errors:   errors,
		Warnings: warnings,
		Messages: []string{"QC policy was not recorded in this legacy run record; no QC pass/fail was fabricated"},
	}
	return status, qc
}

func isUncertainSubmission(status string) bool {
	switch status {
	case submissionSubmitting, submissionUnknown:
		return true
	default:
		return false
	}
}

func taskSubmissionUncertain(record runRecord, task runRecordTask) bool {
	if isUncertainSubmission(record.Status) {
		return true
	}
	switch task.SubmissionStatus {
	case submissionSubmitting, submissionUnknown:
		return true
	}
	switch task.Status {
	case submissionSubmitting, submissionUnknown:
		return true
	}
	return false
}

func recoverComputeRun(ctx context.Context, client *viya.Client, record runRecord, opts *recoverOptions, result *recoverResult) {
	sessionID, jobID := record.IDs.SessionID, record.IDs.JobID
	if jobID == "" {
		if isUncertainSubmission(record.Status) {
			result.Status = statusUnknown
			result.State = record.State
			result.SubmissionStatus = submissionUnknown
			result.RecoveryStatus = recoverOutcomeSubmissionUnknown
			result.ErrorCode = "recover.submission_unknown"
			result.Phase = "submit"
			result.Error = "run record has no jobId and submission state is unknown (pre-submit/submitting or lost response); recovery did not guess or resubmit"
			result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceMissing), Listing: newEvidencePart(evidenceMissing)}
			return
		}
		result.ErrorCode = "recover.missing_ids"
		result.Phase = "query"
		result.Error = "run record does not contain a jobId; no job can be queried without guessing"
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	if sessionID == "" {
		result.ErrorCode = "recover.missing_ids"
		result.Phase = "query"
		result.Error = "run record does not contain a sessionId; no Compute job can be queried without guessing"
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	info, err := client.GetComputeJobInfo(ctx, sessionID, jobID)
	if err != nil {
		result.ErrorCode = "recover.query_failed"
		result.Phase = "query"
		result.Error = err.Error()
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	result.SessionID = sessionID
	result.JobID = jobID
	result.State = info.State
	result.Status = executionStatusFromState(info.State)
	if !isTerminalComputeState(info.State) {
		result.Status = statusAccepted
		result.SubmissionStatus = submissionAccepted
		result.RecoveryStatus = recoverOutcomeStillRunning
		result.Evidence = evidenceBundle{
			Log:     evidencePart{Status: evidenceNotRequested, Error: "job is still running; log is not final and was not accepted as evidence"},
			Listing: newEvidencePart(evidenceNotRequested),
		}
		result.ErrorCode = "recover.still_running"
		result.Phase = "execute"
		result.Error = fmt.Sprintf("Compute job %s is still in state %q; recovery does not treat an in-progress log or output as complete evidence", jobID, info.State)
		return
	}
	result.SubmissionStatus = submissionRemoteTerminated
	evidenceCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	evidence, logText, listingText, diagnostics, warnings := collectComputeEvidence(evidenceCtx, client, sessionID, jobID, true, true)
	cancel()
	result.Evidence = evidence
	result.Diagnostics = diagnostics
	result.Warnings = append(result.Warnings, warnings...)
	result.LogText = logText
	result.ListingText = listingText
	result.rawLog = logText
	result.rawListing = listingText
	result.logArtifactName = "log.txt"
	result.listingName = "listing.txt"
	conditionKnown, conditionCode := info.JobConditionKnown, info.JobConditionCode
	if !conditionKnown && record.JobConditionKnown {
		conditionKnown, conditionCode = true, record.JobConditionCode
	}
	if conditionKnown {
		result.JobConditionKnown = true
		result.JobConditionCode = conditionCode
		code := conditionCode
		result.SYSCC = &code
	}
	status, qc := evaluateRecoveredComputeGate(info.State, diagnostics, evidence.Log, conditionKnown, conditionCode, record.QCPolicy, &result.Limitations)
	result.Status = status
	result.QC = qc
	if evidence.Log.Status != evidenceComplete {
		result.RecoveryStatus = recoverOutcomeIncomplete
		result.ErrorCode = "evidence.incomplete"
		result.Phase = "evidence"
		result.Error = "recovered SAS log evidence is " + evidence.Log.Status + "; recovery is incomplete"
		return
	}
	if status == statusFailed || status == statusCanceled || status == statusTimedOut || status == statusWarning {
		if status == statusWarning {
			result.RecoveryStatus = recoverOutcomeQuerySucceeded
			return
		}
		result.RecoveryStatus = recoverOutcomeExecutionFailedEvidenceComplete
		result.ErrorCode = "recover.execution_failed"
		result.Phase = "execute"
		result.Error = fmt.Sprintf("Compute job %s finished with status %s (QC %s); evidence is complete", jobID, status, qc.Status)
		return
	}
	if status != statusSucceeded {
		result.RecoveryStatus = recoverOutcomeIncomplete
		result.ErrorCode = "recover.incomplete"
		result.Phase = "collect"
		result.Error = fmt.Sprintf("Compute job %s status is %s; recovery is incomplete", jobID, status)
		return
	}
	result.RecoveryStatus = recoverOutcomeQuerySucceeded
}

func recordOutputsForTask(record runRecord, taskID string) []runRecordOutput {
	var outputs []runRecordOutput
	for _, output := range record.Outputs {
		if output.TaskID == taskID {
			outputs = append(outputs, output)
		}
	}
	if len(outputs) == 0 {
		for _, task := range record.Tasks {
			if task.ID == taskID {
				outputs = append(outputs, task.Outputs...)
				break
			}
		}
	}
	return outputs
}

func recordManifestForOutputs(record runRecord, mounts project.MountSet) project.Manifest {
	manifest := project.Manifest{Kind: project.Kind, Version: project.Version, Name: record.Source.ProjectPath}
	seen := map[string]struct{}{}
	add := func(storage, root string) {
		if storage == "" || root == "" {
			return
		}
		if _, exists := seen[storage]; exists {
			return
		}
		seen[storage] = struct{}{}
		manifest.Storage = append(manifest.Storage, project.Storage{Name: storage, ServerRoot: root})
	}
	for _, output := range record.Outputs {
		add(output.Storage, output.StorageRoot)
	}
	for _, output := range record.ExpectNAS {
		add(output.Storage, output.StorageRoot)
	}
	if record.LogNAS != nil {
		add(record.LogNAS.Storage, record.LogNAS.StorageRoot)
	}
	return manifest
}

func resolveRecordedOutput(output runRecordOutput, records []runRecordOutput, mountList []project.Mount) (runRecordOutput, error) {
	mountSet := project.NewMountSet(mountList)
	manifest := recordManifestForOutputs(runRecord{Outputs: records}, mountSet)
	location, err := manifest.ResolveServerPath(output.Storage, output.ServerPath, mountSet)
	if err != nil {
		return output, err
	}
	output.LocalPath = location.LocalPath
	output.LocalMapped = location.LocalMapped
	return output, nil
}

// compareRecoveredHash preserves the original recorded hash and records the
// newly observed hash. It never overwrites the original value or attributes
// changed bytes to the original job.
func compareRecoveredHash(original, observed string) (originalOut, observedOut, check, verification string, mismatch bool) {
	original = strings.TrimSpace(original)
	observed = strings.TrimSpace(observed)
	switch {
	case original == "" && observed == "":
		return "", "", "not_checked", "not_checked", false
	case original == "":
		return "", observed, "first_read", "first-bytes-read", false
	case observed == "":
		return original, "", "not_checked", "original-hash-recorded", false
	case original == observed:
		return original, observed, "match", "sha256-matches-original", false
	default:
		return original, observed, "mismatch", "sha256-mismatch-original", true
	}
}

type recoveredOutputChannel struct {
	ctx         context.Context
	client      *viya.Client
	sessionID   string
	artifactDir string
	taskID      string
	index       int
}

func verifyRecoveredPlanOutput(recorded runRecordOutput, records []runRecordOutput, mountList []project.Mount, channel recoveredOutputChannel) (runRecordOutput, []string, bool) {
	output := recorded
	original := strings.TrimSpace(recorded.OriginalSHA256)
	if original == "" {
		original = strings.TrimSpace(recorded.SHA256)
	}
	output.OriginalSHA256 = original
	output.SHA256 = original
	if resolved, err := resolveRecordedOutput(recorded, records, mountList); err == nil {
		output.LocalPath = resolved.LocalPath
		output.LocalMapped = resolved.LocalMapped
	} else {
		output.Error = err.Error()
	}
	var problems []string
	hasProblem := false
	problem := func(message string) {
		hasProblem = true
		problems = append(problems, message)
	}
	saveRecoveredDelivery := func(content []byte) error {
		if output.Deliver != plan.DeliverLocal {
			return nil
		}
		rel := strings.TrimSpace(output.DeliveryPath)
		if rel == "" {
			rel = filepath.Join("outputs", fmt.Sprintf("%02d-%s", channel.index, sanitizeArtifactName(channel.taskID)), filepath.Base(output.Path))
		}
		fail := func(err error) error {
			output.DeliveryStatus = "failed"
			output.DeliveryPath = ""
			output.RecoveredPath = ""
			output.HandoffReady = false
			return err
		}
		if channel.artifactDir == "" {
			return fail(fmt.Errorf("local delivery was declared but recovery has no --artifact-dir destination"))
		}
		target, err := resolveWithinRoot(channel.artifactDir, rel)
		if err != nil {
			return fail(err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return fail(err)
		}
		if err := writeFileExclusive(target, content, 0o600); err != nil {
			return fail(err)
		}
		relative, _ := filepath.Rel(channel.artifactDir, target)
		output.DeliveryStatus = "saved"
		output.DeliveryPath = filepath.ToSlash(relative)
		output.RecoveredPath = output.DeliveryPath
		return nil
	}
	if !output.LocalMapped || output.LocalPath == "" {
		output.ObservedSHA256 = ""
		output.HashCheck = "not_checked"
		previousStatus := output.Status
		if output.Verify == "bytes" && channel.client != nil && channel.sessionID != "" &&
			output.ServerPath != "" && sdkSupportsComputeFileRead(channel.client) {
			readCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			content, readErr := readComputeFileViaSession(readCtx, channel.client, channel.sessionID, output.ServerPath, maxComputeFileReadBytes)
			cancel()
			if readErr != nil {
				output.Status = deliverableUnreadable
				output.Source = "compute-file-session"
				output.Verification = "compute-file-read-failed"
				output.Error = "storage " + output.Storage + " is not mapped and the Compute file read channel failed: " + readErr.Error()
				problem("task output " + output.Name + ": " + output.Error)
				return output, problems, true
			}
			output.Source = "compute-file-session"
			output.Bytes = content.Bytes
			if formatErr := validateComputeFileFormat(firstNonEmpty(output.Path, output.Name), content.Content, content.ContentType); formatErr != nil {
				output.Status = deliverableInvalid
				output.Verification = "compute-file-format-invalid"
				output.Error = formatErr.Error()
				problem("task output " + output.Name + " is invalid: " + output.Error)
				return output, problems, true
			}
			origOut, obsOut, check, verification, mismatch := compareRecoveredHash(original, content.SHA256)
			output.OriginalSHA256 = origOut
			output.SHA256 = origOut
			output.ObservedSHA256 = obsOut
			output.HashCheck = check
			output.Verification = verification
			if mismatch {
				output.Status = deliverableChanged
				output.DeliveryStatus = ""
				output.DeliveryPath = ""
				output.RecoveredPath = ""
				output.HandoffReady = false
				output.Error = fmt.Sprintf("Compute file content changed: observed SHA-256 %s does not match recorded original SHA-256 %s; original hash preserved and new bytes are not attributed to the original job", obsOut, origOut)
				problem("task output " + output.Name + ": " + output.Error)
				return output, problems, true
			}
			if check == "first_read" {
				output.Status = deliverableObserved
				output.Verification = "compute-file-first-bytes-read"
				output.Error = "no recorded original SHA-256; bytes were read for the first time on this recovery and are not verified against the original job"
				output.HandoffReady = false
				problem("task output " + output.Name + ": " + output.Error)
				return output, problems, true
			}
			if deliverErr := saveRecoveredDelivery(content.Content); deliverErr != nil {
				output.Status = deliverableUnreadable
				output.Verification = "local-delivery-write-failed"
				output.Error = deliverErr.Error()
				problem("task output " + output.Name + ": " + output.Error)
				return output, problems, true
			}
			output.Status = planDeliverableVerified
			if output.DeliveryStatus == "saved" {
				output.Verification = "compute-file-sha256-matches-original-and-local-delivery"
			} else {
				output.Verification = "compute-file-sha256-matches-original-and-format"
			}
			output.HandoffReady = true
			return output, problems, false
		}
		if output.Verify == "bytes" {
			output.Status = deliverableUnsupported
			output.Verification = "bytes-unverified"
			output.Error = "storage " + output.Storage + " is not mapped on this recovery client; declared verify: bytes deliverables were not verified"
			problem("task output " + output.Name + ": " + output.Error)
		} else {
			output.Status = planDeliverableReference
			output.Verification = "reference-only"
			output.Error = "storage " + output.Storage + " is not mapped on this recovery client; bytes were not verified"
		}
		if previousStatus != "" && previousStatus != "ready" && previousStatus != planDeliverableReference && previousStatus != planDeliverableVerified {
			output.Error += " (recorded status was " + previousStatus + ")"
		}
		return output, problems, hasProblem
	}
	location := project.Location{
		Storage: output.Storage, Path: output.Path, ServerPath: output.ServerPath,
		LocalPath: output.LocalPath, LocalMapped: true, LocalExists: true,
	}
	root, _ := project.NewMountSet(mountList).Lookup(output.Storage)
	if _, statErr := os.Stat(output.LocalPath); statErr != nil {
		if os.IsNotExist(statErr) {
			output.Status = deliverableMissing
			output.Verification = "not-found"
		} else {
			output.Status = deliverableUnreadable
			output.Verification = "local-stat-failed"
		}
		output.Error = statErr.Error()
		problem("task output " + output.Name + " is " + output.Status + ": " + output.Error)
		return output, problems, true
	}
	digest, verifyErr := project.VerifyLocal(location, root)
	if verifyErr != nil {
		output.Status = deliverableUnreadable
		output.Verification = "local-read-failed"
		output.Error = verifyErr.Error()
		problem("task output " + output.Name + " is unreadable: " + output.Error)
		return output, problems, true
	}
	output.Bytes = digest.Bytes
	origOut, obsOut, check, verification, mismatch := compareRecoveredHash(original, digest.SHA256)
	output.OriginalSHA256 = origOut
	output.SHA256 = origOut
	output.ObservedSHA256 = obsOut
	output.HashCheck = check
	output.Verification = verification
	var localBytes []byte
	if output.Deliver == plan.DeliverLocal || output.Verify == "bytes" {
		if output.Deliver == plan.DeliverLocal {
			var readErr error
			localBytes, readErr = readLocalOutputBytes(output.LocalPath, maxBatchDeliverableBytes)
			if readErr != nil {
				output.Status = deliverableUnreadable
				output.Verification = "local-read-failed"
				output.Error = readErr.Error()
				problem("task output " + output.Name + " is unreadable: " + output.Error)
				return output, problems, true
			}
			if err := validateDeliverableBytes(firstNonEmpty(output.Path, output.Name), localBytes); err != nil {
				output.Status = deliverableInvalid
				output.Verification = "local-format-invalid"
				output.Error = err.Error()
				problem("task output " + output.Name + " is invalid: " + output.Error)
				return output, problems, true
			}
		} else if err := validateLocalContent(output.LocalPath, output.LocalPath, digest.Bytes); err != nil {
			output.Status = deliverableInvalid
			output.Verification = "local-format-invalid"
			output.Error = err.Error()
			problem("task output " + output.Name + " is invalid: " + output.Error)
			return output, problems, true
		}
	}
	if mismatch {
		output.Status = deliverableChanged
		output.DeliveryStatus = ""
		output.DeliveryPath = ""
		output.RecoveredPath = ""
		output.HandoffReady = false
		output.Error = fmt.Sprintf("NAS file content changed: observed SHA-256 %s does not match recorded original SHA-256 %s; original hash preserved and new bytes are not attributed to the original job", obsOut, origOut)
		problem("task output " + output.Name + ": " + output.Error)
		return output, problems, true
	}
	if output.Verify == "reference" || output.Allocation != plan.AllocationRun {
		output.Status = planDeliverableReference
		if check == "match" {
			output.Verification = "reference-sha256-matches-original"
		} else if check == "first_read" {
			output.Verification = "reference-first-bytes-read"
		} else {
			output.Verification = "reference-only"
		}
		if output.Allocation == plan.AllocationFixed {
			output.HandoffReady = false
		}
		return output, problems, false
	}
	if check == "first_read" {
		output.Status = deliverableObserved
		output.Error = "no recorded original SHA-256; bytes were read for the first time on this recovery and is not verified against the original job"
		output.HandoffReady = false
		problem("task output " + output.Name + ": " + output.Error)
		return output, problems, true
	}
	if output.Deliver == plan.DeliverLocal {
		content := localBytes
		if content == nil {
			content, verifyErr = readLocalOutputBytes(output.LocalPath, maxBatchDeliverableBytes)
			if verifyErr != nil {
				output.Status = deliverableUnreadable
				output.Verification = "local-delivery-read-failed"
				output.Error = verifyErr.Error()
				problem("task output " + output.Name + ": " + output.Error)
				return output, problems, true
			}
		}
		if deliverErr := saveRecoveredDelivery(content); deliverErr != nil {
			output.Status = deliverableUnreadable
			output.Verification = "bytes-verified-local-delivery-write-failed"
			output.Error = deliverErr.Error()
			problem("task output " + output.Name + ": " + output.Error)
			return output, problems, true
		}
		output.Verification = "sha256-matches-original-and-local-delivery"
	} else {
		output.Verification = "sha256-matches-original-and-format"
	}
	output.Status = planDeliverableVerified
	output.HandoffReady = true
	return output, problems, false
}

func writeRecoverTaskEvidence(dir string, index int, entry *recoverTaskResult, includeOutput bool) error {
	if includeOutput {
		entry.Log = entry.rawLog
		entry.Listing = entry.rawListing
	}
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	relDir := filepath.Join("tasks", fmt.Sprintf("%02d-%s", index, sanitizeArtifactName(entry.ID)))
	absDir := filepath.Join(dir, relDir)
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return fmt.Errorf("create task recovery directory: %w", err)
	}
	entry.ArtifactDir = absDir
	if entry.Evidence.Log.Status == evidenceComplete || entry.Evidence.Log.Status == evidencePartial {
		relLog := filepath.Join(relDir, "log.txt")
		if err := writeFileExclusive(filepath.Join(absDir, "log.txt"), []byte(entry.rawLog), 0o600); err != nil {
			return fmt.Errorf("write task %s log.txt: %w", entry.ID, err)
		}
		entry.LogPath = filepath.ToSlash(relLog)
		entry.LogSHA256 = evidenceHash(entry.Evidence.Log, entry.rawLog)
	}
	if entry.Evidence.Listing.Status == evidenceComplete || entry.Evidence.Listing.Status == evidencePartial {
		relListing := filepath.Join(relDir, "listing.txt")
		if err := writeFileExclusive(filepath.Join(absDir, "listing.txt"), []byte(entry.rawListing), 0o600); err != nil {
			return fmt.Errorf("write task %s listing.txt: %w", entry.ID, err)
		}
		entry.ListingPath = filepath.ToSlash(relListing)
		entry.ListingSHA256 = evidenceHash(entry.Evidence.Listing, entry.rawListing)
	}
	content, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileExclusive(filepath.Join(absDir, "result.json"), content, 0o600); err != nil {
		return fmt.Errorf("write task %s result.json: %w", entry.ID, err)
	}
	return nil
}

func recoveryOutputMetadata(outputs []runRecordOutput) []runRecordOutput {
	result := make([]runRecordOutput, 0, len(outputs))
	for _, output := range outputs {
		output.Status = ""
		output.Source = ""
		output.Verification = "not_run"
		output.DeliveryStatus = ""
		output.DeliveryPath = ""
		output.SourceSessionID = ""
		output.SourceJobID = ""
		output.Bytes = 0
		output.SHA256 = ""
		output.HandoffReady = false
		output.Error = ""
		output.RecoveredPath = ""
		output.ObservedSHA256 = ""
		output.OriginalSHA256 = ""
		output.HashCheck = ""
		result = append(result, output)
	}
	return result
}

func recoverWorkflow(ctx context.Context, client *viya.Client, record runRecord, opts *recoverOptions, mountList []project.Mount, result *recoverResult) {
	if len(record.Tasks) == 0 {
		result.ErrorCode = "recover.missing_ids"
		result.Phase = "query"
		result.Error = "run record has no task ID list; cannot recover plan tasks without guessing"
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	var scopeIssues []string
	if record.WorkflowScope == nil {
		message := "run record does not persist the workflow selection scope or effective acceptance; evidence was collected but full workflow completion cannot be asserted"
		result.Limitations = append(result.Limitations, message)
		scopeIssues = append(scopeIssues, message)
	} else {
		known := map[string]struct{}{}
		for _, task := range record.Tasks {
			known[task.ID] = struct{}{}
		}
		if len(record.WorkflowScope.SelectedSteps) == 0 && len(record.Tasks) > 0 {
			message := "run record workflow scope has an empty selected step list; full workflow completion cannot be asserted"
			result.Limitations = append(result.Limitations, message)
			scopeIssues = append(scopeIssues, message)
		}
		for _, id := range record.WorkflowScope.SelectedSteps {
			if _, exists := known[id]; !exists {
				message := fmt.Sprintf("recorded workflow selection step %q is missing from the recorded task list; full workflow completion cannot be asserted", id)
				result.Limitations = append(result.Limitations, message)
				scopeIssues = append(scopeIssues, message)
			}
		}
	}
	var failureMessages []string
	addFailure := func(message string) {
		if message != "" {
			failureMessages = append(failureMessages, message)
		}
	}
	var tasks []recoverTaskResult
	for index, task := range record.Tasks {
		entry := recoverTaskResult{
			ID: task.ID, SessionID: task.SessionID, JobID: task.JobID, State: task.State,
			Status: task.Status, SubmissionStatus: task.SubmissionStatus,
			ExecutionStatus: task.Execution, LogGateStatus: task.LogGate,
			ArtifactStatus: task.Artifacts, ErrorCode: task.ErrorCode,
			Error:    task.Error,
			QC:       qcSummary{Policy: "not_recorded", Status: qcNotRun},
			Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
		}
		recordedTaskOutputs := recordOutputsForTask(record, task.ID)
		if task.SessionID == "" || task.JobID == "" {
			entry.Outputs = recoveryOutputMetadata(recordedTaskOutputs)
			switch {
			case task.Status == statusSkipped:
				entry.Status = statusSkipped
				entry.RecoveryStatus = recoverOutcomeNotTriggered
				if entry.ErrorCode == "" {
					entry.ErrorCode = "workflow.condition_not_triggered"
				}
			case taskSubmissionUncertain(record, task):
				entry.Status = statusUnknown
				entry.SubmissionStatus = submissionUnknown
				entry.RecoveryStatus = recoverOutcomeSubmissionUnknown
				entry.ErrorCode = "recover.submission_unknown"
				entry.Phase = "submit"
				entry.Error = "task has no jobId and submission state is unknown; recovery did not guess or resubmit"
				addFailure("task " + task.ID + ": submission result unknown; no jobId recorded")
			case task.Status == statusBlocked || task.Status == statusNotStarted || task.Status == "blocked" || task.Status == "not_started":
				entry.RecoveryStatus = recoverOutcomeNotRun
				if entry.Status == "" {
					entry.Status = statusNotStarted
				}
				if entry.Error == "" {
					entry.Error = "task was not dispatched or was blocked; the workflow is incomplete"
				}
				addFailure("task " + task.ID + ": status " + entry.Status + "; the workflow is incomplete")
			default:
				entry.RecoveryStatus = recoverOutcomeNotRun
				if entry.Status == "" {
					entry.Status = statusNotStarted
				}
				if entry.Error == "" {
					entry.Error = "task has no jobId; recovery cannot verify its execution"
				}
				addFailure("task " + task.ID + ": no jobId recorded; the workflow is incomplete")
			}
			tasks = append(tasks, entry)
			continue
		}
		info, err := client.GetComputeJobInfo(ctx, task.SessionID, task.JobID)
		if err != nil {
			entry.ErrorCode = "recover.query_failed"
			entry.Phase = "query"
			entry.Error = err.Error()
			entry.RecoveryStatus = recoverOutcomeIncomplete
			if entry.Status == "" {
				entry.Status = statusUnknown
			}
			addFailure("task " + task.ID + ": " + err.Error())
			entry.Outputs = recoveryOutputMetadata(recordedTaskOutputs)
			tasks = append(tasks, entry)
			continue
		}
		entry.State = info.State
		entry.ExecutionStatus = executionStatusFromState(info.State)
		if !isTerminalComputeState(info.State) {
			entry.Status = statusAccepted
			entry.SubmissionStatus = submissionAccepted
			entry.RecoveryStatus = recoverOutcomeStillRunning
			entry.QC = qcSummary{Policy: "not_recorded", Status: qcNotRun, Messages: []string{"job is still running; log gate was not evaluated"}}
			entry.Evidence = evidenceBundle{
				Log:     evidencePart{Status: evidenceNotRequested, Error: "job is still running; log is not final and was not accepted as evidence"},
				Listing: newEvidencePart(evidenceNotRequested),
			}
			entry.ArtifactStatus = "not_checked"
			if task.QCPolicy != "" {
				entry.QC.Policy = task.QCPolicy
			}
			entry.Outputs = recoveryOutputMetadata(recordedTaskOutputs)
			tasks = append(tasks, entry)
			continue
		}
		entry.SubmissionStatus = submissionRemoteTerminated
		evidenceCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		evidence, logText, listingText, diagnostics, warnings := collectComputeEvidence(evidenceCtx, client, task.SessionID, task.JobID, true, true)
		cancel()
		entry.Evidence = evidence
		entry.Diagnostics = diagnostics
		entry.rawLog = logText
		entry.rawListing = listingText
		if len(warnings) > 0 && entry.Error == "" {
			entry.Error = strings.Join(warnings, "; ")
		}
		conditionKnown, conditionCode := info.JobConditionKnown, info.JobConditionCode
		if !conditionKnown && task.JobConditionKnown {
			conditionKnown, conditionCode = true, task.JobConditionCode
		}
		if conditionKnown {
			entry.JobConditionKnown = true
			entry.JobConditionCode = conditionCode
			code := conditionCode
			entry.SYSCC = &code
		}
		policy := task.QCPolicy
		if policy == "" {
			policy = record.QCPolicy
		}
		status, qc := evaluateRecoveredComputeGate(info.State, diagnostics, evidence.Log, conditionKnown, conditionCode, policy, &result.Limitations)
		entry.Status = status
		entry.QC = qc
		entry.LogGateStatus = qc.Status
		entry.RecoveryStatus = recoverOutcomeQuerySucceeded
		entry.ErrorCode = ""
		entry.Error = ""
		if evidence.Log.Status != evidenceComplete {
			entry.RecoveryStatus = recoverOutcomeIncomplete
			entry.ErrorCode = "evidence.incomplete"
			entry.Phase = "evidence"
			entry.Error = "SAS log evidence is " + evidence.Log.Status
			addFailure("task " + task.ID + ": " + entry.Error)
		} else if status == statusFailed || status == statusCanceled || status == statusTimedOut || qc.Status == qcFailed {
			entry.RecoveryStatus = recoverOutcomeExecutionFailedEvidenceComplete
			entry.ErrorCode = "recover.execution_failed"
			entry.Phase = "execute"
			entry.Error = fmt.Sprintf("task finished with status %s (QC %s); evidence is complete", status, qc.Status)
			addFailure("task " + task.ID + ": " + entry.Error)
		} else if status == statusWarning {
			entry.RecoveryStatus = recoverOutcomeQuerySucceeded
		} else if status != statusSucceeded {
			entry.RecoveryStatus = recoverOutcomeIncomplete
			entry.ErrorCode = "recover.incomplete"
			entry.Phase = "collect"
			entry.Error = fmt.Sprintf("task status is %s; recovery is incomplete", status)
			addFailure("task " + task.ID + ": " + entry.Error)
		}
		// Re-verify recorded outputs through the new local NAS mapping.
		outputProblems := false
		allRecords := record.Outputs
		if len(allRecords) == 0 {
			for _, t := range record.Tasks {
				allRecords = append(allRecords, t.Outputs...)
			}
		}
		for _, recorded := range recordOutputsForTask(record, task.ID) {
			channel := recoveredOutputChannel{
				ctx: ctx, client: client, sessionID: task.SessionID,
				artifactDir: opts.artifactDir, taskID: task.ID, index: index + 1,
			}
			output, problems, hasProblem := verifyRecoveredPlanOutput(recorded, allRecords, mountList, channel)
			entry.Outputs = append(entry.Outputs, output)
			for _, message := range problems {
				addFailure(message)
			}
			if hasProblem {
				outputProblems = true
			}
		}
		if outputProblems {
			if entry.RecoveryStatus == recoverOutcomeQuerySucceeded || entry.RecoveryStatus == recoverOutcomeExecutionFailedEvidenceComplete {
				entry.RecoveryStatus = recoverOutcomeIncomplete
				if entry.ErrorCode == "" || entry.ErrorCode == "recover.execution_failed" {
					entry.ErrorCode = "recover.inconsistent"
					entry.Phase = "collect"
					entry.Error = "one or more recorded outputs could not be verified against the original evidence"
				}
			}
		}
		if len(entry.Outputs) == 0 {
			entry.ArtifactStatus = "not_declared"
		} else {
			allVerified := true
			anyReference := false
			for _, output := range entry.Outputs {
				switch output.Status {
				case planDeliverableVerified:
				case planDeliverableReference:
					anyReference = true
					allVerified = false
				default:
					allVerified = false
				}
			}
			switch {
			case allVerified:
				entry.ArtifactStatus = "verified"
			case anyReference:
				entry.ArtifactStatus = "reference"
			default:
				entry.ArtifactStatus = "incomplete"
			}
		}
		if err := writeRecoverTaskEvidence(opts.artifactDir, index+1, &entry, opts.includeOutput); err != nil {
			recordRecoverArtifactError(result, err)
			entry.LogPath = ""
			entry.ListingPath = ""
			entry.LogSHA256 = ""
			entry.ListingSHA256 = ""
			addFailure("task " + task.ID + ": artifact persistence failed: " + err.Error())
		}
		tasks = append(tasks, entry)
	}
	result.Tasks = tasks
	if opts.artifactDir == "" {
		result.Warnings = append(result.Warnings, "no --artifact-dir supplied; recovered logs/listings were not written to disk")
	}
	aggregateRecoveredPlanResult(result, record, tasks, failureMessages, scopeIssues)
}

func aggregateRecoveredPlanResult(result *recoverResult, record runRecord, tasks []recoverTaskResult, failureMessages []string, scopeIssues []string) {
	hasUnknown, hasSubmitting, hasAccepted, hasTerminal, hasRejected := false, false, false, false, false
	anyAccepted := false
	hasStillRunning, hasIncomplete, hasExecFailed, hasInconsistent := false, false, false, false
	anyFailed, anyCanceled, anyTimedOut, anyWarning, anySucceeded, anyUnknownStatus := false, false, false, false, false, false
	anyBlocked, anyNotStarted, anySkipped := false, false, false
	stateSet := false
	runningState := ""
	tasksByID := map[string]recoverTaskResult{}
	for _, task := range tasks {
		tasksByID[task.ID] = task
		if task.State != "" && !stateSet {
			result.State = task.State
			stateSet = true
		}
		if task.State != "" && runningState == "" && !isTerminalComputeState(task.State) {
			runningState = task.State
		}
		switch task.SubmissionStatus {
		case submissionSubmitting:
			hasSubmitting = true
		case submissionUnknown:
			hasUnknown = true
		case submissionRejected:
			hasRejected = true
		case submissionAccepted:
			hasAccepted = true
			if isTerminalComputeState(task.State) {
				hasTerminal = true
			}
		case submissionRemoteTerminated:
			hasTerminal = true
		}
		if task.ErrorCode == "recover.inconsistent" {
			hasInconsistent = true
		}
		for _, output := range task.Outputs {
			if output.Status == deliverableChanged || output.HashCheck == "mismatch" || output.Status == deliverableObserved || output.HashCheck == "first_read" {
				hasInconsistent = true
			}
		}
		switch task.RecoveryStatus {
		case recoverOutcomeStillRunning:
			hasStillRunning = true
		case recoverOutcomeSubmissionUnknown:
			hasUnknown = true
		case recoverOutcomeIncomplete:
			hasIncomplete = true
		case recoverOutcomeExecutionFailedEvidenceComplete:
			hasExecFailed = true
		case recoverOutcomeNotRun:
			if task.Status != statusSkipped {
				hasIncomplete = true
			}
		}
		switch task.Status {
		case statusFailed:
			anyFailed = true
		case statusAccepted:
			anyAccepted = true
		case statusCanceled:
			anyCanceled = true
		case statusTimedOut:
			anyTimedOut = true
		case statusWarning:
			anyWarning = true
		case statusSucceeded:
			anySucceeded = true
		case statusUnknown:
			anyUnknownStatus = true
		case statusBlocked:
			anyBlocked = true
		case statusNotStarted:
			anyNotStarted = true
		case statusSkipped:
			anySkipped = true
		}
	}
	if runningState != "" {
		result.State = runningState
	} else if hasStillRunning && result.State == "" {
		result.State = "running"
	}
	// Top-level execution status.
	switch {
	case anyFailed:
		result.Status = statusFailed
	case hasStillRunning || anyAccepted:
		result.Status = statusAccepted
	case anyCanceled:
		result.Status = statusCanceled
	case anyTimedOut:
		result.Status = statusTimedOut
	case anyUnknownStatus || hasUnknown:
		result.Status = statusUnknown
	case anyBlocked:
		result.Status = statusBlocked
	case anyNotStarted:
		result.Status = statusNotStarted
	case anyWarning:
		result.Status = statusWarning
	case anySucceeded:
		result.Status = statusSucceeded
	case anySkipped:
		result.Status = statusSkipped
	default:
		result.Status = statusUnknown
	}
	// A completed query on some tasks is not whole-workflow success: scope
	// gaps or incomplete required deliverables must not leave a success status.
	if (result.Status == statusSucceeded || result.Status == statusWarning || result.Status == statusSkipped) &&
		(len(scopeIssues) > 0 || hasIncomplete) {
		result.Status = statusUnknown
	}
	switch {
	case hasSubmitting:
		result.SubmissionStatus = submissionSubmitting
	case hasUnknown:
		result.SubmissionStatus = submissionUnknown
	case hasStillRunning || (hasAccepted && !hasTerminal):
		result.SubmissionStatus = submissionAccepted
	case hasTerminal:
		result.SubmissionStatus = submissionRemoteTerminated
	case hasRejected:
		result.SubmissionStatus = submissionRejected
	default:
		result.SubmissionStatus = submissionNotSubmitted
	}
	// Aggregate QC. Condition branches that were not triggered carry no QC.
	seenPolicies := map[string]struct{}{}
	summary := qcSummary{Status: qcNotRun}
	for _, task := range tasks {
		if task.Status == statusSkipped {
			continue
		}
		seenPolicies[task.QC.Policy] = struct{}{}
		summary.Errors += task.QC.Errors
		summary.Warnings += task.QC.Warnings
		switch task.QC.Status {
		case qcFailed:
			summary.Status = qcFailed
		case qcIncomplete:
			if summary.Status != qcFailed {
				summary.Status = qcIncomplete
			}
		case qcPassed:
			if summary.Status == qcNotRun {
				summary.Status = qcPassed
			}
		}
		for _, message := range task.QC.Messages {
			summary.Messages = append(summary.Messages, task.ID+": "+message)
		}
	}
	if len(seenPolicies) == 1 {
		for policy := range seenPolicies {
			summary.Policy = policy
		}
	} else if len(seenPolicies) > 1 {
		summary.Policy = "mixed"
	} else {
		summary.Policy = "not_recorded"
	}
	result.QC = summary
	// Deliverables follow the recorded workflow selection scope and effective
	// acceptance. Without explicit acceptance.required, non-intermediate
	// outputs of selected steps are expected, except outputs of condition
	// branches that were not triggered by design.
	type expectedRef struct {
		taskID     string
		outputName string
	}
	var expected []expectedRef
	recordedAll := map[string]runRecordOutput{}
	for _, task := range record.Tasks {
		for _, output := range recordOutputsForTask(record, task.ID) {
			recordedAll[task.ID+"."+output.Name] = output
		}
	}
	explicitAcceptance := false
	var requiredRefs []string
	if record.WorkflowScope != nil {
		explicitAcceptance = record.WorkflowScope.AcceptanceExplicit || len(record.WorkflowScope.AcceptanceRequired) > 0
		requiredRefs = record.WorkflowScope.AcceptanceRequired
	}
	if explicitAcceptance {
		for _, ref := range requiredRefs {
			parts := strings.SplitN(ref, ".", 2)
			if len(parts) != 2 {
				continue
			}
			expected = append(expected, expectedRef{taskID: parts[0], outputName: parts[1]})
		}
	} else {
		for _, task := range record.Tasks {
			entry := tasksByID[task.ID]
			if entry.Status == statusSkipped {
				continue
			}
			for _, output := range recordOutputsForTask(record, task.ID) {
				if output.Role == plan.RoleIntermediate {
					continue
				}
				expected = append(expected, expectedRef{taskID: task.ID, outputName: output.Name})
			}
		}
	}
	bundle := deliverableBundle{Status: deliverableIncomplete, Expected: len(expected)}
	if len(expected) == 0 {
		bundle = newDeliverableBundle()
	} else {
		allReference := true
		for _, item := range expected {
			key := item.taskID + "." + item.outputName
			entryTask, taskExists := tasksByID[item.taskID]
			var matched *runRecordOutput
			if taskExists {
				for index := range entryTask.Outputs {
					if entryTask.Outputs[index].Name == item.outputName {
						matched = &entryTask.Outputs[index]
						break
					}
				}
			}
			recorded, recordedExists := recordedAll[key]
			if matched == nil && recordedExists {
				copyValue := recorded
				copyValue.Status = ""
				matched = &copyValue
			}
			if matched == nil || matched.Status == "" {
				status := statusNotStarted
				errorMessage := fmt.Sprintf("required output %s was not recorded", key)
				if taskExists {
					status = firstNonEmpty(entryTask.Status, "not_started")
					errorMessage = fmt.Sprintf("required output %s was not verified (task status %s)", key, status)
				}
				entry := deliverableFile{
					Name: key, Required: true, Source: "plan-output", Status: deliverableMissing,
					Verification: "not-run", Error: errorMessage,
				}
				if taskExists {
					entry.SourceJob = firstNonEmpty(entryTask.JobID, recorded.SourceJobID)
					entry.SourceSessionID = firstNonEmpty(entryTask.SessionID, recorded.SourceSessionID)
				}
				bundle.Files = append(bundle.Files, entry)
				bundle.Missing++
				allReference = false
				continue
			}
			output := *matched
			entry := deliverableFile{
				Name: output.Name, Required: true, Path: firstNonEmpty(output.DeliveryPath, output.ServerPath), ServerPath: output.ServerPath,
				LocalPath: output.LocalPath, Size: int(output.Bytes), SHA256: output.SHA256,
				Source: output.Source, SourceJob: firstNonEmpty(output.SourceJobID, entryTask.JobID),
				SourceSessionID: firstNonEmpty(output.SourceSessionID, entryTask.SessionID),
				Verification:    output.Verification, DeliveryStatus: output.DeliveryStatus, DeliveryPath: output.DeliveryPath,
				OriginalSHA256: output.OriginalSHA256, ObservedSHA256: output.ObservedSHA256,
				HashCheck: output.HashCheck, Error: output.Error,
			}
			switch output.Status {
			case planDeliverableVerified:
				entry.Status = deliverableCollected
				bundle.Collected++
				allReference = false
			case planDeliverableReference:
				if output.HandoffReady {
					entry.Status = planDeliverableReference
				} else {
					entry.Status = deliverableIncomplete
					entry.Error = firstNonEmpty(output.Error, "reference output has no trusted existence evidence")
					bundle.Missing++
					allReference = false
				}
			case deliverableChanged:
				entry.Status = deliverableChanged
				bundle.Missing++
				allReference = false
			case deliverableObserved:
				entry.Status = deliverableObserved
				bundle.Missing++
				allReference = false
			default:
				entry.Status = output.Status
				if entry.Status == "" {
					entry.Status = deliverableMissing
				}
				bundle.Missing++
				allReference = false
			}
			bundle.Files = append(bundle.Files, entry)
		}
		switch {
		case bundle.Missing > 0:
			bundle.Status = deliverableIncomplete
		case bundle.Collected == bundle.Expected:
			bundle.Status = deliverableCollected
		case allReference:
			bundle.Status = planDeliverableReference
		default:
			bundle.Status = deliverableIncomplete
		}
		if bundle.Status == planDeliverableReference {
			bundle.Reason = "recorded outputs are remote references with existence evidence; their bytes were not read on this recovery client"
		}
	}
	result.Deliverables = bundle
	if bundle.Status == deliverableIncomplete {
		hasIncomplete = true
		failureMessages = append(failureMessages, "required workflow deliverables are not all verified; formal delivery is incomplete")
	}
	if bundle.Status == planDeliverableReference {
		result.Warnings = append(result.Warnings, "recorded outputs are remote references only; no bytes were verified on this recovery client")
	}
	if len(scopeIssues) > 0 {
		hasIncomplete = true
		failureMessages = append(failureMessages, scopeIssues...)
	}
	if (result.Status == statusSucceeded || result.Status == statusWarning || result.Status == statusSkipped) &&
		(len(scopeIssues) > 0 || hasIncomplete) {
		result.Status = statusUnknown
	}
	// Outcome aggregation.
	switch {
	case hasUnknown:
		result.RecoveryStatus = recoverOutcomeSubmissionUnknown
		result.ErrorCode = "recover.submission_unknown"
		result.Phase = "submit"
		result.Error = "one or more tasks have an unknown submission state; recovery did not retry or guess IDs: " + strings.Join(failureMessages, "; ")
	case hasStillRunning:
		result.RecoveryStatus = recoverOutcomeStillRunning
		result.ErrorCode = "recover.still_running"
		result.Phase = "execute"
		result.Error = "one or more plan tasks are still running; in-progress logs/artifacts were not accepted as final evidence"
		if len(failureMessages) > 0 {
			result.Warnings = append(result.Warnings, failureMessages...)
		}
	case hasIncomplete || result.ArtifactError != "":
		result.RecoveryStatus = recoverOutcomeIncomplete
		if result.ErrorCode == "" {
			if hasInconsistent {
				result.ErrorCode = "recover.inconsistent"
			} else {
				result.ErrorCode = "recover.incomplete"
			}
			result.Phase = "collect"
			result.Error = strings.Join(failureMessages, "; ")
		}
	case hasExecFailed:
		result.RecoveryStatus = recoverOutcomeExecutionFailedEvidenceComplete
		result.ErrorCode = "recover.execution_failed"
		result.Phase = "execute"
		result.Error = strings.Join(failureMessages, "; ")
	default:
		result.RecoveryStatus = recoverOutcomeQuerySucceeded
	}
	if result.RecoveryStatus == recoverOutcomeExecutionFailedEvidenceComplete && result.Error == "" {
		result.Error = "execution failed but recovered evidence is complete"
	}
}

func recoverBatch(ctx context.Context, client *viya.Client, record runRecord, opts *recoverOptions, mountList []project.Mount, result *recoverResult) {
	fileSetID := record.IDs.FileSetID
	jobID := record.IDs.JobID
	if fileSetID == "" {
		result.ErrorCode = "recover.missing_ids"
		result.Phase = "query"
		result.Error = "run record has no fileSetId; no Batch file set can be read"
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	result.FileSetID = fileSetID
	formal := record.FormalDelivery || len(record.ExpectedFiles) > 0 || len(record.ExpectNAS) > 0
	result.Deliverables = newDeliverableBundle()
	result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	result.ZeroQualityForLegacy(&record)
	if jobID == "" {
		if isUncertainSubmission(record.Status) {
			result.Status = statusUnknown
			result.State = record.State
			result.SubmissionStatus = submissionUnknown
			result.RecoveryStatus = recoverOutcomeSubmissionUnknown
			result.ErrorCode = "recover.submission_unknown"
			result.Phase = "submit"
			result.Error = "run record has no Batch jobId and records a submitting/unknown submission state; the remote state is unknown and recovery did not resubmit or guess an ID"
			return
		}
		if formal {
			result.Status = statusUnknown
			result.RecoveryStatus = recoverOutcomeIncomplete
			result.ErrorCode = "batch.source_unverified"
			result.Phase = "verify"
			result.Error = "formal Batch delivery requires a recorded jobId; the run record has none"
			return
		}
		result.Warnings = append(result.Warnings, "run record has no jobId; collecting the file set as an ordinary read-only recovery without job association")
	} else {
		job, err := client.GetBatchJobInfo(ctx, jobID)
		if err != nil {
			result.ErrorCode = "recover.job_unreadable"
			result.Phase = "query"
			result.Error = err.Error()
			result.RecoveryStatus = recoverOutcomeIncomplete
			return
		}
		result.State = job.State
		if strings.TrimSpace(record.LogFile) == "" && strings.TrimSpace(job.LogFile) != "" {
			record.LogFile = strings.TrimSpace(job.LogFile)
		}
		if job.State != "" {
			result.Status = classifyBatchStatus(job.State, job.ReturnCode, job.ReturnCodeKnown)
		}
		if !isTerminalBatchState(job.State) {
			result.Status = statusAccepted
			result.SubmissionStatus = submissionAccepted
			result.RecoveryStatus = recoverOutcomeStillRunning
			result.ErrorCode = "recover.still_running"
			result.Phase = "execute"
			result.Error = fmt.Sprintf("Batch job %s has not reached a verified terminal state (state %q); in-progress files/logs were not accepted as final evidence", jobID, job.State)
			return
		}
		result.SubmissionStatus = submissionRemoteTerminated
		switch {
		case strings.TrimSpace(job.FileSetID) == "":
			result.SourceVerification = "unverified: job record has no fileSetId"
		case job.FileSetID != fileSetID:
			result.SourceVerification = "mismatch: job belongs to file set " + job.FileSetID
		default:
			result.SourceVerification = "verified: job fileSetId matches"
		}
		if strings.HasPrefix(result.SourceVerification, "mismatch:") {
			result.ErrorCode = "batch.file_set_mismatch"
			result.Phase = "verify"
			result.Error = "Batch job " + jobID + " belongs to " + job.FileSetID + ", not " + fileSetID + "; refusing to collect files or claim the source"
			result.RecoveryStatus = recoverOutcomeIncomplete
			return
		}
		if formal && !strings.HasPrefix(result.SourceVerification, "verified:") {
			result.ErrorCode = "batch.source_unverified"
			result.Phase = "verify"
			result.Error = "formal Batch recovery requires a verified job-to-file-set association: " + result.SourceVerification
			result.RecoveryStatus = recoverOutcomeIncomplete
			return
		}
		if job.ReturnCodeKnown && strings.TrimSpace(record.QCPolicy) != "" {
			result.QC = evaluateBatchQC(result.Status, job.ReturnCode, job.ReturnCodeKnown)
		}
	}
	collectCtx, cancel := context.WithTimeout(ctx, batchCollectionTimeout(opts.cfg))
	defer cancel()
	bundle := collectBatchDeliverables(collectCtx, client, fileSetID, jobID, opts.artifactDir, record.ExpectedFiles)
	if len(record.ExpectNAS) > 0 {
		var nasOutputs []batchNASOutput
		for _, recorded := range record.ExpectNAS {
			item := batchNASOutput{
				Key: planOutputKey(recorded.Name), Name: recorded.Name, Storage: recorded.Storage,
				StorageRoot: recorded.StorageRoot, DeclaredPath: recorded.DeclaredPath, Path: recorded.Path,
				ServerPath: recorded.ServerPath, LocalPath: recorded.LocalPath, LocalMapped: recorded.LocalMapped,
				Role: recorded.Role, Verify: recorded.Verify,
			}
			if resolved, err := resolveRecordedOutput(recorded, record.ExpectNAS, mountList); err == nil {
				item.LocalPath = resolved.LocalPath
				item.LocalMapped = resolved.LocalMapped
			}
			nasOutputs = append(nasOutputs, item)
		}
		mountSet := project.NewMountSet(mountList)
		nasBundle := collectBatchNASDeliverables(nil, mountSet, nasOutputs, jobID)
		bundle = mergeDeliverableBundles(bundle, nasBundle)
	}
	var failureMessages []string
	recordedByName := map[string]runRecordOutput{}
	for _, output := range record.Outputs {
		recordedByName[output.Name] = output
	}
	hashMismatch := false
	hashFirstRead := false
	for index := range bundle.Files {
		entry := &bundle.Files[index]
		if entry.Status != deliverableCollected {
			continue
		}
		recorded, hasRecorded := recordedByName[entry.Name]
		if !hasRecorded || strings.TrimSpace(recorded.SHA256) == "" {
			entry.ObservedSHA256 = entry.SHA256
			entry.HashCheck = "first_read"
			entry.Verification = strings.TrimSpace(entry.Verification + " first-bytes-read")
			hashFirstRead = true
			continue
		}
		original, observed, check, verification, mismatch := compareRecoveredHash(recorded.SHA256, entry.SHA256)
		entry.OriginalSHA256 = original
		entry.ObservedSHA256 = observed
		entry.HashCheck = check
		entry.Verification = verification
		if mismatch {
			entry.Status = deliverableChanged
			entry.SHA256 = original
			entry.Error = fmt.Sprintf("recovered file %s SHA-256 %s does not match recorded original SHA-256 %s; original hash preserved and new bytes are not attributed to the original job", entry.Name, observed, original)
			hashMismatch = true
			bundle.Collected--
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			failureMessages = append(failureMessages, entry.Error)
		} else {
			entry.SHA256 = original
		}
	}
	if hashFirstRead {
		result.Limitations = append(result.Limitations, "original file SHA-256 was not recorded; recovered bytes are marked first-bytes-read, not verified against original evidence")
	}
	result.Deliverables = bundle
	effectiveLog := record.LogFile
	if record.LogNAS != nil {
		effectiveLog = record.LogNAS.Storage + ":" + record.LogNAS.Path
		item := batchNASOutput{
			Key: planOutputKey(record.LogNAS.Name), Name: record.LogNAS.Name, Storage: record.LogNAS.Storage,
			StorageRoot: record.LogNAS.StorageRoot, DeclaredPath: record.LogNAS.DeclaredPath, Path: record.LogNAS.Path,
			ServerPath: record.LogNAS.ServerPath, LocalPath: record.LogNAS.LocalPath, LocalMapped: record.LogNAS.LocalMapped,
		}
		if resolved, err := resolveRecordedOutput(*record.LogNAS, append(append([]runRecordOutput(nil), record.ExpectNAS...), *record.LogNAS), mountList); err == nil {
			item.LocalPath = resolved.LocalPath
			item.LocalMapped = resolved.LocalMapped
		}
		result.LogFile = effectiveLog
		result.Evidence.Log, result.Log = collectBatchNASLogFromOutput(item, nil, project.NewMountSet(mountList), opts.artifactDir, jobID)
	} else if strings.TrimSpace(effectiveLog) != "" {
		if strings.Contains(effectiveLog, ":") {
			result.LogFile = effectiveLog
			var specManifest *project.Manifest
			if manifest, _, err := project.Load(record.Source.ProjectPath); err == nil {
				specManifest = &manifest
			}
			if specManifest != nil {
				result.Evidence.Log, result.Log = collectBatchNASLog(specManifest, project.NewMountSet(mountList), opts.artifactDir, effectiveLog, jobID)
			} else {
				part := newEvidencePart(evidenceMissing)
				part.Source = "batch-nas"
				part.Error = "NAS log requires the original project manifest or recorded log NAS path"
				entry := &deliverableFile{Name: effectiveLog, Required: true, Status: deliverableUnreadable, Source: "batch-nas-log", Error: part.Error, SourceJob: jobID}
				result.Evidence.Log, result.Log = part, entry
			}
		} else {
			result.LogFile = effectiveLog
			result.Evidence.Log, result.Log = collectBatchLog(collectCtx, client, fileSetID, jobID, effectiveLog, opts.artifactDir)
		}
	}
	if result.Log != nil && result.Log.Status == deliverableCollected && result.Log.Path != "" {
		result.LogPath = result.Log.Path
		result.LogSHA256 = result.Log.SHA256
		result.topLogAlreadyDone = true
		if opts.includeOutput && opts.artifactDir != "" {
			if content, readErr := os.ReadFile(filepath.Join(opts.artifactDir, filepath.FromSlash(result.Log.Path))); readErr == nil {
				result.LogText = string(content)
			}
		}
	}
	if result.Log != nil && result.Log.Status == deliverableCollected {
		if strings.TrimSpace(record.LogSHA256) != "" {
			original, observed, check, verification, mismatch := compareRecoveredHash(record.LogSHA256, result.Log.SHA256)
			result.Log.OriginalSHA256 = original
			result.Log.ObservedSHA256 = observed
			result.Log.HashCheck = check
			result.Log.Verification = verification
			result.Log.SHA256 = original
			result.LogSHA256 = original
			result.Evidence.Log.SHA256 = original
			if mismatch {
				result.Log.Status = deliverableChanged
				result.Log.Error = fmt.Sprintf("recovered SAS log SHA-256 %s does not match recorded original SHA-256 %s; original hash preserved", observed, original)
				result.Evidence.Log.Status = evidencePartial
				result.Evidence.Log.Error = result.Log.Error
				hashMismatch = true
				failureMessages = append(failureMessages, result.Log.Error)
			}
		} else {
			result.Log.ObservedSHA256 = result.Log.SHA256
			result.Log.HashCheck = "first_read"
			result.Log.Verification = "first-bytes-read"
			result.Limitations = append(result.Limitations, "original SAS log SHA-256 was not recorded; recovered log is marked first-bytes-read")
		}
	}
	if result.Deliverables.Expected > 0 && !result.Deliverables.complete() && result.ErrorCode == "" {
		result.ErrorCode = "deliverables.incomplete"
		result.Phase = "collect"
		result.Error = fmt.Sprintf("expected SAS files were not all collected: %d of %d", result.Deliverables.Collected, result.Deliverables.Expected)
		failureMessages = append(failureMessages, result.Error)
	}
	if formal && result.LogFile == "" {
		if result.ErrorCode == "" {
			result.ErrorCode = "evidence.incomplete"
			result.Phase = "evidence"
			result.Error = "formal Batch recovery requires preserving an independent SAS log; the run record has no logFile/logNAS"
			failureMessages = append(failureMessages, result.Error)
		} else {
			result.Warnings = append(result.Warnings, "formal Batch recovery also found no recorded independent SAS log")
		}
	} else if result.LogFile != "" && result.Evidence.Log.Status != evidenceComplete && result.ErrorCode == "" {
		result.ErrorCode = "evidence.incomplete"
		result.Phase = "evidence"
		result.Error = fmt.Sprintf("independent SAS log %q was not preserved (evidence %s)", result.LogFile, result.Evidence.Log.Status)
		failureMessages = append(failureMessages, result.Error)
	}
	if hashMismatch {
		result.Warnings = append(result.Warnings, failureMessages...)
		result.ErrorCode = "recover.inconsistent"
		result.Phase = "collect"
		result.Error = strings.Join(failureMessages, "; ")
	}
	switch {
	case result.ErrorCode == "recover.submission_unknown" || result.ErrorCode == "recover.still_running":
	case result.ErrorCode != "" || hashMismatch || result.Deliverables.Status == deliverableIncomplete || result.Evidence.Log.Status != evidenceComplete:
		result.RecoveryStatus = recoverOutcomeIncomplete
		if result.ErrorCode == "" {
			result.ErrorCode = "recover.incomplete"
			result.Phase = "collect"
			result.Error = strings.Join(failureMessages, "; ")
		}
	case result.Status == statusFailed:
		result.RecoveryStatus = recoverOutcomeExecutionFailedEvidenceComplete
		result.ErrorCode = "recover.execution_failed"
		result.Phase = "execute"
		result.Error = "Batch execution failed but recovered evidence is complete"
	case result.Status == statusSucceeded || result.Status == statusWarning || result.Status == "":
		result.RecoveryStatus = recoverOutcomeQuerySucceeded
	default:
		result.RecoveryStatus = recoverOutcomeIncomplete
		if result.ErrorCode == "" {
			result.ErrorCode = "recover.incomplete"
			result.Phase = "collect"
			result.Error = "Batch recovery is incomplete"
		}
	}
}

func (result *recoverResult) ZeroQualityForLegacy(record *runRecord) {
	if strings.TrimSpace(record.QCPolicy) == "" {
		result.QC = qcSummary{Policy: "not_recorded", Status: qcNotRun, Messages: []string{"QC policy was not recorded in this legacy run record; no QC pass/fail was fabricated"}}
		result.Limitations = append(result.Limitations, "run record does not contain the original QC policy; QC gate was not re-evaluated")
	} else {
		result.QC = qcSummary{Policy: record.QCPolicy, Status: qcNotRun}
	}
}

func recoverJobExecution(ctx context.Context, client *viya.Client, record runRecord, opts *recoverOptions, result *recoverResult) {
	jobID := record.IDs.JobID
	requestID := record.IDs.RequestID
	if requestID == "" {
		requestID = record.Source.RequestID
	}
	if jobID == "" {
		if isUncertainSubmission(record.Status) {
			result.Status = statusUnknown
			result.State = record.State
			result.SubmissionStatus = submissionUnknown
			result.RecoveryStatus = recoverOutcomeSubmissionUnknown
			result.ErrorCode = "recover.submission_unknown"
			result.Phase = "submit"
			result.Error = "run record has no Job Execution jobId and submission state is submitting/unknown; recovery did not guess or resubmit"
			return
		}
		result.ErrorCode = "recover.missing_ids"
		result.Phase = "query"
		result.Error = "run record has no Job Execution jobId; the submission result is unknown and recovery did not resubmit"
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	info, err := client.GetJobExecutionJob(ctx, jobID)
	if err != nil {
		result.ErrorCode = "recover.job_unreadable"
		result.Phase = "query"
		result.Error = err.Error()
		result.RecoveryStatus = recoverOutcomeIncomplete
		return
	}
	result.RequestID = requestID
	result.JobID = jobID
	result.State = info.State
	result.Status = classifyJobExecutionState(info.State)
	if !isTerminalJobExecutionState(info.State) {
		result.Status = statusAccepted
		result.SubmissionStatus = submissionAccepted
		result.RecoveryStatus = recoverOutcomeStillRunning
		result.ErrorCode = "recover.still_running"
		result.Phase = "execute"
		result.Error = fmt.Sprintf("Job Execution job %s is still in state %q; in-progress log evidence was not accepted", jobID, info.State)
		result.Evidence = evidenceBundle{
			Log:     evidencePart{Status: evidenceNotRequested, Error: "job is still running; log is not final"},
			Listing: newEvidencePart(evidenceNotRequested),
		}
		return
	}
	result.SubmissionStatus = submissionRemoteTerminated
	logInfo, logErr := getJobExecutionJobLog(ctx, client, jobID)
	if logErr != nil {
		result.Evidence.Log = newEvidencePart(evidenceMissing)
		result.Evidence.Log.Error = logErr.Error()
		result.Warnings = append(result.Warnings, "get log: "+logErr.Error())
	} else if logInfo.Available {
		if contentErr := validateJobExecutionLogContent(logInfo.Content); contentErr != nil {
			result.Evidence.Log = newEvidencePart(evidenceMissing)
			result.Evidence.Log.Error = contentErr.Error()
			result.Warnings = append(result.Warnings, "job log rejected as non-log content: "+contentErr.Error())
		} else {
			status := evidenceComplete
			if strings.TrimSpace(logInfo.Content) == "" {
				status = evidenceEmpty
			}
			result.Evidence.Log = evidenceTextPart(logInfo.Content, status, "job-logLocation")
			if logInfo.UsedBounded {
				result.Evidence.Log.Source = "job-logLocation-bounded"
			}
			result.LogText = logInfo.Content
			result.rawLog = logInfo.Content
			result.logArtifactName = "job-log.txt"
			result.Diagnostics = mergeDiagnostics(nil, parseSASDiagnostics(logInfo.Content, false), false)
		}
	} else {
		result.Evidence.Log = newEvidencePart(evidenceMissing)
		result.Evidence.Log.Error = logInfo.Reason
	}
	policy := record.QCPolicy
	var limitations []string
	if strings.EqualFold(strings.TrimSpace(policy), qcPolicyStrict) || strings.EqualFold(strings.TrimSpace(policy), qcPolicyWarnings) || strings.EqualFold(strings.TrimSpace(policy), qcPolicyErrors) || strings.EqualFold(strings.TrimSpace(policy), qcPolicyOff) {
		result.QC = evaluateQC(strings.ToLower(strings.TrimSpace(policy)), result.Diagnostics, result.Evidence.Log)
	} else {
		result.QC = qcSummary{Policy: "not_recorded", Status: qcNotRun, Messages: []string{"QC policy was not recorded in this legacy run record; no QC pass/fail was fabricated"}}
		limitations = append(limitations, "run record does not contain the original QC policy; QC gate was not re-evaluated")
		result.Limitations = append(result.Limitations, limitations...)
	}
	result.Status = classifyComputeStatus(result.State, result.Diagnostics, result.Evidence.Log)
	if info.Error != nil && info.Error.Message != "" {
		result.Warnings = append(result.Warnings, "job error: "+info.Error.Message)
		if result.Status == statusSucceeded || result.Status == statusWarning {
			result.Status = statusFailed
		}
	}
	if result.Status == statusSucceeded && result.QC.Status == qcFailed {
		result.Status = statusFailed
	}
	if result.Evidence.Log.Status != evidenceComplete {
		result.RecoveryStatus = recoverOutcomeIncomplete
		result.ErrorCode = "evidence.incomplete"
		result.Phase = "evidence"
		result.Error = "recovered Job Execution log evidence is " + result.Evidence.Log.Status + "; recovery is incomplete"
		return
	}
	if result.Status == statusFailed || result.Status == statusCanceled || result.Status == statusTimedOut || result.QC.Status == qcFailed {
		result.RecoveryStatus = recoverOutcomeExecutionFailedEvidenceComplete
		result.ErrorCode = "recover.execution_failed"
		result.Phase = "execute"
		result.Error = fmt.Sprintf("Job Execution job %s finished with status %s (QC %s); evidence is complete", jobID, result.Status, result.QC.Status)
		return
	}
	if result.Status == statusUnknown {
		result.RecoveryStatus = recoverOutcomeIncomplete
		result.ErrorCode = "recover.incomplete"
		result.Phase = "collect"
		result.Error = "Job Execution job state is unknown; recovery is incomplete"
		return
	}
	result.RecoveryStatus = recoverOutcomeQuerySucceeded
}

func recordRecoverArtifactError(result *recoverResult, err error) {
	if err == nil {
		return
	}
	if result.ArtifactError == "" {
		result.ArtifactError = err.Error()
	} else if !strings.Contains(result.ArtifactError, err.Error()) {
		result.ArtifactError += "; " + err.Error()
	}
	result.OK = false
	result.Recovered = false
	if result.ErrorCode == "" {
		result.ErrorCode = "artifact.failed"
		result.Phase = "artifacts"
		result.Error = err.Error()
	} else {
		result.Warnings = append(result.Warnings, "artifact persistence failed: "+err.Error())
	}
}

func persistRecoverTopEvidence(dir string, result *recoverResult) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	if !result.topLogAlreadyDone && result.rawLog != "" && (result.Evidence.Log.Status == evidenceComplete || result.Evidence.Log.Status == evidencePartial) {
		name := result.logArtifactName
		if name == "" {
			name = "log.txt"
		}
		target := filepath.Join(dir, name)
		if err := writeFileExclusive(target, []byte(result.rawLog), 0o600); err != nil {
			recordRecoverArtifactError(result, fmt.Errorf("write %s: %w", name, err))
		} else {
			result.LogPath = name
			result.LogSHA256 = evidenceHash(result.Evidence.Log, result.rawLog)
		}
	}
	if result.rawListing != "" && result.listingName != "" && (result.Evidence.Listing.Status == evidenceComplete || result.Evidence.Listing.Status == evidencePartial) {
		target := filepath.Join(dir, result.listingName)
		if err := writeFileExclusive(target, []byte(result.rawListing), 0o600); err != nil {
			recordRecoverArtifactError(result, fmt.Errorf("write %s: %w", result.listingName, err))
		} else {
			result.ListingPath = result.listingName
			result.ListingSHA256 = evidenceHash(result.Evidence.Listing, result.rawListing)
		}
	}
}

func finalizeRecoverResult(result *recoverResult, includeOutput bool) {
	if result.QC.Policy == "" {
		result.QC = qcSummary{Policy: "not_recorded", Status: qcNotRun}
	}
	if result.QC.Status == "" {
		result.QC.Status = qcNotRun
	}
	if result.Deliverables.Status == "" {
		result.Deliverables = newDeliverableBundle()
	}
	if result.Evidence.Log.Status == "" {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
	if result.RecoveryStatus == "" {
		result.RecoveryStatus = recoverOutcomeIncomplete
	}
	if !includeOutput {
		result.LogText = ""
		result.ListingText = ""
		for index := range result.Tasks {
			result.Tasks[index].Log = ""
			result.Tasks[index].Listing = ""
		}
	}
	if result.ArtifactError != "" {
		result.OK = false
		result.Recovered = false
		result.RecoveryStatus = recoverOutcomeIncomplete
		if result.ErrorCode == "" {
			result.ErrorCode = "artifact.failed"
			result.Phase = "artifacts"
			result.Error = result.ArtifactError
		}
	}
	switch result.RecoveryStatus {
	case recoverOutcomeQuerySucceeded:
		result.OK = result.ErrorCode == "" && result.ArtifactError == ""
		result.Recovered = result.OK
	case recoverOutcomeExecutionFailedEvidenceComplete:
		result.OK = false
		result.Recovered = result.ArtifactError == ""
		if result.ErrorCode == "" {
			result.ErrorCode = "recover.execution_failed"
			result.Phase = "execute"
			result.Error = "execution failed but recovered evidence is complete"
		}
	default:
		result.OK = false
		result.Recovered = false
		if result.ErrorCode == "" {
			result.ErrorCode = "recover.incomplete"
			result.Phase = "collect"
			result.Error = "recovery is incomplete"
		}
	}
	if result.ErrorCode != "" {
		result.OK = false
	}
}

func writeRecoverResultArtifacts(dir string, result *recoverResult) error {
	manifest := map[string]any{
		"schemaVersion":       cliResultSchemaVersion,
		"kind":                "recovery",
		"sourceKind":          result.Kind,
		"runId":               result.RunID,
		"runRecord":           result.RunRecord,
		"backend":             result.Backend,
		"endpoint":            result.Endpoint,
		"environmentVerified": result.EnvironmentVerified,
		"projectVerified":     result.ProjectVerified,
		"recoveryStatus":      result.RecoveryStatus,
		"submissionStatus":    result.SubmissionStatus,
		"status":              result.Status,
		"state":               result.State,
		"jobId":               result.JobID,
		"sessionId":           result.SessionID,
		"fileSetId":           result.FileSetID,
		"requestId":           result.RequestID,
		"evidence":            result.Evidence,
		"deliverables":        result.Deliverables,
		"tasks":               result.Tasks,
		"limitations":         result.Limitations,
		"createdAt":           time.Now().UTC().Format(time.RFC3339),
		"error":               result.Error,
		"errorCode":           result.ErrorCode,
		"phase":               result.Phase,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileExclusive(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return fmt.Errorf("write manifest.json: %w", err)
	}
	content, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileExclusive(filepath.Join(dir, "result.json"), content, 0o600); err != nil {
		return fmt.Errorf("write result.json: %w", err)
	}
	return nil
}

func writeRecoverOutput(ioStreams cliIO, output string, result recoverResult, code int) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if err := writeJSON(ioStreams.stdout, result); err != nil {
			return err
		}
	} else {
		if result.Error != "" {
			fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
		}
		fmt.Fprintf(ioStreams.stdout, "recovery: %s (%s, read-only)\n", firstNonEmpty(result.Kind, "unknown"), result.RunRecord)
		fmt.Fprintf(ioStreams.stdout, "status: %s\n", firstNonEmpty(result.Status, "unknown"))
		if result.RecoveryStatus != "" {
			fmt.Fprintf(ioStreams.stdout, "recovery status: %s\n", result.RecoveryStatus)
		}
		if result.ErrorCode != "" {
			fmt.Fprintf(ioStreams.stdout, "error code: %s\n", result.ErrorCode)
		}
		if result.SessionID != "" {
			fmt.Fprintf(ioStreams.stdout, "session: %s\n", result.SessionID)
		}
		if result.JobID != "" {
			fmt.Fprintf(ioStreams.stdout, "job: %s\n", result.JobID)
		}
		if result.FileSetID != "" {
			fmt.Fprintf(ioStreams.stdout, "file set: %s\n", result.FileSetID)
		}
		if result.ArtifactDir != "" {
			fmt.Fprintf(ioStreams.stdout, "artifacts: %s\n", result.ArtifactDir)
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(ioStreams.stdout, "warning: %s\n", warning)
		}
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
}
