package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
)

type batchOptions struct {
	cfg cliConfig
}

type batchRunResult struct {
	SchemaVersion   int               `json:"schemaVersion"`
	OK              bool              `json:"ok"`
	Accepted        bool              `json:"accepted,omitempty"`
	JobID           string            `json:"jobId,omitempty"`
	Name            string            `json:"name,omitempty"`
	State           string            `json:"state,omitempty"`
	Status          string            `json:"status,omitempty"`
	ReturnCode      int               `json:"returnCode"`
	ReturnCodeKnown bool              `json:"returnCodeKnown"`
	ContextID       string            `json:"contextId,omitempty"`
	ContextName     string            `json:"contextName,omitempty"`
	FileSetID       string            `json:"fileSetId,omitempty"`
	FileSetKept     bool              `json:"fileSetKept,omitempty"`
	Cleanup         string            `json:"cleanup,omitempty"`
	RunID           string            `json:"runId,omitempty"`
	ArtifactDir     string            `json:"artifactDir,omitempty"`
	ArtifactError   string            `json:"artifactError,omitempty"`
	Deliverables    deliverableBundle `json:"deliverables"`
	Program         string            `json:"program,omitempty"`
	Output          []string          `json:"output,omitempty"`
	Errors          []string          `json:"errors,omitempty"`
	QC              qcSummary         `json:"qc"`
	ErrorCode       string            `json:"errorCode,omitempty"`
	Phase           string            `json:"phase,omitempty"`
	Warnings        []string          `json:"warnings,omitempty"`
	Error           string            `json:"error,omitempty"`
}

func newBatchCommand(ioStreams cliIO) *cobra.Command {
	opts := &batchOptions{cfg: cliConfig{Timeout: 5 * time.Minute, PollInterval: 2 * time.Second}}
	cmd := &cobra.Command{
		Use:   "batch",
		Short: "Submit and inspect SAS Viya Batch service jobs",
		Long: `Use SAS Viya Batch when a SAS program should run as an isolated,
Kubernetes-launched process instead of inside an interactive Compute session.

Batch jobs differ from Job Execution jobs: the program must be uploaded to a
batch file set first, the job runs under a Batch context, and STDOUT/STDERR are
read through the Batch API. Batch jobs do not share WORK tables or macros with
each other or with Compute sessions.`,
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.AddCommand(newBatchRunCommand(ioStreams, opts))
	cmd.AddCommand(newBatchSubmitCommand(ioStreams, opts))
	cmd.AddCommand(newBatchCollectCommand(ioStreams, opts))
	cmd.AddCommand(newBatchJobsCommand(ioStreams, opts))
	cmd.AddCommand(newBatchStatusCommand(ioStreams, opts))
	cmd.AddCommand(newBatchOutputCommand(ioStreams, opts))
	cmd.AddCommand(newBatchCancelCommand(ioStreams, opts))
	cmd.AddCommand(newBatchDeleteCommand(ioStreams, opts))
	cmd.AddCommand(newBatchContextsCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFileSetsCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFileSetCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFilesCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFileCommand(ioStreams, opts))
	cmd.AddCommand(newBatchServersCommand(ioStreams, opts))
	cmd.AddCommand(newBatchServerCommand(ioStreams, opts))
	return cmd
}

type batchRunOptions struct {
	code          string
	file          string
	fileSetID     string
	program       string
	name          string
	contextID     string
	contextName   string
	sasOptions    string
	logFile       string
	listFile      string
	outputDir     string
	keepFileSet   bool
	includeOutput bool
	wait          bool
	artifactDir   string
	expectFiles   []string
}

func newBatchRunCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	runOpts := &batchRunOptions{includeOutput: false, wait: true}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Upload, submit, wait, and collect one Batch job",
		Long: `Run one SAS program as a Batch job.

This is the convenience path: it creates a batch file set, uploads the program,
submits a job, waits for completion, and optionally collects STDOUT/STDERR with
--include-output. The job record is kept for audit. The file set is deleted
after the job finishes unless --keep-file-set is set, and is always kept when
--wait=false.`,
		Example: `  viya-cli batch run --file program.sas --context-name "SAS Batch"
  viya-cli batch run --code "proc options; run;" --context-id ctx-id --keep-file-set -o json
  viya-cli batch run --file tlf.sas --artifact-dir ./artifacts/tlf-001 --expect-file output/ae.rtf --include-output -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBatch(cmd.Context(), ioStreams, opts, *runOpts)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&runOpts.code, "code", "", "SAS code to run")
	flags.StringVar(&runOpts.file, "file", "", "Path to a .sas file, or - for stdin")
	flags.StringVar(&runOpts.program, "program", "", "Program file name inside the file set (default: file base name or generated)")
	flags.StringVar(&runOpts.name, "name", "", "Batch job name (default: program name)")
	flags.StringVar(&runOpts.contextID, "context-id", "", "Batch context ID (default: VIYA_BATCH_CONTEXT_ID)")
	flags.StringVar(&runOpts.contextName, "context-name", "", "Batch context name (default: VIYA_BATCH_CONTEXT_NAME)")
	flags.StringVar(&runOpts.sasOptions, "sas-options", "", "SAS options string passed to the batch launcher")
	flags.StringVar(&runOpts.logFile, "log-file", "", "Log file name written by the batch job")
	flags.StringVar(&runOpts.listFile, "list-file", "", "Listing file name written by the batch job")
	flags.StringVar(&runOpts.outputDir, "output-dir", "", "Output directory for batch job files")
	flags.BoolVar(&runOpts.keepFileSet, "keep-file-set", false, "Keep the batch file set after the run")
	flags.BoolVar(&runOpts.includeOutput, "include-output", runOpts.includeOutput, "Collect STDOUT/STDERR after the job completes")
	flags.BoolVar(&runOpts.wait, "wait", runOpts.wait, "Wait for the batch job to reach a terminal state")
	flags.StringVar(&runOpts.artifactDir, "artifact-dir", "", "Create a new run directory for the program, output, expected files, result, and manifest")
	flags.StringArrayVar(&runOpts.expectFiles, "expect-file", nil, "Expected output file name inside the Batch file set (repeatable)")
	flags.DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Batch job polling interval")
	return cmd
}

type batchCollectResult struct {
	SchemaVersion int               `json:"schemaVersion"`
	OK            bool              `json:"ok"`
	JobID         string            `json:"jobId,omitempty"`
	FileSetID     string            `json:"fileSetId"`
	ArtifactDir   string            `json:"artifactDir,omitempty"`
	Deliverables  deliverableBundle `json:"deliverables"`
	ErrorCode     string            `json:"errorCode,omitempty"`
	Phase         string            `json:"phase,omitempty"`
	Error         string            `json:"error,omitempty"`
}

func newBatchCollectCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var fileSetID string
	var jobID string
	var artifactDir string
	var expectFiles []string
	cmd := &cobra.Command{
		Use:   "collect",
		Short: "Collect declared files from an existing Batch file set without resubmitting the job",
		Long: `Download declared output files from an existing Batch file set and verify
their bytes. This is the recovery path after a local timeout, a lost terminal
output, or an interrupted collection: it only reads the file set identified by
--file-set and never creates or resubmits a Batch job.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file-set", fileSetID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := validateExpectedFiles(expectFiles, artifactDir); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if len(expectFiles) == 0 {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, usageErrorf("--expect-file is required for batch collect"))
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
			result := batchCollectResult{
				SchemaVersion: cliResultSchemaVersion,
				JobID:         jobID,
				FileSetID:     fileSetID,
			}
			if artifact != nil {
				result.ArtifactDir = artifact.Dir
			}
			collectCtx, cancelCollect := context.WithTimeout(ctx, batchCollectionTimeout(cfg))
			result.Deliverables = collectBatchDeliverables(collectCtx, client, fileSetID, jobID, result.ArtifactDir, expectFiles)
			cancelCollect()
			result.OK = result.Deliverables.complete()
			if !result.OK {
				result.ErrorCode = "deliverables.incomplete"
				result.Phase = "collect"
				result.Error = fmt.Sprintf("expected SAS files were not all collected: %d of %d", result.Deliverables.Collected, result.Deliverables.Expected)
			}
			if artifact != nil {
				if writeErr := writeBatchCollectArtifacts(artifact.Dir, result); writeErr != nil {
					result.OK = false
					result.ErrorCode = "artifact.failed"
					result.Phase = "artifacts"
					result.Error = strings.TrimSpace(result.Error + "; artifacts: " + writeErr.Error())
				}
			}
			if cfg.Output == "json" {
				if err := writeJSON(ioStreams.stdout, result); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(ioStreams.stdout, "file set: %s\n", result.FileSetID)
				fmt.Fprintf(ioStreams.stdout, "deliverables: %s (%d/%d collected)\n", result.Deliverables.Status, result.Deliverables.Collected, result.Deliverables.Expected)
				if result.Error != "" {
					fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
				}
			}
			if result.OK {
				return nil
			}
			return exitError{code: 5}
		},
	}
	cmd.Flags().StringVar(&fileSetID, "file-set", "", "Existing Batch file set ID")
	cmd.Flags().StringVar(&jobID, "job", "", "Optional Batch job ID that produced the files (recorded, never resubmitted)")
	cmd.Flags().StringVar(&artifactDir, "artifact-dir", "", "New or empty directory for collected files and result.json")
	cmd.Flags().StringArrayVar(&expectFiles, "expect-file", nil, "Expected output file name inside the Batch file set (repeatable)")
	return cmd
}

func writeBatchCollectArtifacts(dir string, result batchCollectResult) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return err
	}
	manifest := map[string]any{
		"schemaVersion": cliResultSchemaVersion,
		"kind":          "batch-collect",
		"createdAt":     time.Now().UTC().Format(time.RFC3339),
		"jobId":         result.JobID,
		"fileSetId":     result.FileSetID,
		"deliverables":  result.Deliverables,
		"error":         result.Error,
		"errorCode":     result.ErrorCode,
		"phase":         result.Phase,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600)
}

func newBatchSubmitCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	runOpts := &batchRunOptions{}
	var fileSetID string
	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Submit a Batch job from an existing file set",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file-set", fileSetID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("program", runOpts.program); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			runOpts.fileSetID = fileSetID
			return submitBatch(cmd.Context(), ioStreams, opts, *runOpts)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&fileSetID, "file-set", "", "Batch file set ID containing the program")
	flags.StringVar(&runOpts.program, "program", "", "Program file name inside the file set")
	flags.StringVar(&runOpts.name, "name", "", "Batch job name (default: program name)")
	flags.StringVar(&runOpts.contextID, "context-id", "", "Batch context ID (default: VIYA_BATCH_CONTEXT_ID)")
	flags.StringVar(&runOpts.contextName, "context-name", "", "Batch context name (default: VIYA_BATCH_CONTEXT_NAME)")
	flags.StringVar(&runOpts.sasOptions, "sas-options", "", "SAS options string passed to the batch launcher")
	flags.StringVar(&runOpts.logFile, "log-file", "", "Log file name written by the batch job")
	flags.StringVar(&runOpts.listFile, "list-file", "", "Listing file name written by the batch job")
	flags.StringVar(&runOpts.outputDir, "output-dir", "", "Output directory for batch job files")
	flags.BoolVar(&runOpts.includeOutput, "include-output", false, "Collect STDOUT/STDERR after the job completes")
	flags.BoolVar(&runOpts.wait, "wait", false, "Wait for the batch job to reach a terminal state")
	flags.DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Batch job polling interval")
	return cmd
}

func runBatch(parent context.Context, ioStreams cliIO, opts *batchOptions, runOpts batchRunOptions) error {
	if err := validateCodeSource(runOpts.code, runOpts.file); err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	if err := validateExpectedFiles(runOpts.expectFiles, runOpts.artifactDir); err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	sasCode, err := readCode(runOpts.code, runOpts.file, ioStreams.stdin)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.read_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	if strings.TrimSpace(sasCode) == "" {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: "SAS code is empty", ErrorCode: "usage.empty_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}

	artifact, err := prepareArtifactDir(runOpts.artifactDir)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "artifact.preflight_failed", Phase: "artifacts", Deliverables: newDeliverableBundle()})
	}
	if artifact != nil {
		defer artifact.Close()
		runOpts.artifactDir = artifact.Dir
	}

	programName := batchProgramName(runOpts)
	jobName := runOpts.name
	if jobName == "" {
		jobName = programName
	}

	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, opts.cfg)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion,
			RunID:         artifactRunID(artifact),
			ArtifactDir:   runOpts.artifactDir,
			Program:       programName,
			Error:         err.Error(),
			ErrorCode:     "auth.failed",
			Phase:         "auth",
			Deliverables:  newDeliverableBundle(),
		})
	}
	defer cancel()

	result := batchRunResult{
		SchemaVersion: cliResultSchemaVersion,
		RunID:         artifactRunID(artifact),
		ArtifactDir:   runOpts.artifactDir,
		Program:       programName,
		Name:          jobName,
		QC:            qcSummary{Policy: "batch-return-code", Status: qcNotRun},
		Deliverables:  newDeliverableBundle(),
	}
	if len(runOpts.expectFiles) > 0 {
		result.Deliverables = deliverableBundle{
			Status:   "pending",
			Expected: len(runOpts.expectFiles),
			Reason:   "expected files are collected only after the job reaches a terminal state",
		}
	}
	contextID, contextName, err := resolveBatchContext(ctx, client, runOpts.contextID, runOpts.contextName)
	if err != nil {
		result.Error = err.Error()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.ContextID = contextID
	result.ContextName = contextName

	fileSet, err := client.CreateBatchFileSet(ctx, contextID)
	if err != nil {
		result.Error = err.Error()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	if strings.TrimSpace(fileSet.ID) == "" {
		result.Error = "Batch service did not return a file set ID; refusing to submit a job"
		result.ErrorCode = "submit.missing_file_set_id"
		result.Phase = "submit"
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.FileSetID = fileSet.ID

	// A batch job needs its file set while it runs. Only delete after the job
	// reaches a verified terminal state; a local timeout or unknown state keeps
	// the file set because the remote job may still be using it.
	cleanupFileSet := func(terminal bool) {
		if runOpts.keepFileSet || !runOpts.wait {
			result.FileSetKept = true
			result.Cleanup = "kept by request"
			return
		}
		if !terminal {
			result.FileSetKept = true
			result.Cleanup = fmt.Sprintf("kept: remote job state %q is not a verified terminal state", result.State)
			result.Warnings = append(result.Warnings, "file set kept because the remote Batch job may still be using it; reclaim it with `viya-cli batch file-set delete --id "+fileSet.ID+"` after confirming the job stopped")
			return
		}
		if result.Deliverables.Expected > 0 && !result.Deliverables.complete() {
			result.FileSetKept = true
			result.Cleanup = "kept: expected files were not all collected"
			result.Warnings = append(result.Warnings, "file set kept because expected output collection is incomplete; reclaim it with `viya-cli batch file-set delete --id "+fileSet.ID+"` after investigating")
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := client.DeleteBatchFileSet(cleanupCtx, fileSet.ID); err != nil {
			result.FileSetKept = true
			result.Cleanup = "delete failed"
			result.Warnings = append(result.Warnings, fmt.Sprintf("delete file set %s: %v", fileSet.ID, err))
			return
		}
		result.Cleanup = "deleted"
	}

	finish := func() error {
		if runOpts.artifactDir != "" {
			dir, artifactErr := writeBatchArtifacts(runOpts.artifactDir, sasCode, result)
			if artifactErr != nil {
				result.ArtifactError = artifactErr.Error()
				result.OK = false
				result.FileSetKept = true
				result.Cleanup = "kept: artifact persistence failed"
				if result.Error == "" {
					result.Error = artifactErr.Error()
				} else {
					result.Error = result.Error + "; artifacts: " + artifactErr.Error()
				}
				result.ErrorCode = "artifact.failed"
				result.Phase = "artifacts"
				return writeBatchResult(ioStreams.stdout, cfg.Output, result)
			}
			result.ArtifactDir = dir
		}
		cleanupFileSet(isTerminalBatchState(result.State))
		if runOpts.artifactDir != "" {
			// Rewrite with the final cleanup decision recorded.
			if _, rewriteErr := writeBatchArtifacts(runOpts.artifactDir, sasCode, result); rewriteErr != nil {
				result.ArtifactError = rewriteErr.Error()
				result.OK = false
				result.ErrorCode = "artifact.failed"
				result.Phase = "artifacts"
				result.Error = strings.TrimSpace(result.Error + "; artifacts: " + rewriteErr.Error())
			}
		}
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}

	if err := client.UploadBatchFile(ctx, fileSet.ID, programName, []byte(sasCode)); err != nil {
		result.Error = err.Error()
		return finish()
	}

	job, err := client.CreateBatchJob(ctx, viya.SubmitBatchJobRequest{
		FileSetID:       fileSet.ID,
		SASProgramName:  programName,
		SASOptions:      runOpts.sasOptions,
		LogFile:         runOpts.logFile,
		ListFile:        runOpts.listFile,
		OutputDir:       runOpts.outputDir,
		WatchOutput:     runOpts.includeOutput,
		Version:         1,
		LauncherOptions: viya.LauncherOptions{BatchContextID: contextID, JobName: jobName},
	})
	if err != nil {
		result.Error = err.Error()
		return finish()
	}
	if strings.TrimSpace(job.ID) == "" {
		result.Error = "Batch service did not return a job ID; this is not a successful submission"
		result.ErrorCode = "submit.missing_job_id"
		result.Phase = "submit"
		return finish()
	}
	result.JobID = job.ID
	result.State = job.State
	if !runOpts.wait {
		result.Accepted = true
		result.Status = statusAccepted
		result.OK = true
		if len(runOpts.expectFiles) > 0 {
			result.Deliverables = deliverableBundle{Status: "pending", Expected: len(runOpts.expectFiles), Reason: "job was accepted but not completed; expected files are collected only after a terminal state"}
			result.OK = false
			result.ErrorCode = "deliverables.incomplete"
			result.Phase = "collect"
			result.Error = "expected files were not collected because the job was not waited"
		}
		return finish()
	}

	finalJob, err := client.WaitBatchJobCompleted(ctx, job.ID, cfg.PollInterval)
	result.State = finalJob.State
	result.ReturnCode = finalJob.ReturnCode
	result.ReturnCodeKnown = finalJob.ReturnCodeKnown
	if err != nil {
		result.Error = err.Error()
		result.Phase = "execute"
		result.ErrorCode = "execute.wait_failed"
		if ctx.Err() == context.DeadlineExceeded {
			result.Status = statusTimedOut
		} else if ctx.Err() != nil {
			result.Status = statusCanceled
		} else {
			result.Status = statusUnknown
		}
		result.OK = false
		return finish()
	}
	if runOpts.includeOutput {
		outputCtx, cancelOutput := context.WithTimeout(context.Background(), 30*time.Second)
		output, outputErr := client.GetBatchJobOutput(outputCtx, job.ID)
		cancelOutput()
		if outputErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("get output: %v", outputErr))
		} else {
			result.Output = output.Output
			result.Errors = output.Errors
		}
	}
	result.Status = classifyBatchStatus(finalJob.State, finalJob.ReturnCode, finalJob.ReturnCodeKnown)
	result.QC = evaluateBatchQC(result.Status, finalJob.ReturnCode, finalJob.ReturnCodeKnown)
	result.OK = result.Status == statusSucceeded
	if !result.OK {
		result.ErrorCode = "execute.failed"
		result.Phase = "execute"
		switch {
		case finalJob.State == "completed" && !finalJob.ReturnCodeKnown:
			result.Error = "batch job completed but did not report returnCode; success cannot be asserted"
			result.ErrorCode = "evidence.incomplete"
			result.Phase = "collect"
		case finalJob.State == "completed":
			result.Error = fmt.Sprintf("batch job completed with non-zero return code %d", finalJob.ReturnCode)
		default:
			result.Error = fmt.Sprintf("batch job finished with state %q", finalJob.State)
		}
	}
	deliverableCtx, cancelDeliverables := batchRecoveryContext(parent, batchCollectionTimeout(cfg))
	result.Deliverables = collectBatchDeliverables(deliverableCtx, client, fileSet.ID, job.ID, runOpts.artifactDir, runOpts.expectFiles)
	cancelDeliverables()
	if result.Deliverables.Expected > 0 && !result.Deliverables.complete() {
		result.OK = false
		result.ErrorCode = "deliverables.incomplete"
		result.Phase = "collect"
		message := fmt.Sprintf("expected SAS files were not all collected: %d of %d", result.Deliverables.Collected, result.Deliverables.Expected)
		if result.Error == "" {
			result.Error = message
		} else {
			result.Error = result.Error + "; " + message
		}
	}
	return finish()
}

func classifyBatchStatus(state string, returnCode int, returnCodeKnown bool) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed":
		if !returnCodeKnown {
			return statusUnknown
		}
		if returnCode != 0 {
			return statusFailed
		}
		return statusSucceeded
	case "failed", "error":
		return statusFailed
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

func evaluateBatchQC(status string, returnCode int, returnCodeKnown bool) qcSummary {
	summary := qcSummary{Policy: "batch-return-code", Status: qcPassed}
	switch status {
	case statusSucceeded:
		return summary
	case statusFailed:
		summary.Status = qcFailed
		if returnCodeKnown {
			summary.Messages = append(summary.Messages, fmt.Sprintf("batch return code is %d", returnCode))
		} else {
			summary.Messages = append(summary.Messages, "batch job reported a failure state")
		}
	default:
		summary.Status = qcIncomplete
		if !returnCodeKnown && strings.EqualFold(strings.TrimSpace(status), statusUnknown) {
			summary.Messages = append(summary.Messages, "batch job did not report a return code; success cannot be inferred from state alone")
		} else {
			summary.Messages = append(summary.Messages, "batch job did not reach a verified successful terminal state")
		}
	}
	return summary
}

func isTerminalBatchState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed", "failed", "error", "canceled", "cancelled":
		return true
	default:
		return false
	}
}

func submitBatch(parent context.Context, ioStreams cliIO, opts *batchOptions, runOpts batchRunOptions) error {
	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, opts.cfg)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{Error: err.Error()})
	}
	defer cancel()

	result := batchRunResult{
		SchemaVersion: cliResultSchemaVersion,
		FileSetID:     runOpts.fileSetID,
		Program:       runOpts.program,
		Name:          runOpts.name,
		QC:            qcSummary{Policy: "batch-return-code", Status: qcNotRun},
		Deliverables:  newDeliverableBundle(),
	}
	contextID, contextName, err := resolveBatchContext(ctx, client, runOpts.contextID, runOpts.contextName)
	if err != nil {
		result.Error = err.Error()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.ContextID = contextID
	result.ContextName = contextName
	if result.Name == "" {
		result.Name = runOpts.program
	}

	job, err := client.CreateBatchJob(ctx, viya.SubmitBatchJobRequest{
		FileSetID:       runOpts.fileSetID,
		SASProgramName:  runOpts.program,
		SASOptions:      runOpts.sasOptions,
		LogFile:         runOpts.logFile,
		ListFile:        runOpts.listFile,
		OutputDir:       runOpts.outputDir,
		WatchOutput:     runOpts.includeOutput,
		Version:         1,
		LauncherOptions: viya.LauncherOptions{BatchContextID: contextID, JobName: result.Name},
	})
	if err != nil {
		result.Error = err.Error()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	if strings.TrimSpace(job.ID) == "" {
		result.Error = "Batch service did not return a job ID; this is not a successful submission"
		result.ErrorCode = "submit.missing_job_id"
		result.Phase = "submit"
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.JobID = job.ID
	result.State = job.State
	if !runOpts.wait {
		result.Accepted = true
		result.Status = statusAccepted
		result.OK = true
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}

	finalJob, err := client.WaitBatchJobCompleted(ctx, job.ID, cfg.PollInterval)
	result.State = finalJob.State
	result.ReturnCode = finalJob.ReturnCode
	result.ReturnCodeKnown = finalJob.ReturnCodeKnown
	if err != nil {
		result.Error = err.Error()
		result.Phase = "execute"
		result.ErrorCode = "execute.wait_failed"
		if ctx.Err() == context.DeadlineExceeded {
			result.Status = statusTimedOut
		} else if ctx.Err() != nil {
			result.Status = statusCanceled
		} else {
			result.Status = statusUnknown
		}
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	if runOpts.includeOutput {
		outputCtx, cancelOutput := context.WithTimeout(context.Background(), 30*time.Second)
		output, outputErr := client.GetBatchJobOutput(outputCtx, job.ID)
		cancelOutput()
		if outputErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("get output: %v", outputErr))
		} else {
			result.Output = output.Output
			result.Errors = output.Errors
		}
	}
	result.Status = classifyBatchStatus(finalJob.State, finalJob.ReturnCode, finalJob.ReturnCodeKnown)
	result.QC = evaluateBatchQC(result.Status, finalJob.ReturnCode, finalJob.ReturnCodeKnown)
	result.OK = result.Status == statusSucceeded
	if !result.OK {
		result.ErrorCode = "execute.failed"
		result.Phase = "execute"
		switch {
		case finalJob.State == "completed" && !finalJob.ReturnCodeKnown:
			result.Error = "batch job completed but did not report returnCode; success cannot be asserted"
			result.ErrorCode = "evidence.incomplete"
			result.Phase = "collect"
		case finalJob.State == "completed":
			result.Error = fmt.Sprintf("batch job completed with non-zero return code %d", finalJob.ReturnCode)
		default:
			result.Error = fmt.Sprintf("batch job finished with state %q", finalJob.State)
		}
	}
	return writeBatchResult(ioStreams.stdout, cfg.Output, result)
}

func batchRecoveryContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := context.WithoutCancel(parent)
	ctx, cancel := context.WithTimeout(base, timeout)
	stop := context.AfterFunc(parent, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func batchCollectionTimeout(cfg cliConfig) time.Duration {
	if cfg.Timeout > 0 {
		return cfg.Timeout
	}
	return 2 * time.Minute
}

func batchProgramName(runOpts batchRunOptions) string {
	if name := strings.TrimSpace(runOpts.program); name != "" {
		return name
	}
	if runOpts.file != "" && runOpts.file != "-" {
		if base := filepath.Base(runOpts.file); base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return fmt.Sprintf("viya-cli-%d.sas", time.Now().Unix())
}

func resolveBatchContext(ctx context.Context, client *viya.Client, contextID string, contextName string) (string, string, error) {
	contextID = firstNonEmpty(contextID, env("VIYA_BATCH_CONTEXT_ID", "SAS_BATCH_CONTEXT_ID"))
	contextName = firstNonEmpty(contextName, env("VIYA_BATCH_CONTEXT_NAME", "SAS_BATCH_CONTEXT_NAME"))
	if contextID != "" {
		return contextID, contextName, nil
	}
	if contextName != "" {
		batchContext, err := client.GetBatchContextByName(ctx, contextName)
		if err != nil {
			return "", "", err
		}
		return batchContext.ID, batchContext.Name, nil
	}

	contexts, err := client.GetBatchContexts(ctx)
	if err != nil {
		return "", "", err
	}
	switch len(contexts.Items) {
	case 0:
		return "", "", fmt.Errorf("no batch contexts were returned; pass --context-id or --context-name")
	case 1:
		return contexts.Items[0].ID, contexts.Items[0].Name, nil
	default:
		names := make([]string, 0, len(contexts.Items))
		for _, item := range contexts.Items {
			names = append(names, item.Name)
		}
		return "", "", fmt.Errorf("multiple batch contexts are available; pass --context-name (one of %s)", strings.Join(names, ", "))
	}
}

func newBatchJobsCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "List Batch jobs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchJobsList(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum jobs to return")
	return cmd
}

func newBatchStatusCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Get Batch job details",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchJobInfo(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Batch job ID")
	return cmd
}

func newBatchOutputCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "output",
		Short: "Read STDOUT/STDERR from a Batch job",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchJobOutput(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Batch job ID")
	return cmd
}

func newBatchCancelCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel a Batch job",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if err := client.CancelBatchJob(ctx, id); err != nil {
					return nil, err
				}
				return fmt.Sprintf("Batch job %s cancelled.", id), nil
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Batch job ID")
	return cmd
}

func newBatchDeleteCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a Batch job record",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if err := client.DeleteBatchJob(ctx, id); err != nil {
					return nil, err
				}
				return fmt.Sprintf("Batch job %s deleted.", id), nil
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Batch job ID")
	return cmd
}

func newBatchContextsCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var name string
	var limit int
	cmd := &cobra.Command{
		Use:   "contexts",
		Short: "List Batch contexts or get one by name",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if name != "" {
					return client.GetBatchContextByName(ctx, name)
				}
				return client.GetBatchContexts(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Batch context name")
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum contexts to return")
	return cmd
}

func newBatchFileSetsCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "file-sets",
		Short: "List Batch file sets",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchFileSetsList(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum file sets to return")
	return cmd
}

func newBatchFileSetCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "file-set",
		Short: "Create or delete a Batch file set",
	}
	cmd.AddCommand(newBatchFileSetCreateCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFileSetDeleteCommand(ioStreams, opts))
	return cmd
}

func newBatchFileSetCreateCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var contextID string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a Batch file set",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("context-id", contextID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.CreateBatchFileSet(ctx, contextID)
			})
		},
	}
	cmd.Flags().StringVar(&contextID, "context-id", "", "Batch context ID")
	return cmd
}

func newBatchFileSetDeleteCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a Batch file set",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if err := client.DeleteBatchFileSet(ctx, id); err != nil {
					return nil, err
				}
				return fmt.Sprintf("Batch file set %s deleted.", id), nil
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Batch file set ID")
	return cmd
}

func newBatchFilesCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var fileSetID string
	var limit int
	cmd := &cobra.Command{
		Use:   "files",
		Short: "List files in a Batch file set",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file-set", fileSetID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchFiles(ctx, fileSetID, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().StringVar(&fileSetID, "file-set", "", "Batch file set ID")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum files to return")
	return cmd
}

func newBatchFileCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "file",
		Short: "Upload, download, or inspect a file in a Batch file set",
	}
	cmd.AddCommand(newBatchFileUploadCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFileDownloadCommand(ioStreams, opts))
	cmd.AddCommand(newBatchFileGetCommand(ioStreams, opts))
	return cmd
}

func newBatchFileUploadCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var fileSetID string
	var name string
	var file string
	cmd := &cobra.Command{
		Use:   "upload",
		Short: "Upload a file into a Batch file set",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file-set", fileSetID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("name", name); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			content, err := readInputFile(file, ioStreams.stdin)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				if err := client.UploadBatchFile(ctx, fileSetID, name, content); err != nil {
					return nil, err
				}
				return fmt.Sprintf("Uploaded %s to batch file set %s.", name, fileSetID), nil
			})
		},
	}
	cmd.Flags().StringVar(&fileSetID, "file-set", "", "Batch file set ID")
	cmd.Flags().StringVar(&name, "name", "", "File name inside the file set")
	cmd.Flags().StringVar(&file, "file", "", "Path to a local file to upload, or - for stdin")
	return cmd
}

func newBatchFileDownloadCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var fileSetID string
	var name string
	var out string
	cmd := &cobra.Command{
		Use:   "download",
		Short: "Download a file from a Batch file set",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file-set", fileSetID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("name", name); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				content, err := client.DownloadBatchFile(ctx, fileSetID, name)
				if err != nil {
					return nil, err
				}
				if out != "" {
					if err := os.WriteFile(out, content, 0o600); err != nil {
						return nil, err
					}
					return fmt.Sprintf("Wrote %s.", out), nil
				}
				return content, nil
			})
		},
	}
	cmd.Flags().StringVar(&fileSetID, "file-set", "", "Batch file set ID")
	cmd.Flags().StringVar(&name, "name", "", "File name inside the file set")
	cmd.Flags().StringVar(&out, "out", "", "Write content to this local path instead of stdout")
	return cmd
}

func newBatchFileGetCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var fileSetID string
	var name string
	cmd := &cobra.Command{
		Use:   "get",
		Short: "Get Batch file metadata",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file-set", fileSetID); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			if err := requireFlag("name", name); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchFileInfo(ctx, fileSetID, name)
			})
		},
	}
	cmd.Flags().StringVar(&fileSetID, "file-set", "", "Batch file set ID")
	cmd.Flags().StringVar(&name, "name", "", "File name inside the file set")
	return cmd
}

func newBatchServersCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "servers",
		Short: "List reusable Batch servers",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchServersList(ctx, viya.ListOptions{Limit: limit})
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum servers to return")
	return cmd
}

func newBatchServerCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Get details for one reusable Batch server",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("id", id); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			return runViyaCommand(ioStreams, opts.cfg, func(ctx context.Context, client *viya.Client) (any, error) {
				return client.GetBatchServerInfo(ctx, id)
			})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "Batch server ID")
	return cmd
}

func writeBatchResult(w io.Writer, output string, result batchRunResult) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		if err := writeJSON(w, result); err != nil {
			return err
		}
	} else if err := writeBatchRunText(w, result); err != nil {
		return err
	}
	if !result.OK {
		code := exitCodeFor(result.Phase)
		switch {
		case result.ErrorCode == "auth.failed":
			code = 3
		case strings.HasPrefix(result.ErrorCode, "artifact."):
			code = 5
		case strings.HasPrefix(result.ErrorCode, "deliverables."):
			code = 5
		case result.ErrorCode == "evidence.incomplete":
			code = 5
		case result.ErrorCode == "usage.invalid_input", result.ErrorCode == "usage.read_input", result.ErrorCode == "usage.empty_input":
			code = 2
		}
		return exitError{code: code}
	}
	return nil
}
