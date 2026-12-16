package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
	"github.com/spf13/cobra"
)

type batchOptions struct {
	cfg cliConfig
}

type batchRunResult struct {
	SchemaVersion       int                `json:"schemaVersion"`
	OK                  bool               `json:"ok"`
	Accepted            bool               `json:"accepted,omitempty"`
	SubmissionStatus    string             `json:"submissionStatus,omitempty"`
	DeliveryKind        string             `json:"deliveryKind,omitempty"`
	FormalDelivery      bool               `json:"formalDelivery,omitempty"`
	SourceVerification  string             `json:"sourceVerification,omitempty"`
	JobID               string             `json:"jobId,omitempty"`
	Name                string             `json:"name,omitempty"`
	State               string             `json:"state,omitempty"`
	Status              string             `json:"status,omitempty"`
	ReturnCode          int                `json:"returnCode"`
	ReturnCodeKnown     bool               `json:"returnCodeKnown"`
	ContextID           string             `json:"contextId,omitempty"`
	ContextName         string             `json:"contextName,omitempty"`
	FileSetID           string             `json:"fileSetId,omitempty"`
	FileSetKept         bool               `json:"fileSetKept,omitempty"`
	Cleanup             string             `json:"cleanup,omitempty"`
	RunID               string             `json:"runId,omitempty"`
	RunRecord           string             `json:"runRecord,omitempty"`
	ArtifactDir         string             `json:"artifactDir,omitempty"`
	ArtifactError       string             `json:"artifactError,omitempty"`
	Deliverables        deliverableBundle  `json:"deliverables"`
	LogFile             string             `json:"logFile,omitempty"`
	RemLogPath          string             `json:"remLogPath,omitempty"`
	Log                 *deliverableFile   `json:"log,omitempty"`
	LogDiscovery        *batchLogDiscovery `json:"logDiscovery,omitempty"`
	Evidence            evidenceBundle     `json:"evidence"`
	Program             string             `json:"program,omitempty"`
	ProgramName         string             `json:"programName,omitempty"`
	Source              *programSourceInfo `json:"source,omitempty"`
	BatchAdapter        string             `json:"batchAdapter,omitempty"`
	BatchRequestVersion int                `json:"batchRequestVersion,omitempty"`
	Output              []string           `json:"output,omitempty"`
	Errors              []string           `json:"errors,omitempty"`
	QC                  qcSummary          `json:"qc"`
	ErrorCode           string             `json:"errorCode,omitempty"`
	Phase               string             `json:"phase,omitempty"`
	Warnings            []string           `json:"warnings,omitempty"`
	Error               string             `json:"error,omitempty"`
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
	remLogPath    string
	listFile      string
	outputDir     string
	keepFileSet   bool
	includeOutput bool
	wait          bool
	artifactDir   string
	expectFiles   []string
	projectFile   string
	mounts        []string
	expectNAS     []string
	logNAS        string
	programStore  string
	programPath   string
	adapter       string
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
	flags.StringVar(&runOpts.remLogPath, "rem-log-path", "", "Batch v2 native SAS log write path in the Batch pod: an absolute /path, or a bare filename relative to the remote output directory (bare names do not promise the log appears in the file set)")
	flags.StringVar(&runOpts.listFile, "list-file", "", "Batch v2 native listing write path in the Batch pod (absolute path or name relative to the remote output directory)")
	flags.StringVar(&runOpts.outputDir, "output-dir", "", "Batch v2 native remote output directory in the Batch pod")
	flags.BoolVar(&runOpts.keepFileSet, "keep-file-set", false, "Keep the batch file set after the run")
	flags.BoolVar(&runOpts.includeOutput, "include-output", runOpts.includeOutput, "Collect STDOUT/STDERR after the job completes")
	flags.BoolVar(&runOpts.wait, "wait", runOpts.wait, "Wait for the batch job to reach a terminal state")
	flags.StringVar(&runOpts.artifactDir, "artifact-dir", "", "Create a new run directory for the program, output, expected files, result, and manifest")
	flags.StringArrayVar(&runOpts.expectFiles, "expect-file", nil, "Expected output file name inside the Batch file set (repeatable)")
	flags.StringArrayVar(&runOpts.expectNAS, "expect-nas", nil, "Expected NAS output as storage:relativePath (repeatable; requires --project and a mapped storage for byte verification)")
	flags.StringVar(&runOpts.logNAS, "log-nas", "", "Removed from new Batch runs; historical records remain recoverable read-only")
	_ = flags.MarkHidden("log-nas")
	flags.StringVar(&runOpts.projectFile, "project", "", "Project manifest used for context defaults, SAS-side path bindings, and NAS/mapped Pod path resolution")
	flags.StringArrayVar(&runOpts.mounts, "mount", nil, "Map a logical storage to a local path (repeatable)")
	flags.StringVar(&runOpts.programStore, "program-storage", "", "Storage name of an existing NAS program (explicit; unsupported by the verified SDK Batch path)")
	flags.StringVar(&runOpts.programPath, "program-path", "", "Relative NAS path of an existing program")
	flags.StringVar(&runOpts.adapter, "batch-adapter", batchAdapterAuto, "Batch request adapter: auto (v1 unless v2 native fields are used), rest-v1, or rest-v2")
	flags.DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Batch job polling interval")
	return cmd
}

type batchCollectResult struct {
	SchemaVersion      int                `json:"schemaVersion"`
	OK                 bool               `json:"ok"`
	SubmissionStatus   string             `json:"submissionStatus,omitempty"`
	DeliveryKind       string             `json:"deliveryKind,omitempty"`
	FormalDelivery     bool               `json:"formalDelivery,omitempty"`
	JobID              string             `json:"jobId,omitempty"`
	FileSetID          string             `json:"fileSetId"`
	SourceVerification string             `json:"sourceVerification,omitempty"`
	RunRecord          string             `json:"runRecord,omitempty"`
	ArtifactDir        string             `json:"artifactDir,omitempty"`
	Deliverables       deliverableBundle  `json:"deliverables"`
	LogFile            string             `json:"logFile,omitempty"`
	Log                *deliverableFile   `json:"log,omitempty"`
	LogDiscovery       *batchLogDiscovery `json:"logDiscovery,omitempty"`
	Evidence           evidenceBundle     `json:"evidence"`
	ErrorCode          string             `json:"errorCode,omitempty"`
	Phase              string             `json:"phase,omitempty"`
	Error              string             `json:"error,omitempty"`
	Warnings           []string           `json:"warnings,omitempty"`
}

func newBatchCollectCommand(ioStreams cliIO, opts *batchOptions) *cobra.Command {
	var fileSetID string
	var jobID string
	var artifactDir string
	var expectFiles []string
	var expectNAS []string
	var projectFile string
	var mountValues []string
	var logFile string
	var logNAS string
	var downloadOnly bool
	cmd := &cobra.Command{
		Use:   "collect",
		Short: "Collect declared files from an existing Batch file set without resubmitting the job",
		Long: `Download declared output files from an existing Batch file set and verify
their bytes. This is the recovery path after a local timeout, a lost terminal
output, or an interrupted collection: it only reads the file set identified by
--file-set and never creates or resubmits a Batch job.

When --job is supplied, the job record is read (never submitted) so the CLI can
verify that the job's fileSetId matches --file-set. STDOUT/STDERR are not the
SAS log: pass --log-file (or let the job record report logFile) to preserve the
independent SAS log from the file set.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			formal := !downloadOnly
			preflight := batchCollectResult{
				SchemaVersion:    cliResultSchemaVersion,
				JobID:            jobID,
				FileSetID:        fileSetID,
				FormalDelivery:   formal,
				DeliveryKind:     "formal-delivery",
				SubmissionStatus: submissionNotSubmitted,
				Evidence:         evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
				Deliverables:     newDeliverableBundle(),
			}
			if downloadOnly {
				preflight.DeliveryKind = "ordinary-download"
			}
			if err := requireFlag("file-set", fileSetID); err != nil {
				preflight.OK = false
				preflight.Error = err.Error()
				preflight.ErrorCode = "usage.invalid_input"
				preflight.Phase = "usage"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			if err := validateExpectedFiles(expectFiles, artifactDir); err != nil {
				preflight.OK = false
				preflight.Error = err.Error()
				preflight.ErrorCode = "usage.invalid_input"
				preflight.Phase = "usage"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			if strings.TrimSpace(logNAS) != "" {
				preflight.OK = false
				preflight.Error = "--log-nas has been removed from batch collect; pass --log-file <name> to select an existing Batch file-set log. Historical run records with NAS log references remain recoverable read-only"
				preflight.ErrorCode = "usage.invalid_input"
				preflight.Phase = "usage"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			if len(expectFiles) == 0 && len(expectNAS) == 0 && strings.TrimSpace(logFile) == "" {
				preflight.OK = false
				preflight.Error = "--expect-file, --expect-nas, or --log-file is required for batch collect"
				preflight.ErrorCode = "usage.invalid_input"
				preflight.Phase = "usage"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			if strings.TrimSpace(logFile) != "" {
				if err := validateDeliverableName(logFile); err != nil || strings.Contains(logFile, ":") {
					preflight.OK = false
					preflight.Error = "--log-file selects an existing file name inside the Batch file set only; Pod/NAS paths and storage:path references are not accepted by collect: " + logFile
					preflight.ErrorCode = "usage.invalid_input"
					preflight.Phase = "usage"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
				if strings.TrimSpace(artifactDir) == "" {
					preflight.OK = false
					preflight.Error = "--log-file requires --artifact-dir to preserve the SAS log"
					preflight.ErrorCode = "usage.invalid_input"
					preflight.Phase = "usage"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
			}
			mounts, err := parseStorageMounts(mountValues)
			if err != nil {
				preflight.OK = false
				preflight.Error = err.Error()
				preflight.ErrorCode = "usage.invalid_input"
				preflight.Phase = "usage"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			var manifest *project.Manifest
			if strings.TrimSpace(projectFile) != "" {
				loaded, issues, loadErr := project.Load(projectFile)
				if loadErr != nil {
					preflight.OK = false
					preflight.Error = loadErr.Error()
					preflight.ErrorCode = "preflight.failed"
					preflight.Phase = "preflight"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
				if project.HasErrors(issues) {
					preflight.OK = false
					preflight.Error = "project manifest is invalid: " + projectIssueSummary(issues)
					preflight.ErrorCode = "preflight.failed"
					preflight.Phase = "preflight"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
				manifest = &loaded
			}
			mountSet := project.NewMountSet(mounts)
			for _, issue := range mountSet.Issues() {
				if issue.Severity == "error" {
					preflight.OK = false
					preflight.Error = issue.Message
					preflight.ErrorCode = "preflight.failed"
					preflight.Phase = "preflight"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
			}
			var nasOutputs []batchNASOutput
			if len(expectNAS) > 0 {
				resolved, _, resolveErr := resolveBatchNASOutputs(manifest, mountSet, "", expectNAS, "")
				if resolveErr != nil {
					preflight.OK = false
					preflight.Error = resolveErr.Error()
					preflight.ErrorCode = "preflight.failed"
					preflight.Phase = "preflight"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
				nasOutputs = resolved
			}
			if err := validateBatchNASPathConflicts(manifest, mountSet, nasOutputs, nil); err != nil {
				preflight.OK = false
				preflight.Error = err.Error()
				preflight.ErrorCode = "preflight.failed"
				preflight.Phase = "preflight"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			if len(expectNAS) > 0 {
				if manifest == nil {
					preflight.OK = false
					preflight.Error = "--expect-nas requires --project so NAS paths resolve through a project manifest"
					preflight.ErrorCode = "preflight.failed"
					preflight.Phase = "preflight"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
				if !downloadOnly && len(mounts) == 0 {
					preflight.OK = false
					preflight.Error = "formal NAS delivery requires a mapped storage; without a local mount only a remote reference can be recorded"
					preflight.ErrorCode = "preflight.failed"
					preflight.Phase = "preflight"
					return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
				}
			}
			artifact, err := prepareArtifactDir(artifactDir)
			if err != nil {
				preflight.OK = false
				preflight.Error = err.Error()
				preflight.ErrorCode = "artifact.preflight_failed"
				preflight.Phase = "artifacts"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, nil, preflight)
			}
			if artifact != nil {
				defer artifact.Close()
				artifactDir = artifact.Dir
			}
			runID := newRunID()
			if artifact != nil {
				runID = artifact.RunID
			}
			recordDir := ""
			if artifact != nil {
				recordDir = artifact.Dir
			}
			recorder, recordErr := newRunRecorder(recordDir, "batch-collect", runID)
			if recordErr != nil {
				preflight.OK = false
				preflight.Error = recordErr.Error()
				preflight.ErrorCode = "record.failed"
				preflight.Phase = "record"
				return writeBatchCollectOutput(ioStreams, opts.cfg.Output, artifact, preflight)
			}
			_ = recorder.Update(func(record *runRecord) {
				record.Backend = "batch"
				record.Phase = "verify"
				record.Source = runSource{Operation: "batch-collect"}
				record.IDs.FileSetID = fileSetID
				record.IDs.JobID = jobID
				record.ExpectedFiles = append([]string(nil), expectFiles...)
				record.ExpectNAS = batchRecordNASOutputs(nasOutputs)
				record.LogFile = logFile
				record.FormalDelivery = formal
				record.QCPolicy = "batch-return-code"
				record.ArtifactDir = artifactDir
			})
			client, ctx, cancel, cfg, err := newConfiguredClientContext(cmd.Context(), opts.cfg)
			if err != nil {
				_ = recorder.Update(func(record *runRecord) {
					record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
					record.Phase = "auth"
					record.ErrorCode = "auth.failed"
					record.Error = err.Error()
				})
				preflight.OK = false
				preflight.Error = err.Error()
				preflight.ErrorCode = "auth.failed"
				preflight.Phase = "auth"
				return writeBatchCollectOutput(ioStreams, cfg.Output, artifact, preflight)
			}
			defer cancel()
			_ = recorder.Update(func(record *runRecord) {
				record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
				record.Environment.Profile = cfg.Profile
				record.Environment.Backend = "batch"
				record.Phase = "verify"
			})
			result := batchCollectResult{
				SchemaVersion:    cliResultSchemaVersion,
				FormalDelivery:   formal,
				DeliveryKind:     "formal-delivery",
				SubmissionStatus: submissionNotSubmitted,
				JobID:            jobID,
				FileSetID:        fileSetID,
				RunRecord:        recorder.Path(),
				Evidence:         evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
			}
			if downloadOnly {
				result.DeliveryKind = "ordinary-download"
			}
			if artifact != nil {
				result.ArtifactDir = artifact.Dir
			}
			collectCtx, cancelCollect := context.WithTimeout(ctx, batchCollectionTimeout(cfg))
			source, sourceErr := verifyBatchJobSource(collectCtx, client, fileSetID, jobID, logFile)
			result.SourceVerification = source.verification
			result.Warnings = append(result.Warnings, source.warnings...)
			result.LogFile = source.logFile
			_ = recorder.Update(func(record *runRecord) { record.LogFile = result.LogFile })
			if sourceErr != nil {
				cancelCollect()
				result.ErrorCode = source.errorCode
				result.Phase = "verify"
				result.Error = sourceErr.Error()
				_ = recorder.Update(func(record *runRecord) {
					record.Phase = result.Phase
					record.ErrorCode = result.ErrorCode
					record.Error = result.Error
				})
				return writeBatchCollectOutput(ioStreams, cfg.Output, artifact, result)
			}
			if formal && !strings.HasPrefix(result.SourceVerification, "verified:") {
				cancelCollect()
				result.OK = false
				result.ErrorCode = "batch.source_unverified"
				result.Phase = "verify"
				result.Error = "formal Batch delivery requires a verified job-to-file-set association: " + result.SourceVerification + "; pass --job with the original Batch job ID or use --download-only for an ordinary download"
				_ = recorder.Update(func(record *runRecord) {
					record.Phase = result.Phase
					record.ErrorCode = result.ErrorCode
					record.Error = result.Error
				})
				return writeBatchCollectOutput(ioStreams, cfg.Output, artifact, result)
			}
			result.Deliverables = collectBatchDeliverables(collectCtx, client, fileSetID, jobID, result.ArtifactDir, expectFiles)
			if len(expectNAS) > 0 {
				nasBundle := collectBatchNASDeliverables(manifest, mountSet, nasOutputs, jobID)
				result.Deliverables = mergeDeliverableBundles(result.Deliverables, nasBundle)
			}
			effectiveLog := firstNonEmpty(result.LogFile, logFile)
			if strings.TrimSpace(effectiveLog) != "" {
				result.LogFile = effectiveLog
				if isPodAbsolutePath(effectiveLog) {
					result.Evidence.Log, result.Log = collectMappedPodLog(effectiveLog, manifest, mountSet, result.ArtifactDir, jobID)
					result.LogDiscovery = &batchLogDiscovery{Status: "selected", Source: "job-logFile", Path: effectiveLog}
					if result.Evidence.Log.Status == evidenceReference {
						result.LogDiscovery.Status = "reference_only"
						result.LogDiscovery.Channel = "reference-only"
						result.LogDiscovery.Error = result.Evidence.Log.Error
					} else {
						result.LogDiscovery.Channel = "mapped-local"
						result.LogDiscovery.ByteVerified = result.Evidence.Log.Status == evidenceComplete
					}
				} else if strings.Contains(effectiveLog, ":") {
					result.Evidence.Log = newEvidencePart(evidenceReference)
					result.Evidence.Log.Source = "legacy-nas-reference"
					result.Evidence.Log.Error = "legacy storage:path log references are not collected by new batch collect; recover historical run records read-only with `viya-cli recover`"
					result.Log = &deliverableFile{Name: effectiveLog, Required: true, Status: deliverableReference, Source: "legacy-nas-reference", Verification: "reference-only", Error: result.Evidence.Log.Error, SourceJob: jobID}
					result.LogDiscovery = &batchLogDiscovery{Status: "reference_only", Source: "legacy-nas-reference", Path: effectiveLog, Channel: "reference-only", Error: result.Evidence.Log.Error}
					result.Warnings = append(result.Warnings, result.Evidence.Log.Error)
				} else {
					result.Evidence.Log, result.Log = collectBatchLog(collectCtx, client, fileSetID, jobID, effectiveLog, result.ArtifactDir)
					result.LogDiscovery = &batchLogDiscovery{Status: "selected", Source: "explicit-log-file", Path: effectiveLog, Channel: "batch-file-set", ByteVerified: result.Evidence.Log.Status == evidenceComplete}
					if result.Log != nil && result.Log.Status != deliverableCollected {
						result.LogDiscovery.Status = "missing"
						result.LogDiscovery.Error = firstNonEmpty(result.Log.Error, result.Evidence.Log.Error)
						result.Warnings = append(result.Warnings, "independent SAS log was not preserved from the Batch file set: "+result.Log.Error)
					}
				}
			}
			cancelCollect()
			deliverablesOK := result.Deliverables.complete() || (result.Deliverables.Expected == 0 && result.Deliverables.Status == deliverableNotRequested)
			logPresent := strings.TrimSpace(effectiveLog) != ""
			logOK := !formal || (logPresent && result.Evidence.Log.Status == evidenceComplete)
			if !deliverablesOK {
				result.OK = false
				result.ErrorCode = "deliverables.incomplete"
				result.Phase = "collect"
				result.Error = fmt.Sprintf("expected SAS files were not all collected: %d of %d", result.Deliverables.Collected, result.Deliverables.Expected)
			} else if formal && !logPresent {
				result.OK = false
				result.ErrorCode = "evidence.incomplete"
				result.Phase = "evidence"
				result.Error = "formal Batch delivery requires preserving a byte-verified independent SAS log (--log-file selecting an existing file-set log, or a job record logFile with a mapped/verified channel); STDOUT/STDERR are not a substitute"
			} else if !logOK {
				result.OK = false
				result.ErrorCode = "evidence.incomplete"
				result.Phase = "evidence"
				result.Error = fmt.Sprintf("independent SAS log %q was not preserved (evidence %s)", result.LogFile, result.Evidence.Log.Status)
			} else {
				result.OK = downloadOnly || deliverablesOK && logOK
			}
			_ = recorder.Update(func(record *runRecord) {
				record.Phase = result.Phase
				record.ErrorCode = result.ErrorCode
				record.Error = result.Error
				record.Warnings = result.Warnings
				record.LogFile = result.LogFile
				record.Outputs = batchRecordOutputs(result.Deliverables)
				record.State = result.Evidence.Log.Status
				record.LogSHA256 = result.Evidence.Log.SHA256
				record.QCPolicy = "batch-return-code"
			})
			return writeBatchCollectOutput(ioStreams, cfg.Output, artifact, result)
		},
	}
	cmd.Flags().StringVar(&fileSetID, "file-set", "", "Existing Batch file set ID")
	cmd.Flags().StringVar(&jobID, "job", "", "Batch job ID that produced the files (required for formal delivery; used to verify fileSetId, never resubmitted)")
	cmd.Flags().StringVar(&artifactDir, "artifact-dir", "", "New or empty directory for collected files and result.json")
	cmd.Flags().StringArrayVar(&expectFiles, "expect-file", nil, "Expected output file name inside the Batch file set (repeatable)")
	cmd.Flags().StringVar(&logFile, "log-file", "", "Existing SAS log file name inside the Batch file set to preserve as log.txt (selection only; never writes or submits)")
	cmd.Flags().StringArrayVar(&expectNAS, "expect-nas", nil, "Expected NAS output as storage:relativePath (repeatable; requires --project)")
	cmd.Flags().StringVar(&logNAS, "log-nas", "", "Removed from batch collect; historical records remain recoverable with recover")
	_ = cmd.Flags().MarkHidden("log-nas")
	cmd.Flags().StringVar(&projectFile, "project", "", "Project manifest used for NAS path resolution")
	cmd.Flags().StringArrayVar(&mountValues, "mount", nil, "Map a logical storage to a local path (repeatable)")
	cmd.Flags().BoolVar(&downloadOnly, "download-only", false, "Ordinary download: do not require a verified job association or independent SAS log")
	return cmd
}

func writeBatchCollectOutput(ioStreams cliIO, output string, artifact *artifactSession, result batchCollectResult) error {
	if result.SubmissionStatus == "" {
		result.SubmissionStatus = submissionNotSubmitted
	}
	if result.Deliverables.Status == "" {
		result.Deliverables = newDeliverableBundle()
	}
	if result.Evidence.Log.Status == "" {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
	if artifact != nil {
		if writeErr := writeBatchCollectArtifacts(artifact.Dir, result); writeErr != nil {
			result.OK = false
			result.ErrorCode = "artifact.failed"
			result.Phase = "artifacts"
			result.Error = strings.TrimSpace(result.Error + "; artifacts: " + writeErr.Error())
		}
	}
	if output == "json" {
		if err := writeJSON(ioStreams.stdout, result); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(ioStreams.stdout, "file set: %s\n", result.FileSetID)
		if result.SourceVerification != "" {
			fmt.Fprintf(ioStreams.stdout, "source: %s\n", result.SourceVerification)
		}
		fmt.Fprintf(ioStreams.stdout, "deliverables: %s (%d/%d collected)\n", result.Deliverables.Status, result.Deliverables.Collected, result.Deliverables.Expected)
		if result.LogFile != "" {
			fmt.Fprintf(ioStreams.stdout, "log: %s (%s)\n", result.LogFile, result.Evidence.Log.Status)
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(ioStreams.stdout, "warning: %s\n", warning)
		}
		if result.Error != "" {
			fmt.Fprintf(ioStreams.stdout, "error: %s\n", result.Error)
		}
	}
	if result.OK {
		return nil
	}
	code := 5
	switch {
	case strings.HasPrefix(result.ErrorCode, "usage"), strings.HasPrefix(result.ErrorCode, "preflight"):
		code = 2
	case result.ErrorCode == "batch.file_set_mismatch", result.ErrorCode == "batch.source_unverified":
		code = 2
	case result.ErrorCode == "auth.failed":
		code = 3
	case strings.HasPrefix(result.ErrorCode, "artifact."):
		code = 5
	}
	return exitError{code: code}
}

type batchJobSource struct {
	logFile      string
	verification string
	warnings     []string
	errorCode    string
}

// verifyBatchJobSource reads the remote Batch job record to verify that the
// supplied job belongs to the selected file set and to discover its SAS log
// file. It never submits or deletes a job.
func verifyBatchJobSource(ctx context.Context, client *viya.Client, fileSetID, jobID, explicitLogFile string) (batchJobSource, error) {
	source := batchJobSource{logFile: strings.TrimSpace(explicitLogFile)}
	if strings.TrimSpace(jobID) == "" {
		source.verification = "not_checked: no --job supplied"
		if source.logFile == "" {
			source.warnings = append(source.warnings, "no --job was supplied; the job-to-file-set association is unverified and no SAS log file was discovered from the job record")
		}
		return source, nil
	}
	job, err := client.GetBatchJobInfo(ctx, jobID)
	if err != nil {
		source.verification = "unverified: job record could not be read"
		source.warnings = append(source.warnings, "could not verify the job-to-file-set association: "+err.Error())
		return source, nil
	}
	switch {
	case strings.TrimSpace(job.FileSetID) == "":
		source.verification = "unverified: job record has no fileSetId"
		source.warnings = append(source.warnings, "Batch job "+jobID+" did not report fileSetId; its association with file set "+fileSetID+" is unverified")
	case job.FileSetID != fileSetID:
		source.verification = "mismatch"
		source.errorCode = "batch.file_set_mismatch"
		return source, fmt.Errorf("Batch job %s belongs to file set %s, not the selected file set %s; refusing to collect files or claim the source", jobID, job.FileSetID, fileSetID)
	default:
		source.verification = "verified: job fileSetId matches"
	}
	if source.logFile == "" {
		source.logFile = strings.TrimSpace(job.LogFile)
	}
	if source.logFile == "" {
		source.warnings = append(source.warnings, "the Batch job record has no logFile; pass --log-file to preserve an independent SAS log from the file set")
	}
	return source, nil
}

func batchCollectedLogText(entry *deliverableFile, artifactDir string) string {
	if entry == nil || strings.TrimSpace(entry.Path) == "" || strings.TrimSpace(artifactDir) == "" {
		return ""
	}
	target, err := resolveWithinRoot(artifactDir, filepath.FromSlash(entry.Path))
	if err != nil {
		return ""
	}
	content, err := readLocalOutputBytes(target, maxBatchDeliverableBytes)
	if err != nil {
		return ""
	}
	return string(content)
}

// collectBatchLog downloads the independent SAS log from the file set (not
// STDOUT/STDERR) into log.txt and records its hash and evidence status.
func collectBatchLog(ctx context.Context, client *viya.Client, fileSetID, jobID, logFile, artifactDir string) (evidencePart, *deliverableFile) {
	part := newEvidencePart(evidenceMissing)
	part.Source = "batch-file-set"
	entry := &deliverableFile{Name: logFile, Required: true, SourceJob: jobID, Source: "batch-file-set-log"}
	if err := validateDeliverableName(logFile); err != nil {
		part.Error = err.Error()
		entry.Status = deliverableUnreadable
		entry.Error = err.Error()
		return part, entry
	}
	if strings.TrimSpace(artifactDir) == "" {
		part.Status = evidenceNotRequested
		part.Error = "no --artifact-dir was provided; the SAS log cannot be preserved"
		entry.Status = deliverableUnsupported
		entry.Error = part.Error
		return part, entry
	}
	target, err := resolveWithinRoot(artifactDir, "log.txt")
	if err != nil {
		part.Error = err.Error()
		entry.Status = deliverableUnreadable
		entry.Error = err.Error()
		return part, entry
	}
	if _, statErr := os.Stat(target); statErr == nil {
		part.Error = "refusing to overwrite existing log.txt"
		entry.Status = deliverableUnreadable
		entry.Error = part.Error
		return part, entry
	} else if !os.IsNotExist(statErr) {
		part.Error = statErr.Error()
		entry.Status = deliverableUnreadable
		entry.Error = statErr.Error()
		return part, entry
	}
	temp, err := os.CreateTemp(filepath.Dir(target), ".batch-log-*")
	if err != nil {
		part.Error = err.Error()
		entry.Status = deliverableUnreadable
		entry.Error = err.Error()
		return part, entry
	}
	sink := &deliverableSink{file: temp, hasher: sha256.New()}
	download, downloadErr := client.DownloadBatchFileToLimited(ctx, fileSetID, logFile, sink, maxBatchDeliverableBytes)
	closeErr := temp.Close()
	if downloadErr == nil {
		downloadErr = closeErr
	}
	if downloadErr == nil {
		trimmed := bytes.TrimSpace(sink.prefix)
		lower := strings.ToLower(string(trimmed))
		if strings.Contains(strings.ToLower(download.ContentType), "text/html") || strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
			downloadErr = fmt.Errorf("downloaded SAS log is an HTML page, not a SAS log")
		} else if sink.size == 0 {
			part.Status = evidenceEmpty
			downloadErr = fmt.Errorf("downloaded SAS log is empty")
		}
	}
	if downloadErr == nil {
		downloadErr = os.Rename(temp.Name(), target)
	}
	if downloadErr != nil {
		_ = os.Remove(temp.Name())
		if part.Status == "" || part.Status == evidenceMissing {
			if viya.IsNotFound(downloadErr) {
				part.Status = evidenceMissing
				part.Error = "log file is not present in the Batch file set: " + logFile
				entry.Status = deliverableMissing
			} else {
				part.Status = evidencePartial
				part.Error = downloadErr.Error()
				entry.Status = deliverableUnreadable
			}
		} else {
			part.Status = evidenceEmpty
			part.Error = downloadErr.Error()
			entry.Status = deliverableUnreadable
		}
		entry.Error = part.Error
		return part, entry
	}
	relative, _ := filepath.Rel(artifactDir, target)
	entry.Status = deliverableCollected
	entry.Path = filepath.ToSlash(relative)
	entry.Size = int(sink.size)
	entry.SHA256 = hex.EncodeToString(sink.hasher.Sum(nil))
	part.Status = evidenceComplete
	part.Bytes = int(sink.size)
	part.SHA256 = entry.SHA256
	return part, entry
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
		"schemaVersion":      cliResultSchemaVersion,
		"kind":               "batch-collect",
		"createdAt":          time.Now().UTC().Format(time.RFC3339),
		"jobId":              result.JobID,
		"runRecord":          result.RunRecord,
		"submissionStatus":   result.SubmissionStatus,
		"formalDelivery":     result.FormalDelivery,
		"deliveryKind":       result.DeliveryKind,
		"fileSetId":          result.FileSetID,
		"sourceVerification": result.SourceVerification,
		"deliverables":       result.Deliverables,
		"logFile":            result.LogFile,
		"logDiscovery":       result.LogDiscovery,
		"log":                result.Log,
		"evidence":           result.Evidence,
		"warnings":           result.Warnings,
		"error":              result.Error,
		"errorCode":          result.ErrorCode,
		"phase":              result.Phase,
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
	flags.StringVar(&runOpts.remLogPath, "rem-log-path", "", "Batch v2 native SAS log write path in the Batch pod: absolute /path or bare filename relative to the remote output directory")
	flags.StringVar(&runOpts.listFile, "list-file", "", "Batch v2 native listing write path in the Batch pod (absolute path or name relative to the remote output directory)")
	flags.StringVar(&runOpts.outputDir, "output-dir", "", "Batch v2 native remote output directory in the Batch pod")
	flags.StringVar(&runOpts.adapter, "batch-adapter", batchAdapterAuto, "Batch request adapter: auto (v1 unless v2 native fields are used), rest-v1, or rest-v2")
	flags.BoolVar(&runOpts.includeOutput, "include-output", false, "Collect STDOUT/STDERR after the job completes")
	flags.BoolVar(&runOpts.wait, "wait", false, "Wait for the batch job to reach a terminal state")
	flags.DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Batch job polling interval")
	return cmd
}

func runBatch(parent context.Context, ioStreams cliIO, opts *batchOptions, runOpts batchRunOptions) error {
	if strings.TrimSpace(runOpts.logNAS) != "" {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, Deliverables: newDeliverableBundle(),
			Error:     "--log-nas has been removed from new Batch runs; use --rem-log-path for a Batch-native write path, and historical run records with NAS log references remain recoverable read-only",
			ErrorCode: "usage.invalid_input", Phase: "usage",
		})
	}
	if _, err := validateBatchRequestOptions(runOpts.adapter, runOpts.remLogPath, runOpts.listFile, runOpts.outputDir); err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, Deliverables: newDeliverableBundle(),
			Error: err.Error(), ErrorCode: "preflight.failed", Phase: "preflight",
		})
	}
	if err := validateCodeSource(runOpts.code, runOpts.file); err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	if err := validateExpectedFiles(runOpts.expectFiles, runOpts.artifactDir); err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	if strings.TrimSpace(runOpts.programStore) != "" || strings.TrimSpace(runOpts.programPath) != "" {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, Deliverables: newDeliverableBundle(),
			Error:     "starting a Batch program from a NAS path is not supported by the verified SDK Batch request; upload it with --file/--code or keep the program in the file set",
			ErrorCode: "preflight.failed", Phase: "preflight",
		})
	}
	mounts, err := parseStorageMounts(runOpts.mounts)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	mountSet := project.NewMountSet(mounts)
	for _, issue := range mountSet.Issues() {
		if issue.Severity == "error" {
			return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
				SchemaVersion: cliResultSchemaVersion, Deliverables: newDeliverableBundle(),
				Error: issue.Message, ErrorCode: "preflight.failed", Phase: "preflight",
			})
		}
	}
	var manifest *project.Manifest
	if strings.TrimSpace(runOpts.projectFile) != "" {
		loaded, issues, loadErr := project.Load(runOpts.projectFile)
		if loadErr != nil {
			return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: loadErr.Error(), ErrorCode: "preflight.failed", Phase: "preflight", Deliverables: newDeliverableBundle()})
		}
		if project.HasErrors(issues) {
			return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: "project manifest is invalid: " + projectIssueSummary(issues), ErrorCode: "preflight.failed", Phase: "preflight", Deliverables: newDeliverableBundle()})
		}
		manifest = &loaded
		if runOpts.contextID == "" && runOpts.contextName == "" {
			runOpts.contextID = loaded.Runs.Batch.ContextID
			runOpts.contextName = loaded.Runs.Batch.ContextName
		}
	}
	if len(runOpts.expectNAS) > 0 {
		if manifest == nil {
			return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: "--expect-nas requires --project so NAS paths resolve through a project manifest", ErrorCode: "preflight.failed", Phase: "preflight", Deliverables: newDeliverableBundle()})
		}
		if len(mounts) == 0 {
			return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: "formal NAS Batch delivery requires a mapped storage; without a local mount only remote references are possible", ErrorCode: "preflight.failed", Phase: "preflight", Deliverables: newDeliverableBundle()})
		}
	}
	rawCode, err := readCode(runOpts.code, runOpts.file, ioStreams.stdin)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.read_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	if strings.TrimSpace(rawCode) == "" {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: "SAS code is empty", ErrorCode: "usage.empty_input", Phase: "usage", Deliverables: newDeliverableBundle()})
	}
	programName := batchProgramName(runOpts)
	programSource, sourceErr := newProgramSource(runOpts.code, runOpts.file, rawCode, rawCode, manifest, mountSet)
	if sourceErr != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: sourceErr.Error(), ErrorCode: "preflight.failed", Phase: "preflight", Deliverables: newDeliverableBundle()})
	}
	setProgramActualPodRead(&programSource, "batch-file-set-program", programName)

	artifact, err := prepareArtifactDir(runOpts.artifactDir)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "artifact.preflight_failed", Phase: "artifacts", Deliverables: newDeliverableBundle()})
	}
	if artifact != nil {
		defer artifact.Close()
		runOpts.artifactDir = artifact.Dir
	}

	jobName := runOpts.name
	if jobName == "" {
		jobName = programName
	}
	runID := newRunID()
	if artifact != nil {
		runID = artifact.RunID
	}
	nasOutputs, _, err := resolveBatchNASOutputs(manifest, mountSet, runID, runOpts.expectNAS, "")
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, RunID: runID, Deliverables: newDeliverableBundle(),
			Error: err.Error(), ErrorCode: "preflight.failed", Phase: "preflight",
		})
	}
	var remLogConflictOutput *batchNASOutput
	if strings.TrimSpace(runOpts.remLogPath) != "" && isPodAbsolutePath(runOpts.remLogPath) && manifest != nil {
		resolution := manifest.ResolvePodPath(strings.TrimSpace(runOpts.remLogPath), mountSet)
		switch resolution.Status {
		case "conflict":
			return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
				SchemaVersion: cliResultSchemaVersion, RunID: runID, Deliverables: newDeliverableBundle(),
				Error: resolution.Error, ErrorCode: "preflight.failed", Phase: "preflight",
			})
		case "mapped", "unmapped":
			if resolution.Storage != "" && resolution.ServerPath != "" {
				remLogConflictOutput = &batchNASOutput{
					Key: "LOG", Name: resolution.RelativePath, Storage: resolution.Storage,
					StorageRoot:  manifestStorageRoot(*manifest, resolution.Storage),
					DeclaredPath: resolution.RelativePath, Path: resolution.RelativePath,
					ServerPath: resolution.ServerPath, LocalPath: resolution.LocalPath,
					LocalMapped: resolution.Mapped, Role: "log", Verify: "bytes",
				}
			}
		}
	}
	if err := validateBatchNASPathConflicts(manifest, mountSet, nasOutputs, remLogConflictOutput); err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, RunID: runID, Deliverables: newDeliverableBundle(),
			Error: err.Error(), ErrorCode: "preflight.failed", Phase: "preflight",
		})
	}
	preamble, err := buildBatchProgramPreamble(manifest, mountSet, runID, nasOutputs, nil, programSource)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, RunID: runID, Deliverables: newDeliverableBundle(),
			Error: err.Error(), ErrorCode: "preflight.failed", Phase: "preflight",
		})
	}
	batchPrepOutputs := map[string]planResolvedOutput{}
	for _, output := range nasOutputs {
		batchPrepOutputs[output.Name] = planResolvedOutput{
			TaskID: "batch", Name: output.Name, Storage: output.Storage,
			StorageRoot: output.StorageRoot, ServerPath: output.ServerPath,
			Allocation: plan.AllocationRun,
		}
	}
	dirPrepCode, dirPrepErr := buildRunDirectoryPrepareSAS("batch", batchPrepOutputs)
	if dirPrepErr != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, RunID: runID, Deliverables: newDeliverableBundle(),
			Error: dirPrepErr.Error(), ErrorCode: "preflight.failed", Phase: "preflight",
		})
	}
	sasCode := rawCode
	switch {
	case preamble != "" && dirPrepCode != "":
		sasCode = preamble + "\n" + dirPrepCode + "\n" + rawCode
	case preamble != "":
		sasCode = preamble + "\n" + rawCode
	case dirPrepCode != "":
		sasCode = dirPrepCode + "\n" + rawCode
	}
	programSource.SubmittedCodeSHA256 = sha256Hex(sasCode)
	formal := len(runOpts.expectFiles) > 0 || len(nasOutputs) > 0
	deliveryKind := "debug-run"
	if formal {
		deliveryKind = "formal-delivery"
	}
	recordDir := runOpts.artifactDir
	recorder, recordErr := newRunRecorder(recordDir, "batch-run", runID)
	if recordErr != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion,
			RunID:         runID,
			ArtifactDir:   runOpts.artifactDir,
			Program:       programName,
			Error:         recordErr.Error(),
			ErrorCode:     "record.failed",
			Phase:         "record",
			Deliverables:  newDeliverableBundle(),
		})
	}
	result := batchRunResult{
		SchemaVersion:    cliResultSchemaVersion,
		RunID:            runID,
		RunRecord:        recorder.Path(),
		ArtifactDir:      runOpts.artifactDir,
		Program:          programName,
		ProgramName:      programName,
		RemLogPath:       runOpts.remLogPath,
		Source:           &programSource,
		Name:             jobName,
		FormalDelivery:   formal,
		DeliveryKind:     deliveryKind,
		SubmissionStatus: submissionNotSubmitted,
		QC:               qcSummary{Policy: "batch-return-code", Status: qcNotRun},
		Deliverables:     newDeliverableBundle(),
		Evidence:         evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
	}
	expectedTotal := len(runOpts.expectFiles) + len(nasOutputs)
	if expectedTotal > 0 {
		result.Deliverables = deliverableBundle{
			Status:   "pending",
			Expected: expectedTotal,
			Reason:   "expected files are collected only after the job reaches a terminal state",
		}
	}
	_ = recorder.Update(func(record *runRecord) {
		record.Backend = "batch"
		record.Phase = "auth"
		record.Source = runSource{
			Operation:     "batch-run",
			ProgramFile:   runOpts.file,
			ProgramServer: programSource.DerivedPodPath,
			CodeSHA256:    sha256Hex(sasCode),
			ProgramSHA256: sha256Hex(sasCode),
			ProjectPath:   manifestPath(manifest),
			ProjectSHA256: projectContentSHA(manifest),
			ProgramSource: programSourceRecordFields(programSource),
		}
		record.ExpectedFiles = append([]string(nil), runOpts.expectFiles...)
		record.ExpectNAS = batchRecordNASOutputs(nasOutputs)
		record.FormalDelivery = formal
		record.ArtifactDir = runOpts.artifactDir
	})
	setFailure := func(code, phase, message string) {
		result.OK = false
		if result.ErrorCode == "" {
			result.ErrorCode = code
			result.Phase = phase
			result.Error = message
		} else {
			result.Warnings = append(result.Warnings, message)
		}
	}
	var createdFileSetID string
	var client *viya.Client
	var cfg cliConfig
	cleanupFileSet := func(terminal bool) {
		if createdFileSetID == "" {
			return
		}
		if runOpts.keepFileSet || !runOpts.wait {
			result.FileSetKept = true
			result.Cleanup = "kept by request"
			return
		}
		if !terminal {
			result.FileSetKept = true
			result.Cleanup = fmt.Sprintf("kept: remote job state %q is not a verified terminal state", result.State)
			result.Warnings = append(result.Warnings, "file set kept because the remote Batch job may still be using it; reclaim it with `viya-cli batch file-set delete --id "+createdFileSetID+"` after confirming the job stopped")
			return
		}
		if formal && !strings.HasPrefix(result.SourceVerification, "verified:") {
			result.FileSetKept = true
			result.Cleanup = "kept: formal delivery source association is unverified"
			result.Warnings = append(result.Warnings, "file set kept because the job-to-file-set association was not verified; reclaim it with `viya-cli batch file-set delete --id "+createdFileSetID+"` after investigating")
			return
		}
		if result.Deliverables.Expected > 0 && !result.Deliverables.complete() {
			result.FileSetKept = true
			result.Cleanup = "kept: expected files were not all collected"
			result.Warnings = append(result.Warnings, "file set kept because expected output collection is incomplete; reclaim it with `viya-cli batch file-set delete --id "+createdFileSetID+"` after investigating")
			return
		}
		if formal && result.Evidence.Log.Status != evidenceComplete {
			result.FileSetKept = true
			result.Cleanup = "kept: formal delivery did not preserve an independent SAS log"
			result.Warnings = append(result.Warnings, "file set kept because formal Batch delivery did not preserve an independent SAS log; STDOUT/STDERR are not a substitute for the SAS log. Reclaim it with `viya-cli batch file-set delete --id "+createdFileSetID+"` after collecting the log")
			return
		}
		if result.LogFile != "" && result.Evidence.Log.Status != evidenceComplete {
			result.FileSetKept = true
			result.Cleanup = "kept: independent SAS log was not preserved"
			result.Warnings = append(result.Warnings, "file set kept because the independent SAS log was not preserved; STDOUT/STDERR are not a substitute for the SAS log. Reclaim it with `viya-cli batch file-set delete --id "+createdFileSetID+"` after collecting the log")
			return
		}
		if strings.HasPrefix(result.ErrorCode, "record.") || strings.HasPrefix(result.ErrorCode, "artifact.") || result.ErrorCode == "execute.wait_failed" || result.ErrorCode == "evidence.incomplete" {
			result.FileSetKept = true
			result.Cleanup = "kept: error or uncertain execution requires recovery"
			result.Warnings = append(result.Warnings, "file set kept because the run did not complete with a recoverable record; reclaim it with `viya-cli batch file-set delete --id "+createdFileSetID+"` after investigating")
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := client.DeleteBatchFileSet(cleanupCtx, createdFileSetID); err != nil {
			result.FileSetKept = true
			result.Cleanup = "delete failed"
			result.Warnings = append(result.Warnings, fmt.Sprintf("delete file set %s: %v", createdFileSetID, err))
			return
		}
		result.Cleanup = "deleted"
	}
	syncRecord := func() error {
		return recorder.Update(func(record *runRecord) {
			record.IDs.FileSetID = result.FileSetID
			record.IDs.JobID = result.JobID
			record.IDs.ContextID = result.ContextID
			record.State = result.State
			record.Status = result.SubmissionStatus
			record.Phase = result.Phase
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
			record.Warnings = result.Warnings
			record.LogFile = result.LogFile
			record.Outputs = batchRecordOutputs(result.Deliverables)
			record.SourceVerification = result.SourceVerification
			record.Source.RequestVersion = result.BatchRequestVersion
			record.QCPolicy = "batch-return-code"
			record.LogSHA256 = result.Evidence.Log.SHA256
		})
	}
	finish := func() error {
		result.OK = (result.Status == statusSucceeded || result.Status == statusAccepted) && result.ErrorCode == ""
		_ = syncRecord()
		if runOpts.artifactDir != "" {
			dir, artifactErr := writeBatchArtifacts(runOpts.artifactDir, sasCode, result)
			if artifactErr != nil {
				result.ArtifactError = artifactErr.Error()
				result.OK = false
				result.FileSetKept = true
				result.Cleanup = "kept: artifact persistence failed"
				if result.ErrorCode == "" {
					result.ErrorCode = "artifact.failed"
					result.Phase = "artifacts"
					result.Error = artifactErr.Error()
				} else {
					result.Warnings = append(result.Warnings, "artifact persistence failed: "+artifactErr.Error())
					result.Error = result.Error + "; artifacts: " + artifactErr.Error()
				}
				_ = syncRecord()
				return writeBatchResult(ioStreams.stdout, cfg.Output, result)
			}
			result.ArtifactDir = dir
		}
		if err := syncRecord(); err != nil {
			result.OK = false
			result.FileSetKept = true
			result.Cleanup = "kept: run record could not be written after remote resources were created"
			result.Warnings = append(result.Warnings, "run record could not be written; file set kept for recovery: "+err.Error())
			if result.ErrorCode == "" {
				result.ErrorCode = "record.failed"
				result.Phase = "record"
				result.Error = err.Error()
			}
		} else {
			cleanupFileSet(isTerminalBatchState(result.State))
		}
		_ = syncRecord()
		if runOpts.artifactDir != "" {
			// Rewrite with the final cleanup decision recorded.
			if _, rewriteErr := writeBatchArtifacts(runOpts.artifactDir, sasCode, result); rewriteErr != nil {
				result.ArtifactError = rewriteErr.Error()
				result.OK = false
				if result.ErrorCode == "" {
					result.ErrorCode = "artifact.failed"
					result.Phase = "artifacts"
					result.Error = rewriteErr.Error()
				} else {
					result.Warnings = append(result.Warnings, "artifact rewrite failed: "+rewriteErr.Error())
				}
			}
		}
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}

	var ctx context.Context
	var cancel context.CancelFunc
	client, ctx, cancel, cfg, err = newConfiguredClientContext(parent, opts.cfg)
	if err != nil {
		_ = recorder.Update(func(record *runRecord) {
			record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
			record.Environment.Profile = cfg.Profile
			record.Phase = "auth"
			record.ErrorCode = "auth.failed"
			record.Error = err.Error()
		})
		result.Error = err.Error()
		result.ErrorCode = "auth.failed"
		result.Phase = "auth"
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	defer cancel()
	_ = recorder.Update(func(record *runRecord) {
		record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
		record.Environment.Profile = cfg.Profile
		record.Environment.Backend = "batch"
		record.Phase = "context"
	})
	contextID, contextName, err := resolveBatchContext(ctx, client, runOpts.contextID, runOpts.contextName)
	if err != nil {
		setFailure("context.resolve_failed", "context", err.Error())
		_ = syncRecord()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.ContextID = contextID
	result.ContextName = contextName
	_ = recorder.Update(func(record *runRecord) {
		record.Environment.ContextID = contextID
		record.Environment.ContextName = contextName
		record.IDs.ContextID = contextID
		record.Phase = "submit"
	})

	fileSet, err := client.CreateBatchFileSet(ctx, contextID)
	if err != nil {
		setFailure("submit.file_set_failed", "submit", err.Error())
		_ = syncRecord()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	if strings.TrimSpace(fileSet.ID) == "" {
		setFailure("submit.missing_file_set_id", "submit", "Batch service did not return a file set ID; refusing to submit a job")
		_ = syncRecord()
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.FileSetID = fileSet.ID
	createdFileSetID = fileSet.ID
	if err := recorder.Update(func(record *runRecord) {
		record.IDs.FileSetID = result.FileSetID
		record.Phase = "submit"
	}); err != nil {
		setFailure("record.failed", "record", err.Error())
		result.State = ""
		return finish()
	}
	if runOpts.artifactDir != "" {
		checkpoint := map[string]any{
			"kind":      "batch-run",
			"runId":     runID,
			"fileSetId": result.FileSetID,
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		}
		if checkpointErr := writeRunCheckpoint(runOpts.artifactDir, "file-set", checkpoint); checkpointErr != nil {
			setFailure("record.failed", "record", "write file set checkpoint: "+checkpointErr.Error())
			return finish()
		}
	}

	if err := client.UploadBatchFile(ctx, fileSet.ID, programName, []byte(sasCode)); err != nil {
		setFailure("submit.upload_failed", "submit", err.Error())
		_ = syncRecord()
		return finish()
	}

	plan, planErr := buildBatchJobRequest(fileSet.ID, contextID, programName, jobName, runOpts.sasOptions, runOpts.remLogPath, runOpts.listFile, runOpts.outputDir, runOpts.includeOutput, runOpts.adapter)
	if planErr != nil {
		result.SubmissionStatus = submissionNotSubmitted
		result.Status = statusUnknown
		setFailure("preflight.failed", "preflight", planErr.Error())
		_ = syncRecord()
		return finish()
	}
	result.BatchAdapter = fmt.Sprintf("rest-v%d", plan.Version)
	result.BatchRequestVersion = plan.Version
	if err := recorder.Update(func(record *runRecord) {
		record.IDs.FileSetID = result.FileSetID
		record.Source.RequestVersion = plan.Version
		record.Status = submissionSubmitting
		record.Phase = "submit"
	}); err != nil {
		result.SubmissionStatus = submissionNotSubmitted
		setFailure("record.failed", "record", err.Error())
		return finish()
	}
	submission, submitErr := submitBatchJobWithSDK(ctx, client, plan)
	if submitErr != nil || submission.Outcome != "succeeded" {
		result.SubmissionStatus = submissionStatusFromOutcome(submission.Outcome)
		result.Status = statusUnknown
		message := "Batch submission was not accepted"
		if submitErr != nil {
			message = submitErr.Error()
		}
		switch submission.Outcome {
		case "not_sent":
			setFailure("submit.rejected", "submit", "Batch request was rejected locally before any POST: "+message)
		case "rejected":
			setFailure("submit.rejected", "submit", "Batch service rejected the submission: "+message)
		default:
			setFailure("submit.unknown", "submit", "Batch submission result is unknown; the service may have accepted the job: "+message)
		}
		_ = syncRecord()
		return finish()
	}
	job := submission.Job
	if strings.TrimSpace(submission.JobID) != "" {
		job.ID = submission.JobID
	}
	if strings.TrimSpace(job.ID) == "" {
		result.SubmissionStatus = submissionUnknown
		result.Status = statusUnknown
		setFailure("submit.missing_job_id", "submit", "Batch service did not return a job ID; this is not a successful submission")
		_ = syncRecord()
		return finish()
	}
	result.JobID = job.ID
	result.Accepted = true
	result.SubmissionStatus = submissionAccepted
	result.State = job.State
	if err := recorder.Update(func(record *runRecord) {
		record.IDs.JobID = result.JobID
		record.IDs.FileSetID = result.FileSetID
		record.State = result.State
		record.Status = submissionAccepted
		record.Phase = "execute"
	}); err != nil {
		setFailure("record.failed", "record", err.Error())
		return finish()
	}
	if runOpts.artifactDir != "" {
		checkpoint := map[string]any{
			"kind":        "batch-run",
			"runId":       runID,
			"fileSetId":   result.FileSetID,
			"jobId":       result.JobID,
			"state":       result.State,
			"submittedAt": time.Now().UTC().Format(time.RFC3339),
		}
		if checkpointErr := writeRunCheckpoint(runOpts.artifactDir, "submitted-job", checkpoint); checkpointErr != nil {
			setFailure("record.failed", "record", "write submission checkpoint: "+checkpointErr.Error())
			return finish()
		}
	}
	if !runOpts.wait {
		result.Status = statusAccepted
		result.OK = true
		if expectedTotal > 0 {
			result.Deliverables = deliverableBundle{Status: "pending", Expected: expectedTotal, Reason: "job was accepted but not completed; expected files are collected only after a terminal state"}
			result.OK = false
			result.ErrorCode = "deliverables.incomplete"
			result.Phase = "collect"
			result.Error = "expected files were not collected because the job was not waited"
		}
		_ = syncRecord()
		return finish()
	}

	finalJob, err := client.WaitBatchJobCompleted(ctx, job.ID, cfg.PollInterval)
	result.State = finalJob.State
	result.ReturnCode = finalJob.ReturnCode
	result.ReturnCodeKnown = finalJob.ReturnCodeKnown
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			result.Status = statusTimedOut
		} else if ctx.Err() != nil {
			result.Status = statusCanceled
		} else {
			result.Status = statusUnknown
		}
		result.SubmissionStatus = submissionAccepted
		if isTerminalBatchState(result.State) {
			result.SubmissionStatus = submissionRemoteTerminated
		}
		setFailure("execute.wait_failed", "execute", err.Error())
		result.Warnings = append(result.Warnings, "local wait stopped; remote execution termination is unverified; the local wait did not cancel the remote Batch job")
		_ = syncRecord()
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
	result.SubmissionStatus = submissionAccepted
	if isTerminalBatchState(finalJob.State) {
		result.SubmissionStatus = submissionRemoteTerminated
	}
	if result.Status != statusSucceeded {
		switch {
		case finalJob.State == "completed" && !finalJob.ReturnCodeKnown:
			setFailure("evidence.incomplete", "collect", "batch job completed but did not report returnCode; success cannot be asserted")
		case finalJob.State == "completed":
			setFailure("execute.failed", "execute", fmt.Sprintf("batch job completed with non-zero return code %d", finalJob.ReturnCode))
		default:
			setFailure("execute.failed", "execute", fmt.Sprintf("batch job finished with state %q", finalJob.State))
		}
	}

	// Confirm the job-to-file-set association from the job record for formal
	// delivery and for log discovery. The submitted job response may omit
	// fileSetId or logFile; read the job record once when needed.
	jobInfo := finalJob
	if strings.TrimSpace(jobInfo.FileSetID) == "" || (strings.TrimSpace(jobInfo.LogFile) == "" && (formal || runOpts.artifactDir != "" || strings.TrimSpace(runOpts.remLogPath) != "")) {
		infoCtx, cancelInfo := context.WithTimeout(context.Background(), 30*time.Second)
		readJob, readErr := client.GetBatchJobInfo(infoCtx, job.ID)
		cancelInfo()
		if readErr == nil {
			jobInfo = readJob
		}
	}
	switch {
	case strings.TrimSpace(jobInfo.FileSetID) == "":
		result.SourceVerification = "unverified: job record has no fileSetId"
	case jobInfo.FileSetID != result.FileSetID:
		result.SourceVerification = "mismatch: job belongs to file set " + jobInfo.FileSetID
	default:
		result.SourceVerification = "verified: job fileSetId matches"
	}
	if formal && !strings.HasPrefix(result.SourceVerification, "verified:") {
		code := "batch.source_unverified"
		if strings.HasPrefix(result.SourceVerification, "mismatch:") {
			code = "batch.file_set_mismatch"
		}
		setFailure(code, "verify", "formal Batch delivery requires a verified job-to-file-set association: "+result.SourceVerification)
		_ = syncRecord()
		return finish()
	}

	deliverableCtx, cancelDeliverables := batchRecoveryContext(parent, batchCollectionTimeout(cfg))
	result.Deliverables = collectBatchDeliverables(deliverableCtx, client, fileSet.ID, job.ID, runOpts.artifactDir, runOpts.expectFiles)
	if len(nasOutputs) > 0 {
		nasBundle := collectBatchNASDeliverables(manifest, mountSet, nasOutputs, job.ID)
		result.Deliverables = mergeDeliverableBundles(result.Deliverables, nasBundle)
	}
	discovery := batchLogDiscovery{Status: "not_requested"}
	if formal || runOpts.artifactDir != "" || strings.TrimSpace(runOpts.remLogPath) != "" {
		discovery = discoverBatchLog(deliverableCtx, client, fileSet.ID, jobInfo, programName, runOpts.remLogPath, runOpts.outputDir)
		result.Warnings = append(result.Warnings, discovery.Warnings...)
		if discovery.Status != "not_requested" && discovery.Status != "reference_only" && discovery.Status != "missing" && discovery.Status != "ambiguous" {
			result.LogFile = discovery.Path
			result.Evidence.Log, result.Log, discovery = collectDiscoveredBatchLog(deliverableCtx, client, fileSet.ID, job.ID, discovery, manifest, mountSet, runOpts.artifactDir)
			if result.Log != nil && result.Log.Status != deliverableCollected {
				result.Warnings = append(result.Warnings, "independent SAS log was not preserved: "+firstNonEmpty(result.Log.Error, discovery.Error))
			}
		} else if discovery.Status == "reference_only" || discovery.Status == "missing" || discovery.Status == "ambiguous" {
			if discovery.Path != "" {
				result.LogFile = discovery.Path
			} else if strings.TrimSpace(runOpts.remLogPath) != "" {
				result.LogFile = strings.TrimSpace(runOpts.remLogPath)
			}
			result.Evidence.Log, result.Log, discovery = collectDiscoveredBatchLog(deliverableCtx, client, fileSet.ID, job.ID, discovery, manifest, mountSet, runOpts.artifactDir)
			if result.Log != nil && result.Log.Status != deliverableCollected {
				result.Warnings = append(result.Warnings, "independent SAS log was not preserved: "+firstNonEmpty(result.Log.Error, discovery.Error))
			}
		}
	}
	result.LogDiscovery = &discovery
	cancelDeliverables()
	if prepPath, prepFailed := directoryPrepareFailure(batchCollectedLogText(result.Log, runOpts.artifactDir)); prepFailed {
		result.OK = false
		result.ErrorCode = "batch.directory_prepare_failed"
		result.Phase = "prepare"
		result.Error = fmt.Sprintf("CLI-managed Batch output directory preparation failed on the target pod for %s; the SAS program may not have run normally", prepPath)
	}
	if result.Deliverables.Expected > 0 && !result.Deliverables.complete() {
		setFailure("deliverables.incomplete", "collect", fmt.Sprintf("expected SAS files were not all collected: %d of %d", result.Deliverables.Collected, result.Deliverables.Expected))
	}
	if formal && (result.LogFile == "" || result.Evidence.Log.Status != evidenceComplete) {
		reason := "formal Batch delivery requires a byte-verified independent SAS log; STDOUT/STDERR are not a substitute"
		if result.Evidence.Log.Error != "" {
			reason += ": " + result.Evidence.Log.Error
		} else if discovery.Error != "" {
			reason += ": " + discovery.Error
		}
		setFailure("evidence.incomplete", "evidence", reason)
	} else if result.LogFile != "" && result.Evidence.Log.Status != evidenceComplete && result.Evidence.Log.Status != evidenceReference {
		setFailure("evidence.incomplete", "evidence", fmt.Sprintf("independent SAS log %q was not preserved (evidence %s)", result.LogFile, result.Evidence.Log.Status))
	}
	_ = syncRecord()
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
	fail := func(code, phase string, err error) error {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{
			SchemaVersion: cliResultSchemaVersion, FileSetID: runOpts.fileSetID, Program: runOpts.program,
			Name: runOpts.name, RemLogPath: runOpts.remLogPath,
			SubmissionStatus: submissionNotSubmitted,
			QC:               qcSummary{Policy: "batch-return-code", Status: qcNotRun},
			Deliverables:     newDeliverableBundle(),
			Evidence:         evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
			Error:            err.Error(), ErrorCode: code, Phase: phase,
		})
	}
	// Validate request shape and adapter locally before any network call.
	preflightPlan, preflightErr := buildBatchJobRequest(runOpts.fileSetID, "preflight-context", runOpts.program, firstNonEmpty(runOpts.name, runOpts.program), runOpts.sasOptions, runOpts.remLogPath, runOpts.listFile, runOpts.outputDir, runOpts.includeOutput, runOpts.adapter)
	if preflightErr != nil {
		return fail("preflight.failed", "preflight", preflightErr)
	}
	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, opts.cfg)
	if err != nil {
		return writeBatchResult(ioStreams.stdout, opts.cfg.Output, batchRunResult{Error: err.Error()})
	}
	defer cancel()

	result := batchRunResult{
		SchemaVersion:       cliResultSchemaVersion,
		FileSetID:           runOpts.fileSetID,
		Program:             runOpts.program,
		Name:                runOpts.name,
		RemLogPath:          runOpts.remLogPath,
		SubmissionStatus:    submissionNotSubmitted,
		BatchRequestVersion: preflightPlan.Version,
		QC:                  qcSummary{Policy: "batch-return-code", Status: qcNotRun},
		Deliverables:        newDeliverableBundle(),
		Evidence:            evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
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
	plan, err := buildBatchJobRequest(runOpts.fileSetID, contextID, runOpts.program, result.Name, runOpts.sasOptions, runOpts.remLogPath, runOpts.listFile, runOpts.outputDir, runOpts.includeOutput, runOpts.adapter)
	if err != nil {
		result.Error = err.Error()
		result.ErrorCode = "preflight.failed"
		result.Phase = "preflight"
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.BatchAdapter = fmt.Sprintf("rest-v%d", plan.Version)
	result.BatchRequestVersion = plan.Version
	submission, submitErr := submitBatchJobWithSDK(ctx, client, plan)
	result.BatchAdapter = fmt.Sprintf("rest-v%d", plan.Version)
	result.BatchRequestVersion = plan.Version
	if submitErr != nil || submission.Outcome != "succeeded" {
		result.SubmissionStatus = submissionStatusFromOutcome(submission.Outcome)
		result.Error = firstNonEmpty(fmt.Sprint(submitErr), "Batch submission was not accepted")
		if submitErr == nil {
			result.Error = "Batch submission was not accepted"
		}
		switch submission.Outcome {
		case "not_sent":
			result.ErrorCode = "submit.rejected"
			result.Phase = "submit"
		case "rejected":
			result.ErrorCode = "submit.rejected"
			result.Phase = "submit"
		default:
			result.ErrorCode = "submit.unknown"
			result.Phase = "submit"
		}
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	job := submission.Job
	if strings.TrimSpace(submission.JobID) != "" {
		job.ID = submission.JobID
	}
	if strings.TrimSpace(job.ID) == "" {
		result.SubmissionStatus = submissionUnknown
		result.Error = "Batch service did not return a job ID; this is not a successful submission"
		result.ErrorCode = "submit.missing_job_id"
		result.Phase = "submit"
		return writeBatchResult(ioStreams.stdout, cfg.Output, result)
	}
	result.JobID = job.ID
	result.State = job.State
	result.Accepted = true
	result.SubmissionStatus = submissionAccepted
	if runOpts.artifactDir != "" {
		checkpoint := map[string]any{
			"kind":        "batch-run",
			"fileSetId":   runOpts.fileSetID,
			"jobId":       result.JobID,
			"state":       result.State,
			"submittedAt": time.Now().UTC().Format(time.RFC3339),
		}
		if checkpointErr := writeRunCheckpoint(runOpts.artifactDir, "submitted-job", checkpoint); checkpointErr != nil {
			result.Warnings = append(result.Warnings, "write submission checkpoint: "+checkpointErr.Error())
		}
	}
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
	if result.SubmissionStatus == "" {
		result.SubmissionStatus = submissionNotSubmitted
	}
	if result.QC.Policy == "" {
		result.QC.Policy = "batch-return-code"
		if result.QC.Status == "" {
			result.QC.Status = qcNotRun
		}
	}
	if result.Deliverables.Status == "" {
		result.Deliverables = newDeliverableBundle()
	}
	if result.Evidence.Log.Status == "" {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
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
		case strings.HasPrefix(result.ErrorCode, "artifact."), strings.HasPrefix(result.ErrorCode, "record."):
			code = 5
		case strings.HasPrefix(result.ErrorCode, "deliverables."):
			code = 5
		case result.ErrorCode == "evidence.incomplete":
			code = 5
		case strings.HasPrefix(result.ErrorCode, "usage."), strings.HasPrefix(result.ErrorCode, "preflight."), result.ErrorCode == "batch.source_unverified", result.ErrorCode == "batch.file_set_mismatch":
			code = 2
		}
		return exitError{code: code}
	}
	return nil
}
