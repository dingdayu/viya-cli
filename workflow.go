package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dingdayu/go-viya"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const (
	defaultWorkflowMaxParallel = 2

	workflowSessionAuto     = "auto"
	workflowSessionShared   = "shared"
	workflowSessionIsolated = "isolated"
)

type workflowOptions struct {
	cfg            cliConfig
	userConfigFile string
	maxParallel    int
	sessionMode    string
	sessionID      string
	artifactDir    string
	qcPolicy       string
	failOnWarning  bool
}

type workflowFlagOverrides struct {
	includeOutput bool
	keepSession   bool
	maxParallel   bool
	sessionMode   bool
	contextID     bool
	contextName   bool
}

type workflowUserConfig struct {
	ContextID   string            `json:"contextId,omitempty" yaml:"contextId,omitempty"`
	ContextName string            `json:"contextName,omitempty" yaml:"contextName,omitempty"`
	Autoexec    string            `json:"autoexec,omitempty" yaml:"autoexec,omitempty"`
	PreCode     string            `json:"preCode,omitempty" yaml:"preCode,omitempty"`
	PostCode    string            `json:"postCode,omitempty" yaml:"postCode,omitempty"`
	Variables   map[string]string `json:"variables,omitempty" yaml:"variables,omitempty"`
}

type workflowProjectConfig struct {
	Version     int                     `json:"version,omitempty" yaml:"version,omitempty"`
	Name        string                  `json:"name,omitempty" yaml:"name,omitempty"`
	MaxParallel int                     `json:"maxParallel,omitempty" yaml:"maxParallel,omitempty"`
	SessionMode string                  `json:"sessionMode,omitempty" yaml:"sessionMode,omitempty"`
	Outputs     []string                `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	Defaults    workflowProjectDefaults `json:"defaults" yaml:"defaults"`
	Steps       any                     `json:"steps" yaml:"steps"`
}

type workflowProjectDefaults struct {
	ContextID     string `json:"contextId,omitempty" yaml:"contextId,omitempty"`
	ContextName   string `json:"contextName,omitempty" yaml:"contextName,omitempty"`
	SessionMode   string `json:"sessionMode,omitempty" yaml:"sessionMode,omitempty"`
	IncludeOutput *bool  `json:"includeOutput,omitempty" yaml:"includeOutput,omitempty"`
	KeepSession   *bool  `json:"keepSession,omitempty" yaml:"keepSession,omitempty"`
}

type workflowNode interface {
	isWorkflowNode()
}

type workflowStepNode struct {
	Step workflowStep
}

type workflowParallelNode struct {
	Steps       []workflowStep
	MaxParallel int
	SessionMode string
}

func (workflowStepNode) isWorkflowNode()     {}
func (workflowParallelNode) isWorkflowNode() {}

type workflowStep struct {
	Name        string
	File        string
	Code        string
	Log         string
	Listing     string
	SessionMode string
	Variables   map[string]string
}

type workflowDocument struct {
	Path        string
	Dir         string
	Raw         []byte
	Config      workflowProjectConfig
	Nodes       []workflowNode
	User        workflowUserConfig
	MaxParallel int
}

type workflowRunResult struct {
	SchemaVersion int                   `json:"schemaVersion"`
	OK            bool                  `json:"ok"`
	Name          string                `json:"name,omitempty"`
	Path          string                `json:"path,omitempty"`
	RunID         string                `json:"runId,omitempty"`
	Status        string                `json:"status,omitempty"`
	ContextID     string                `json:"contextId,omitempty"`
	ContextName   string                `json:"contextName,omitempty"`
	ContextSource string                `json:"contextSource,omitempty"`
	SessionID     string                `json:"sessionId,omitempty"`
	Sessions      []workflowSessionInfo `json:"sessions,omitempty"`
	Steps         []workflowNodeResult  `json:"steps,omitempty"`
	QC            qcSummary             `json:"qc"`
	Deliverables  deliverableBundle     `json:"deliverables"`
	ArtifactDir   string                `json:"artifactDir,omitempty"`
	ArtifactError string                `json:"artifactError,omitempty"`
	ErrorCode     string                `json:"errorCode,omitempty"`
	Phase         string                `json:"phase,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
	Error         string                `json:"error,omitempty"`
}

// workflowSessionInfo records every Compute session a workflow touched so the
// caller can audit or reclaim it later.
type workflowSessionInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role,omitempty"`
	Kept     bool   `json:"kept,omitempty"`
	External bool   `json:"external,omitempty"`
	Deleted  bool   `json:"deleted,omitempty"`
	Error    string `json:"error,omitempty"`
}

type workflowNodeResult struct {
	Kind              string               `json:"kind,omitempty"`
	Name              string               `json:"name,omitempty"`
	File              string               `json:"file,omitempty"`
	Path              string               `json:"path,omitempty"`
	SessionID         string               `json:"sessionId,omitempty"`
	JobID             string               `json:"jobId,omitempty"`
	State             string               `json:"state,omitempty"`
	Status            string               `json:"status,omitempty"`
	JobConditionCode  int                  `json:"jobConditionCode"`
	JobConditionKnown bool                 `json:"jobConditionKnown"`
	QC                qcSummary            `json:"qc"`
	Evidence          evidenceBundle       `json:"evidence"`
	Diagnostics       []sasDiagnostic      `json:"diagnostics,omitempty"`
	LogPath           string               `json:"logPath,omitempty"`
	ListingPath       string               `json:"listingPath,omitempty"`
	Warnings          []string             `json:"warnings,omitempty"`
	Error             string               `json:"error,omitempty"`
	Children          []workflowNodeResult `json:"children,omitempty"`

	// Internal payloads used only when writing an artifact bundle.
	Program     string `json:"-"`
	LogText     string `json:"-"`
	ListingText string `json:"-"`
}

func newWorkflowCommand(ioStreams cliIO) *cobra.Command {
	opts := &workflowOptions{
		cfg: cliConfig{
			Timeout:      5 * time.Minute,
			PollInterval: 2 * time.Second,
		},
		maxParallel: defaultWorkflowMaxParallel,
		sessionMode: workflowSessionAuto,
	}

	cmd := &cobra.Command{
		Use:   "workflow",
		Short: "Run, validate, and inspect workflow plans",
	}
	addConfigFlags(cmd.PersistentFlags(), &opts.cfg)
	cmd.PersistentFlags().Var(&trackedString{target: &opts.cfg.ContextID, set: &opts.cfg.ContextIDSet}, "context-id", "Compute context ID")
	cmd.PersistentFlags().Var(&trackedString{target: &opts.cfg.ContextName, set: &opts.cfg.ContextNameSet}, "context-name", "Compute context name")
	cmd.PersistentFlags().DurationVar(&opts.cfg.PollInterval, "poll-interval", opts.cfg.PollInterval, "Compute job polling interval")
	cmd.PersistentFlags().BoolVar(&opts.cfg.KeepSession, "keep-session", opts.cfg.KeepSession, "Keep the Compute session after the workflow completes")
	cmd.PersistentFlags().BoolVar(&opts.cfg.IncludeOutput, "include-output", opts.cfg.IncludeOutput, "Include log and listing text in JSON output")
	cmd.PersistentFlags().IntVar(&opts.maxParallel, "max-parallel", opts.maxParallel, "Maximum workflow steps to run at once inside a parallel group")
	cmd.PersistentFlags().StringVar(&opts.sessionMode, "session-mode", opts.sessionMode, "Compute session strategy: auto, shared, or isolated")
	cmd.PersistentFlags().StringVar(&opts.sessionID, "session-id", "", "Reuse an existing Compute session as the shared workflow session; it is not deleted")
	cmd.PersistentFlags().StringVar(&opts.userConfigFile, "user-config", "", "Path to a workflow user config file")
	cmd.PersistentFlags().StringVar(&opts.qcPolicy, "qc", "", "QC gate: off, errors (default), warnings, or strict")
	cmd.PersistentFlags().BoolVar(&opts.failOnWarning, "fail-on-warning", false, "Deprecated alias for --qc warnings")

	cmd.AddCommand(newWorkflowRunCommand(ioStreams, opts))
	cmd.AddCommand(newWorkflowValidateCommand(ioStreams, opts))
	cmd.AddCommand(newWorkflowCheckCommand(ioStreams, opts))
	return cmd
}

func newWorkflowRunCommand(ioStreams cliIO, opts *workflowOptions) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a workflow plan",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" && len(args) > 0 {
				file = args[0]
			}
			if err := requireFlag("file", file); err != nil {
				return writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: err.Error()})
			}
			overrides := workflowFlagOverrides{
				includeOutput: cmd.Flag("include-output").Changed,
				keepSession:   cmd.Flag("keep-session").Changed,
				maxParallel:   cmd.Flag("max-parallel").Changed,
				sessionMode:   cmd.Flag("session-mode").Changed,
				contextID:     cmd.Flag("context-id").Changed,
				contextName:   cmd.Flag("context-name").Changed,
			}
			result, err := runWorkflow(cmd.Context(), ioStreams, *opts, file, overrides)
			if err != nil {
				return err
			}
			return writeWorkflowOutput(ioStreams.stdout, opts.cfg.Output, result)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Path to a workflow file in JSON or YAML format")
	cmd.Flags().StringVar(&opts.artifactDir, "artifact-dir", "", "Write the plan, result, manifest, and per-step program/log/listing artifacts to this directory")
	return cmd
}

func newWorkflowCheckCommand(ioStreams cliIO, opts *workflowOptions) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check referenced files, paths, and output conflicts before running",
		Args:  cobra.MaximumNArgs(1),
		Long: `Run the local pre-run checks for a workflow.

validate checks syntax and schema only. check also verifies that referenced SAS
files exist and are readable, that step log/listing destinations stay inside the
workflow directory, and that two steps do not target the same output file. It
does not contact SAS Viya; context existence and permissions are verified when
the workflow runs.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" && len(args) > 0 {
				file = args[0]
			}
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			doc, err := loadWorkflowDocument(file)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, usageError{err: err})
			}
			userConfig, err := loadWorkflowUserConfig(opts.cfg, opts.userConfigFile)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			issues := checkWorkflowDocument(doc, userConfig)
			result := workflowCheckResult{OK: len(issues) == 0, File: doc.Path, Name: doc.Config.Name, Issues: issues}
			if err := writeWorkflowCheckOutput(ioStreams.stdout, opts.cfg.Output, result); err != nil {
				return err
			}
			if !result.OK {
				return exitError{code: 2}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Path to a workflow file in JSON or YAML format")
	return cmd
}

type workflowCheckIssue struct {
	Severity string `json:"severity"`
	Step     string `json:"step,omitempty"`
	Message  string `json:"message"`
}

type workflowCheckResult struct {
	OK     bool                 `json:"ok"`
	File   string               `json:"file,omitempty"`
	Name   string               `json:"name,omitempty"`
	Issues []workflowCheckIssue `json:"issues,omitempty"`
}

func checkWorkflowDocument(doc workflowDocument, _ workflowUserConfig) []workflowCheckIssue {
	var issues []workflowCheckIssue
	outputs := map[string]string{}
	var checkStep func(step workflowStep)
	checkStep = func(step workflowStep) {
		name := stepDisplayName(step, 0)
		if strings.TrimSpace(step.File) == "" && strings.TrimSpace(step.Code) == "" {
			issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: "step has neither file nor code"})
		}
		if strings.TrimSpace(step.File) != "" && strings.TrimSpace(step.Code) != "" {
			issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: "step defines both file and code; choose one"})
		}
		if step.File != "" {
			resolved, err := resolveWorkflowPath(doc.Dir, step.File)
			if err != nil {
				issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: err.Error()})
			} else if info, statErr := os.Stat(resolved); statErr != nil {
				issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: fmt.Sprintf("referenced SAS file %s is not readable: %v", step.File, statErr)})
			} else if info.IsDir() {
				issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: fmt.Sprintf("referenced SAS path %s is a directory", step.File)})
			}
		}
		for label, path := range map[string]string{"log": step.Log, "listing": step.Listing} {
			if path == "" {
				continue
			}
			resolved, err := resolveWithinRoot(doc.Dir, path)
			if err != nil {
				issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: err.Error()})
				continue
			}
			if other, exists := outputs[resolved]; exists {
				issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: fmt.Sprintf("%s output %s conflicts with step %s", label, path, other)})
				continue
			}
			if info, statErr := os.Stat(resolved); statErr == nil {
				if info.IsDir() {
					issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: fmt.Sprintf("%s output %s is an existing directory", label, path)})
				} else {
					issues = append(issues, workflowCheckIssue{Severity: "error", Step: name, Message: fmt.Sprintf("%s output %s already exists; workflow outputs are never overwritten", label, path)})
				}
				continue
			}
			outputs[resolved] = name
		}
	}
	var walk func(nodes []workflowNode)
	walk = func(nodes []workflowNode) {
		for _, node := range nodes {
			switch n := node.(type) {
			case workflowStepNode:
				checkStep(n.Step)
			case workflowParallelNode:
				for _, step := range n.Steps {
					checkStep(step)
				}
			}
		}
	}
	walk(doc.Nodes)
	return issues
}

func writeWorkflowCheckOutput(w io.Writer, output string, result workflowCheckResult) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		return writeJSON(w, result)
	}
	if result.OK {
		_, err := fmt.Fprintf(w, "workflow check passed: %s\n", result.File)
		return err
	}
	for _, issue := range result.Issues {
		if _, err := fmt.Fprintf(w, "%s: %s: %s\n", issue.Severity, issue.Step, issue.Message); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(w, "workflow check failed with %d issue(s)\n", len(result.Issues))
	return err
}

func newWorkflowValidateCommand(ioStreams cliIO, opts *workflowOptions) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate a workflow file",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" && len(args) > 0 {
				file = args[0]
			}
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, err)
			}
			doc, err := loadWorkflowDocument(file)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, opts.cfg.Output, usageError{err: err})
			}
			message := fmt.Sprintf("workflow %q is valid", doc.Config.Name)
			if doc.Config.Name == "" {
				message = fmt.Sprintf("workflow file %q is valid", file)
			}
			return writeCommandOutput(ioStreams.stdout, opts.cfg.Output, commandResult{OK: true, Data: message})
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Path to a workflow file in JSON or YAML format")
	return cmd
}

func runWorkflow(parent context.Context, ioStreams cliIO, opts workflowOptions, file string, overrides workflowFlagOverrides) (workflowRunResult, error) {
	doc, err := loadWorkflowDocument(file)
	if err != nil {
		failure := workflowRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_workflow", Phase: "usage"}
		return failure, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, failure)
	}

	qcPolicy, err := normalizeQCPolicy(opts.qcPolicy, opts.failOnWarning)
	if err != nil {
		failure := workflowRunResult{SchemaVersion: cliResultSchemaVersion, Error: err.Error(), ErrorCode: "usage.invalid_qc_policy", Phase: "usage"}
		return failure, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, failure)
	}
	opts.qcPolicy = qcPolicy

	artifact, err := prepareArtifactDir(opts.artifactDir)
	if err != nil {
		return workflowRunResult{Error: err.Error(), ErrorCode: "artifact.preflight_failed", Phase: "artifacts"}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: err.Error(), ErrorCode: "artifact.preflight_failed", Phase: "artifacts"})
	}
	if artifact != nil {
		defer artifact.Close()
		opts.artifactDir = artifact.Dir
	}

	userConfig, err := loadWorkflowUserConfig(opts.cfg, opts.userConfigFile)
	if err != nil {
		return workflowRunResult{Error: err.Error()}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: err.Error()})
	}
	doc.User = userConfig

	if issues := checkWorkflowDocument(doc, userConfig); len(issues) > 0 {
		var messages []string
		for _, issue := range issues {
			messages = append(messages, issue.Step+": "+issue.Message)
		}
		failure := workflowRunResult{SchemaVersion: cliResultSchemaVersion, Error: "workflow preflight failed: " + strings.Join(messages, "; "), ErrorCode: "preflight.failed", Phase: "preflight"}
		return failure, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, failure)
	}

	cfg := opts.cfg
	if !overrides.includeOutput && doc.Config.Defaults.IncludeOutput != nil {
		cfg.IncludeOutput = *doc.Config.Defaults.IncludeOutput
	}
	if !overrides.keepSession && doc.Config.Defaults.KeepSession != nil {
		cfg.KeepSession = *doc.Config.Defaults.KeepSession
	}

	sessionMode, err := resolveWorkflowSessionMode(opts.sessionMode, overrides.sessionMode, doc.Config.SessionMode)
	if err != nil {
		return workflowRunResult{Error: err.Error()}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: err.Error()})
	}

	maxParallel := opts.maxParallel
	if maxParallel <= 0 {
		return workflowRunResult{Error: "--max-parallel must be at least 1"}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: "--max-parallel must be at least 1"})
	}
	if doc.Config.MaxParallel > 0 && !overrides.maxParallel {
		maxParallel = doc.Config.MaxParallel
	}

	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, cfg)
	if err != nil {
		return workflowRunResult{Error: err.Error(), ErrorCode: "auth.failed", Phase: "auth"}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: err.Error(), ErrorCode: "auth.failed", Phase: "auth"})
	}
	defer cancel()
	result := workflowRunResult{
		SchemaVersion: cliResultSchemaVersion,
		OK:            true,
		Name:          doc.Config.Name,
		Path:          doc.Path,
		RunID:         artifactRunID(artifact),
		ContextSource: "workflow",
	}
	if artifact != nil {
		result.ArtifactDir = artifact.Dir
	}

	contextID, contextName, err := resolveWorkflowContext(ctx, client, cfg, doc, overrides)
	if err != nil {
		return workflowRunResult{Error: err.Error()}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{Error: err.Error()})
	}

	sessionName := doc.Config.Name
	if sessionName == "" {
		sessionName = fmt.Sprintf("viya-cli-workflow-%d", time.Now().Unix())
	}

	registry := newWorkflowSessionRegistry(client, cfg.KeepSession)
	var sharedSession workflowSessionInfo
	sessionContextUnverified := false
	if opts.sessionID != "" {
		sharedSession = registry.adopt(opts.sessionID, "workflow")
		if session, actual, adoptErr := adoptComputeSession(ctx, client, opts.sessionID, resolvedContext{ID: contextID, Name: contextName}); adoptErr != nil {
			return workflowRunResult{ContextID: contextID, ContextName: contextName, Error: adoptErr.Error(), ErrorCode: "context.session_mismatch", Phase: "context"}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{ContextID: contextID, ContextName: contextName, Error: adoptErr.Error(), ErrorCode: "context.session_mismatch", Phase: "context"})
		} else {
			_ = session
			if actual.ID != "" {
				contextID = actual.ID
				contextName = actual.Name
			}
			sessionContextUnverified = actual.Source == "session-unverified"
		}
	} else if sessionMode != workflowSessionIsolated || workflowNeedsSharedSession(doc.Nodes) {
		// auto and shared need an anchor session for serial steps. isolated only
		// creates one when a step or group explicitly asks for a shared session.
		sharedSession, err = registry.create(ctx, contextID, sessionName, "workflow", workflowSessionEnvironment(userConfig))
		if err != nil {
			return workflowRunResult{ContextID: contextID, ContextName: contextName, Error: err.Error()}, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, workflowRunResult{ContextID: contextID, ContextName: contextName, Error: err.Error()})
		}
	}

	result.ContextID = contextID
	result.ContextName = contextName
	result.SessionID = sharedSession.ID
	result.Warnings = append(result.Warnings, cfg.Warnings...)
	if sessionContextUnverified {
		result.Warnings = append(result.Warnings, "adopted session context is unverified: this deployment does not expose its context in the Compute session representation")
	}

	runner := workflowRunner{
		client:      client,
		ctx:         ctx,
		cfg:         cfg,
		doc:         doc,
		userConfig:  userConfig,
		contextID:   contextID,
		sessionName: sessionName,
		sessionID:   sharedSession.ID,
		sessionMode: sessionMode,
		maxParallel: maxParallel,
		artifactDir: opts.artifactDir,
		qcPolicy:    opts.qcPolicy,
		registry:    registry,
	}
	steps, runErr := runner.run(ctx, doc.Nodes)
	result.Steps = steps
	if ctx.Err() != nil {
		// A local interrupt or timeout does not prove remote jobs stopped.
		// Keep every session this run created and report reclaimed IDs instead
		// of deleting state that may still be in use.
		registry.keepAll("local wait stopped; remote jobs may still be running")
		result.Warnings = append(result.Warnings, "local wait stopped; workflow sessions were kept because remote jobs may still be running")
	} else if runErr != nil && workflowHasUnfinishedWork(result.Steps) {
		registry.keepAll("a workflow step did not reach a verified terminal state")
		result.Warnings = append(result.Warnings, "workflow sessions were kept because at least one step has no verified terminal state; query the step/job IDs before reclaiming them")
	}

	// Reclaim every session this run created before writing the result so the
	// output and manifest show the final session state. Caller-provided
	// sessions and --keep-session sessions are never deleted.
	result.Warnings = append(result.Warnings, registry.cleanup()...)
	result.Sessions = registry.infos()

	if runErr != nil {
		result.OK = false
		result.Error = runErr.Error()
		if result.ErrorCode == "" {
			result.ErrorCode = "workflow.step_failed"
			result.Phase = "execute"
		}
	}
	result.Status = aggregateWorkflowStatus(result.Steps)
	result.QC = aggregateWorkflowQC(result.Steps)
	if result.QC.Status == qcFailed || result.QC.Status == qcIncomplete {
		result.OK = false
		if result.ErrorCode == "" || result.ErrorCode == "workflow.step_failed" {
			if result.QC.Status == qcFailed {
				result.ErrorCode = "qc.failed"
				result.Phase = "qc"
			} else {
				result.ErrorCode = "qc.incomplete"
				result.Phase = "qc"
			}
			result.Error = "workflow QC is " + result.QC.Status + "; success cannot be asserted"
		}
	}
	if len(doc.Config.Outputs) > 0 {
		result.Deliverables = deliverableBundle{
			Status:   deliverableUnsupported,
			Expected: len(doc.Config.Outputs),
			Reason:   "workflow output collection is not enabled on this deployment; collect ODS files with batch run --expect-file after target-version verification",
		}
		for _, name := range doc.Config.Outputs {
			result.Deliverables.Files = append(result.Deliverables.Files, deliverableFile{Name: name, Required: true, Status: deliverableUnsupported, Source: "workflow-declaration", Error: result.Deliverables.Reason})
		}
		result.Warnings = append(result.Warnings, "workflow declared outputs but the Compute/workflow collection channel is not verified; no output files were claimed as collected")
		result.OK = false
		result.ErrorCode = "deliverables.incomplete"
		result.Phase = "collect"
		result.Error = "workflow declared required outputs but they could not be collected on this deployment"
	} else {
		result.Deliverables = newDeliverableBundle()
	}
	switch result.Status {
	case statusSucceeded, statusWarning:
	default:
		if result.OK {
			result.OK = false
			result.ErrorCode = "evidence.incomplete"
			result.Phase = "collect"
			result.Error = fmt.Sprintf("workflow status is %q; success cannot be asserted", result.Status)
		}
	}
	if result.Status == statusFailed && result.Error == "" {
		result.OK = false
		result.Error = "one or more workflow steps failed QC"
		result.ErrorCode = "qc.failed"
		result.Phase = "qc"
	}
	if opts.artifactDir != "" {
		artifactDir, artifactErr := writeWorkflowArtifacts(opts.artifactDir, doc.Path, doc.Raw, result)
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
		} else {
			result.ArtifactDir = artifactDir
		}
	}
	if !result.OK {
		return result, writeWorkflowFailure(ioStreams.stdout, opts.cfg.Output, result)
	}

	return result, nil
}

type workflowSessionRegistry struct {
	client   *viya.Client
	keep     bool
	mu       sync.Mutex
	seq      int
	sessions []workflowSessionInfo
}

func newWorkflowSessionRegistry(client *viya.Client, keep bool) *workflowSessionRegistry {
	return &workflowSessionRegistry{client: client, keep: keep}
}

// adopt records a caller-provided session. It is never deleted by the CLI.
func (r *workflowSessionRegistry) adopt(id string, role string) workflowSessionInfo {
	info := workflowSessionInfo{ID: id, Role: role, Kept: true, External: true}
	r.mu.Lock()
	r.sessions = append(r.sessions, info)
	r.mu.Unlock()
	return info
}

// keepAll marks every session created by this run as intentionally kept. It is
// used when a local wait stops but remote work may still be running.
func (r *workflowSessionRegistry) keepAll(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.sessions {
		if r.sessions[i].External || r.sessions[i].Deleted {
			continue
		}
		r.sessions[i].Kept = true
		if r.sessions[i].Error == "" {
			r.sessions[i].Error = reason
		}
	}
}

func (r *workflowSessionRegistry) create(ctx context.Context, contextID string, name string, role string, environment *viya.ComputeEnvironment) (workflowSessionInfo, error) {
	session, err := r.client.CreateComputeSession(ctx, contextID, viya.CreateComputeSessionRequest{
		Version:     3,
		Name:        name,
		Environment: environment,
	})
	if err != nil {
		return workflowSessionInfo{}, err
	}
	if strings.TrimSpace(session.ID) == "" {
		return workflowSessionInfo{}, fmt.Errorf("Compute service did not return a session ID for %q", name)
	}
	info := workflowSessionInfo{ID: session.ID, Name: session.Name, Role: role, Kept: r.keep}
	if info.Name == "" {
		info.Name = name
	}
	r.mu.Lock()
	r.sessions = append(r.sessions, info)
	r.mu.Unlock()
	return info, nil
}

func (r *workflowSessionRegistry) nextName(base string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	return fmt.Sprintf("%s-%d", base, r.seq)
}

func (r *workflowSessionRegistry) infos() []workflowSessionInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]workflowSessionInfo(nil), r.sessions...)
}

// cleanup deletes sessions created by this run unless they were intentionally
// kept or adopted from the caller. It returns warnings for failed deletes.
func (r *workflowSessionRegistry) cleanup() []string {
	r.mu.Lock()
	sessions := r.sessions
	r.mu.Unlock()

	var warnings []string
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cleanupCancel()
	for i := range sessions {
		info := &sessions[i]
		if info.External || info.Kept || info.Deleted {
			continue
		}
		err := r.client.DeleteComputeSession(cleanupCtx, info.ID)
		if err != nil {
			info.Error = err.Error()
			warnings = append(warnings, fmt.Sprintf("delete session %s: %v", info.ID, err))
			continue
		}
		info.Deleted = true
	}
	return warnings
}

// workflowHasUnfinishedWork reports whether any step never reached a verified
// terminal state. Such sessions must be kept because remote work may continue.
func workflowHasUnfinishedWork(nodes []workflowNodeResult) bool {
	for _, node := range nodes {
		if node.Kind == "parallel" {
			if workflowHasUnfinishedWork(node.Children) {
				return true
			}
			continue
		}
		switch strings.ToLower(strings.TrimSpace(node.State)) {
		case "completed", "failed", "error", "canceled", "cancelled", "timedout", "timed_out", "warning":
		default:
			return true
		}
	}
	return false
}

func workflowSessionEnvironment(userConfig workflowUserConfig) *viya.ComputeEnvironment {
	if autoexec := strings.TrimSpace(userConfig.Autoexec); autoexec != "" {
		return &viya.ComputeEnvironment{InitCode: splitCodeLines(autoexec)}
	}
	return nil
}

func resolveWorkflowSessionMode(cliValue string, cliSet bool, configValue string) (string, error) {
	if cliSet {
		return normalizeWorkflowSessionMode(cliValue)
	}
	if configValue != "" {
		return normalizeWorkflowSessionMode(configValue)
	}
	return workflowSessionAuto, nil
}

func normalizeWorkflowSessionMode(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", workflowSessionAuto:
		return workflowSessionAuto, nil
	case workflowSessionShared:
		return workflowSessionShared, nil
	case workflowSessionIsolated:
		return workflowSessionIsolated, nil
	default:
		return "", fmt.Errorf("session mode %q is not supported; use auto, shared, or isolated", value)
	}
}

// effectiveWorkflowSessionMode resolves a step or group override. auto picks
// autoDefault, which is shared for serial steps and isolated for parallel work.
func effectiveWorkflowSessionMode(workflowMode string, override string, autoDefault string) string {
	if override != "" {
		return override
	}
	if workflowMode == "" || workflowMode == workflowSessionAuto {
		return autoDefault
	}
	return workflowMode
}

// workflowNeedsSharedSession reports whether any top-level step or parallel
// group explicitly asks for the shared session. It matters in isolated mode,
// where the workflow otherwise does not create an anchor session.
func workflowNeedsSharedSession(nodes []workflowNode) bool {
	for _, node := range nodes {
		switch n := node.(type) {
		case workflowStepNode:
			if n.Step.SessionMode == workflowSessionShared {
				return true
			}
		case workflowParallelNode:
			if n.SessionMode == workflowSessionShared {
				return true
			}
		}
	}
	return false
}

type computeJobOptions struct {
	IncludeOutput bool
	PollInterval  time.Duration
	QCPolicy      string
	IncludeNotes  bool
}

type computeJobResult struct {
	JobID             string          `json:"jobId,omitempty"`
	State             string          `json:"state,omitempty"`
	Status            string          `json:"status,omitempty"`
	JobConditionCode  int             `json:"jobConditionCode"`
	JobConditionKnown bool            `json:"jobConditionKnown"`
	SYSCC             *int            `json:"syscc,omitempty"`
	Log               string          `json:"log,omitempty"`
	Listing           string          `json:"listing,omitempty"`
	Diagnostics       []sasDiagnostic `json:"diagnostics,omitempty"`
	QC                qcSummary       `json:"qc"`
	Evidence          evidenceBundle  `json:"evidence"`
	Warnings          []string        `json:"warnings,omitempty"`
}

func runComputeJob(ctx context.Context, client *viya.Client, sessionID string, req viya.CreateComputeJobRequest, opts computeJobOptions) (computeJobResult, error) {
	job, err := client.CreateComputeJob(ctx, sessionID, req)
	if err != nil {
		return computeJobResult{}, err
	}
	result := computeJobResult{JobID: job.ID}
	state, err := waitComputeJob(ctx, client, sessionID, job.ID, opts.PollInterval)
	result.State = state
	if err != nil {
		result.Status = classifyComputeStatus(state, nil, evidencePart{Status: evidenceMissing})
		return result, err
	}
	infoCtx, cancelInfo := context.WithTimeout(context.Background(), 30*time.Second)
	jobInfo, infoErr := client.GetComputeJobInfo(infoCtx, sessionID, job.ID)
	cancelInfo()
	if infoErr == nil {
		if jobInfo.JobConditionKnown {
			result.JobConditionKnown = true
			result.JobConditionCode = jobInfo.JobConditionCode
			code := jobInfo.JobConditionCode
			result.SYSCC = &code
		} else {
			result.Warnings = append(result.Warnings, "jobConditionCode is absent from the Compute job response; SYSCC is unknown, not zero")
		}
	} else {
		result.Warnings = append(result.Warnings, "job condition code (SYSCC) is unknown: "+infoErr.Error())
	}
	var collectedDiagnostics []sasDiagnostic
	if opts.IncludeOutput {
		evidenceCtx, cancelEvidence := context.WithTimeout(context.Background(), 2*time.Minute)
		evidence, logText, listingText, diagnostics, warnings := collectComputeEvidence(evidenceCtx, client, sessionID, job.ID, true, true)
		cancelEvidence()
		result.Evidence = evidence
		result.Log = logText
		result.Listing = listingText
		collectedDiagnostics = diagnostics
		result.Warnings = append(result.Warnings, warnings...)
	} else {
		result.Evidence = evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}
	}
	result.Diagnostics = mergeDiagnostics(collectedDiagnostics, parseSASDiagnostics(result.Log, opts.IncludeNotes), opts.IncludeNotes)
	policy := opts.QCPolicy
	if policy == "" {
		policy = qcPolicyErrors
	}
	gate := evaluateComputeGate(result.State, result.Diagnostics, result.Evidence.Log, result.JobConditionKnown, result.JobConditionCode, policy)
	result.Status = gate.Status
	result.QC = gate.QC
	if result.QC.Status == qcFailed || (result.Status != statusSucceeded && result.Status != statusWarning) {
		if result.Status == statusWarning {
			result.Warnings = append(result.Warnings, "SAS log or remote job reports warnings")
		}
		return result, fmt.Errorf("compute step %s finished with status %s (QC %s)", job.ID, result.Status, result.QC.Status)
	}
	return result, nil
}

type workflowRunner struct {
	client      *viya.Client
	ctx         context.Context
	cfg         cliConfig
	doc         workflowDocument
	userConfig  workflowUserConfig
	contextID   string
	sessionName string
	sessionID   string
	sessionMode string
	maxParallel int
	artifactDir string
	qcPolicy    string
	registry    *workflowSessionRegistry
}

func (r workflowRunner) run(ctx context.Context, nodes []workflowNode) ([]workflowNodeResult, error) {
	results := make([]workflowNodeResult, 0, len(nodes))
	for _, node := range nodes {
		switch n := node.(type) {
		case workflowStepNode:
			sessionID, err := r.stepSessionID(ctx, n.Step)
			if err != nil {
				stepResult := workflowNodeResult{Kind: "step", Name: stepDisplayName(n.Step, 0), File: n.Step.File, Error: err.Error()}
				results = append(results, stepResult)
				return results, err
			}
			stepResult, err := r.runStep(ctx, n.Step, sessionID)
			results = append(results, stepResult)
			if err != nil {
				return results, err
			}
		case workflowParallelNode:
			parallelResult, err := r.runParallelGroup(ctx, n)
			results = append(results, parallelResult)
			if err != nil {
				return results, err
			}
		default:
			return results, fmt.Errorf("unsupported workflow node %T", node)
		}
	}
	return results, nil
}

// stepSessionID picks the session for one serial step. auto keeps serial steps
// in the shared workflow session; isolated gives each step a fresh session.
func (r workflowRunner) stepSessionID(ctx context.Context, step workflowStep) (string, error) {
	mode := effectiveWorkflowSessionMode(r.sessionMode, step.SessionMode, workflowSessionShared)
	if mode != workflowSessionIsolated {
		return r.sessionID, nil
	}
	info, err := r.registry.create(ctx, r.contextID, r.registry.nextName(r.sessionName), "step", workflowSessionEnvironment(r.userConfig))
	if err != nil {
		return "", err
	}
	return info.ID, nil
}

func (r workflowRunner) runParallelGroup(ctx context.Context, node workflowParallelNode) (workflowNodeResult, error) {
	groupMode := effectiveWorkflowSessionMode(r.sessionMode, node.SessionMode, workflowSessionIsolated)
	maxParallel := node.MaxParallel
	if maxParallel <= 0 {
		maxParallel = r.maxParallel
	}
	if maxParallel <= 0 {
		maxParallel = defaultWorkflowMaxParallel
	}
	result := workflowNodeResult{Kind: "parallel"}

	// A shared group must run one item at a time: concurrent jobs in one Compute
	// session would interleave WORK tables and macro state.
	if groupMode == workflowSessionShared {
		if maxParallel > 1 {
			result.Warnings = append(result.Warnings, "session mode shared serializes this parallel group; maxParallel is ignored")
		}
		for _, step := range node.Steps {
			stepResult, err := r.runStep(ctx, step, r.sessionID)
			result.Children = append(result.Children, stepResult)
			if err != nil {
				result.Error = err.Error()
				return result, err
			}
		}
		return result, nil
	}

	groupCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]workflowNodeResult, len(node.Steps))
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error

	for i, step := range node.Steps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-groupCtx.Done():
				results[i] = workflowNodeResult{Kind: "step", Name: stepDisplayName(step, i), Error: groupCtx.Err().Error()}
				return
			}
			defer func() { <-sem }()

			sessionInfo, err := r.registry.create(groupCtx, r.contextID, r.registry.nextName(r.sessionName), "parallel", workflowSessionEnvironment(r.userConfig))
			if err != nil {
				results[i] = workflowNodeResult{Kind: "step", Name: stepDisplayName(step, i), Error: err.Error()}
				once.Do(func() {
					firstErr = err
					cancel()
				})
				return
			}

			stepResult, err := r.runStep(groupCtx, step, sessionInfo.ID)
			results[i] = stepResult
			if err != nil {
				once.Do(func() {
					firstErr = err
					cancel()
				})
			}
		}()
	}

	wg.Wait()
	result.Children = results
	if firstErr != nil {
		result.Error = firstErr.Error()
	}
	return result, firstErr
}

func (r workflowRunner) runStep(ctx context.Context, step workflowStep, sessionID string) (workflowNodeResult, error) {
	resolvedFile := ""
	content := ""
	if step.File != "" {
		var err error
		resolvedFile, err = resolveWorkflowPath(r.doc.Dir, step.File)
		if err != nil {
			return workflowNodeResult{Kind: "step", Name: stepDisplayName(step, 0), File: step.File, Error: err.Error()}, err
		}
		fileContent, err := os.ReadFile(resolvedFile)
		if err != nil {
			return workflowNodeResult{Kind: "step", Name: stepDisplayName(step, 0), File: step.File, Path: resolvedFile, Error: err.Error()}, err
		}
		content = string(fileContent)
	}

	jobCode, err := buildWorkflowJobCode(r.userConfig, step, content, r.doc, resolvedFile)
	if err != nil {
		return workflowNodeResult{Kind: "step", Name: stepDisplayName(step, 0), File: step.File, Path: resolvedFile, Error: err.Error()}, err
	}
	jobReq := viya.CreateComputeJobRequest{
		Version:   3,
		Name:      stepDisplayName(step, 0),
		Code:      splitCodeLines(jobCode),
		Variables: workflowVariables(r.doc, step, resolvedFile),
	}

	includeOutput := workflowIncludeOutput(r.cfg, r.doc.Config.Defaults.IncludeOutput)
	if r.artifactDir != "" || r.qcPolicy != qcPolicyOff || step.Log != "" || step.Listing != "" {
		includeOutput = true
	}
	if step.Log != "" || step.Listing != "" {
		includeOutput = true
	}
	qcPolicy, err := normalizeQCPolicy(r.qcPolicy, false)
	if err != nil {
		return workflowNodeResult{Kind: "step", Name: stepDisplayName(step, 0), File: step.File, Path: resolvedFile, Error: err.Error()}, err
	}
	result, err := runComputeJob(ctx, r.client, sessionID, jobReq, computeJobOptions{IncludeOutput: includeOutput, PollInterval: r.cfg.PollInterval, QCPolicy: qcPolicy})
	stepResult := workflowNodeResult{
		Kind:              "step",
		Name:              stepDisplayName(step, 0),
		File:              step.File,
		Path:              resolvedFile,
		SessionID:         sessionID,
		JobID:             result.JobID,
		State:             result.State,
		Status:            result.Status,
		JobConditionCode:  result.JobConditionCode,
		JobConditionKnown: result.JobConditionKnown,
		QC:                result.QC,
		Evidence:          result.Evidence,
		Diagnostics:       result.Diagnostics,
		Warnings:          append([]string(nil), result.Warnings...),
		Program:           jobCode,
		LogText:           result.Log,
		ListingText:       result.Listing,
	}
	if err != nil {
		stepResult.Error = err.Error()
		return stepResult, err
	}

	if step.Log != "" {
		if result.Evidence.Log.Status != evidenceComplete || result.Log == "" {
			err = fmt.Errorf("declared log artifact %s was not collected: log evidence is %s", step.Log, result.Evidence.Log.Status)
			stepResult.Error = err.Error()
			return stepResult, err
		}
		logPath, writeErr := writeWorkflowArtifactWithin(r.doc.Dir, step.Log, result.Log)
		if writeErr != nil {
			stepResult.Warnings = append(stepResult.Warnings, fmt.Sprintf("write log: %v", writeErr))
			stepResult.Error = writeErr.Error()
			return stepResult, writeErr
		}
		stepResult.LogPath = logPath
	}
	if step.Listing != "" {
		if result.Evidence.Listing.Status != evidenceComplete || result.Listing == "" {
			err = fmt.Errorf("declared listing artifact %s was not collected: listing evidence is %s", step.Listing, result.Evidence.Listing.Status)
			stepResult.Error = err.Error()
			return stepResult, err
		}
		listingPath, writeErr := writeWorkflowArtifactWithin(r.doc.Dir, step.Listing, result.Listing)
		if writeErr != nil {
			stepResult.Warnings = append(stepResult.Warnings, fmt.Sprintf("write listing: %v", writeErr))
			stepResult.Error = writeErr.Error()
			return stepResult, writeErr
		}
		stepResult.ListingPath = listingPath
	}
	return stepResult, nil
}

func workflowIncludeOutput(cfg cliConfig, defaultValue *bool) bool {
	if cfg.IncludeOutput {
		return true
	}
	if defaultValue != nil {
		return *defaultValue
	}
	return false
}

func workflowVariables(doc workflowDocument, step workflowStep, resolvedFile string) map[string]any {
	vars := map[string]any{
		"WORKFLOW_FILE":         doc.Path,
		"WORKFLOW_DIR":          doc.Dir,
		"WORKFLOW_NAME":         doc.Config.Name,
		"WORKFLOW_STEP_NAME":    stepDisplayName(step, 0),
		"WORKFLOW_STEP_FILE":    step.File,
		"WORKFLOW_STEP_PATH":    resolvedFile,
		"WORKFLOW_STEP_LOG":     step.Log,
		"WORKFLOW_STEP_LISTING": step.Listing,
	}
	if resolvedFile != "" {
		vars["_SASPROGRAMFILE"] = resolvedFile
		vars["_SASPROGRAMDIR"] = filepath.Dir(resolvedFile)
	}
	for key, value := range doc.User.Variables {
		vars[key] = value
	}
	for key, value := range step.Variables {
		vars[key] = value
	}
	return vars
}

func buildWorkflowJobCode(user workflowUserConfig, step workflowStep, fileContent string, doc workflowDocument, resolvedFile string) (string, error) {
	return wrapWorkflowCode(user, step, fileContent, doc, resolvedFile)
}

func writeWorkflowMacroVars(builder *strings.Builder, vars map[string]any) error {
	keys := slices.Sorted(maps.Keys(vars))
	for _, key := range keys {
		if !isValidSASMacroName(key) {
			return fmt.Errorf("workflow variable %q must be a valid SAS macro variable name", key)
		}
		value := vars[key]
		builder.WriteString("%let ")
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(sasQuotedString(fmt.Sprint(value)))
		builder.WriteString(";\n")
	}
	return nil
}

func wrapWorkflowCode(user workflowUserConfig, step workflowStep, fileContent string, doc workflowDocument, resolvedFile string) (string, error) {
	var builder strings.Builder
	if err := writeWorkflowMacroVars(&builder, workflowVariables(doc, step, resolvedFile)); err != nil {
		return "", err
	}
	appendWorkflowSnippet(&builder, user.PreCode)
	appendWorkflowSnippet(&builder, step.Code)
	appendWorkflowSnippet(&builder, fileContent)
	appendWorkflowSnippet(&builder, user.PostCode)
	return builder.String(), nil
}

func appendWorkflowSnippet(builder *strings.Builder, code string) {
	code = strings.TrimSpace(code)
	if code == "" {
		return
	}
	builder.WriteString(code)
	if !strings.HasSuffix(code, "\n") {
		builder.WriteString("\n")
	}
}

func sasQuotedString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func workflowDisplayName(step workflowStep, index int) string {
	if strings.TrimSpace(step.Name) != "" {
		return step.Name
	}
	if base := filepath.Base(step.File); base != "." && base != string(filepath.Separator) {
		return base
	}
	return fmt.Sprintf("step-%d", index+1)
}

func stepDisplayName(step workflowStep, index int) string {
	return workflowDisplayName(step, index)
}

func resolveWorkflowContext(ctx context.Context, client *viya.Client, cfg cliConfig, doc workflowDocument, overrides workflowFlagOverrides) (string, string, error) {
	id, idSource := firstWorkflowContextValue(
		workflowContextCandidate{value: doc.Config.Defaults.ContextID, source: "workflow"},
		workflowContextCandidate{value: doc.User.ContextID, source: "user"},
		workflowContextCandidate{value: cfg.ContextID, source: cfg.ContextIDSource},
	)
	name, nameSource := firstWorkflowContextValue(
		workflowContextCandidate{value: doc.Config.Defaults.ContextName, source: "workflow"},
		workflowContextCandidate{value: doc.User.ContextName, source: "user"},
		workflowContextCandidate{value: cfg.ContextName, source: cfg.ContextNameSource},
	)
	selection := contextSelection{ID: id, Name: name, IDSource: idSource, NameSource: nameSource}
	if overrides.contextID && cfg.ContextID != "" {
		selection.ID = cfg.ContextID
		selection.IDSource = "cli"
		selection.IDExplicit = true
	}
	if overrides.contextName && cfg.ContextName != "" {
		selection.Name = cfg.ContextName
		selection.NameSource = "cli"
		selection.NameExplicit = true
	}
	resolved, err := resolveComputeContext(ctx, client, selection)
	if err != nil {
		return resolved.ID, resolved.Name, err
	}
	return resolved.ID, resolved.Name, nil
}

type workflowContextCandidate struct {
	value  string
	source string
}

func firstWorkflowContextValue(candidates ...workflowContextCandidate) (string, string) {
	for _, candidate := range candidates {
		if candidate.value != "" {
			return candidate.value, candidate.source
		}
	}
	return "", ""
}

func loadWorkflowDocument(path string) (workflowDocument, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return workflowDocument{}, err
	}

	var raw yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&raw); err != nil {
		return workflowDocument{}, fmt.Errorf("decode workflow file %q: %w", path, err)
	}
	root, err := workflowMappingNode(&raw)
	if err != nil {
		return workflowDocument{}, fmt.Errorf("parse workflow file %q: %w", path, err)
	}

	config, err := parseWorkflowProjectConfig(root)
	if err != nil {
		return workflowDocument{}, fmt.Errorf("parse workflow file %q: %w", path, err)
	}

	stepsNode := workflowMappingValue(root, "steps")
	nodes, err := parseWorkflowNodes(stepsNode)
	if err != nil {
		return workflowDocument{}, fmt.Errorf("parse workflow file %q: %w", path, err)
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	return workflowDocument{
		Path:        absPath,
		Dir:         filepath.Dir(absPath),
		Raw:         content,
		Config:      config,
		Nodes:       nodes,
		MaxParallel: config.MaxParallel,
	}, nil
}

func loadWorkflowUserConfig(_ cliConfig, override string) (workflowUserConfig, error) {
	if override != "" {
		content, err := os.ReadFile(override)
		if err != nil {
			return workflowUserConfig{}, err
		}
		return parseWorkflowUserConfig(override, content)
	}

	home, _ := os.UserHomeDir()
	baseDir := ""
	if home != "" {
		baseDir = filepath.Join(home, ".viya-cli")
	}
	if baseDir == "" {
		return workflowUserConfig{}, nil
	}
	for _, candidate := range []string{
		filepath.Join(baseDir, "workflow.json"),
		filepath.Join(baseDir, "workflow.yaml"),
		filepath.Join(baseDir, "workflow.yml"),
	} {
		content, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		return parseWorkflowUserConfig(candidate, content)
	}
	return workflowUserConfig{}, nil
}

func parseWorkflowUserConfig(path string, content []byte) (workflowUserConfig, error) {
	var raw yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&raw); err != nil {
		return workflowUserConfig{}, fmt.Errorf("decode workflow user config %q: %w", path, err)
	}
	root, err := workflowMappingNode(&raw)
	if err != nil {
		return workflowUserConfig{}, fmt.Errorf("parse workflow user config %q: %w", path, err)
	}
	if err := workflowRequireOnlyKnownKeys(root, path, workflowAllowedUserConfigKeys()); err != nil {
		return workflowUserConfig{}, err
	}
	vars, err := workflowStringMap(workflowMappingValue(root, "variables"), path, "variables")
	if err != nil {
		return workflowUserConfig{}, err
	}
	contextID, err := workflowStringValue(root, path, "contextId", "context_id", "computeContextId")
	if err != nil {
		return workflowUserConfig{}, err
	}
	contextName, err := workflowStringValue(root, path, "contextName", "context_name", "computeContextName")
	if err != nil {
		return workflowUserConfig{}, err
	}
	autoexec, err := workflowStringValue(root, path, "autoexec")
	if err != nil {
		return workflowUserConfig{}, err
	}
	preCode, err := workflowStringValue(root, path, "preCode", "pre_code")
	if err != nil {
		return workflowUserConfig{}, err
	}
	postCode, err := workflowStringValue(root, path, "postCode", "post_code")
	if err != nil {
		return workflowUserConfig{}, err
	}
	return workflowUserConfig{
		ContextID:   contextID,
		ContextName: contextName,
		Autoexec:    autoexec,
		PreCode:     preCode,
		PostCode:    postCode,
		Variables:   vars,
	}, nil
}

func parseWorkflowProjectConfig(root *yaml.Node) (workflowProjectConfig, error) {
	if err := workflowRequireOnlyKnownKeys(root, "workflow", workflowAllowedProjectConfigKeys()); err != nil {
		return workflowProjectConfig{}, err
	}
	if versionNode := workflowMappingValue(root, "version"); versionNode != nil {
		version, err := workflowIntValue(versionNode, "version")
		if err != nil {
			return workflowProjectConfig{}, err
		}
		if version != 1 {
			return workflowProjectConfig{}, fmt.Errorf("unsupported workflow version %d: only version 1 is supported", version)
		}
	}
	stepsNode := workflowMappingValue(root, "steps")
	if stepsNode == nil {
		return workflowProjectConfig{}, fmt.Errorf("steps are required")
	}
	if stepsNode.Kind != yaml.SequenceNode {
		return workflowProjectConfig{}, fmt.Errorf("steps must be an array")
	}
	if len(stepsNode.Content) == 0 {
		return workflowProjectConfig{}, fmt.Errorf("steps must contain at least one item")
	}

	defaultsNode := workflowMappingValue(root, "defaults")
	if defaultsNode != nil {
		if defaultsNode.Kind != yaml.MappingNode {
			return workflowProjectConfig{}, fmt.Errorf("defaults must be an object")
		}
		if err := workflowRequireOnlyKnownKeys(defaultsNode, "defaults", workflowAllowedProjectDefaultsKeys()); err != nil {
			return workflowProjectConfig{}, err
		}
	}

	name, err := workflowStringValue(root, "workflow", "name")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	contextID, err := workflowStringValue(root, "workflow", "contextId", "context_id", "computeContextId")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	if contextID == "" {
		contextID, err = workflowStringValue(defaultsNode, "defaults", "contextId", "context_id", "computeContextId")
		if err != nil {
			return workflowProjectConfig{}, err
		}
	}
	contextName, err := workflowStringValue(root, "workflow", "contextName", "context_name", "computeContextName")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	if contextName == "" {
		contextName, err = workflowStringValue(defaultsNode, "defaults", "contextName", "context_name", "computeContextName")
		if err != nil {
			return workflowProjectConfig{}, err
		}
	}
	includeOutput, err := firstBoolValue(root, defaultsNode, "includeOutput", "include_output")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	keepSession, err := firstBoolValue(root, defaultsNode, "keepSession", "keep_session")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	sessionMode, err := firstStringValue(root, defaultsNode, "sessionMode", "session_mode")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	sessionMode, err = normalizeWorkflowSessionMode(sessionMode)
	if err != nil {
		return workflowProjectConfig{}, err
	}
	config := workflowProjectConfig{
		Version:     1,
		Name:        name,
		MaxParallel: defaultWorkflowMaxParallel,
		SessionMode: sessionMode,
		Defaults: workflowProjectDefaults{
			ContextID:     contextID,
			ContextName:   contextName,
			SessionMode:   sessionMode,
			IncludeOutput: includeOutput,
			KeepSession:   keepSession,
		},
	}
	if maxParallelNode := workflowMappingValue(root, "maxParallel"); maxParallelNode != nil {
		maxParallel, err := workflowIntValue(maxParallelNode, "maxParallel")
		if err != nil {
			return workflowProjectConfig{}, err
		}
		if maxParallel < 1 {
			return workflowProjectConfig{}, fmt.Errorf("maxParallel must be at least 1")
		}
		config.MaxParallel = maxParallel
	} else if maxParallelNode = workflowMappingValue(root, "max_parallel"); maxParallelNode != nil {
		maxParallel, err := workflowIntValue(maxParallelNode, "max_parallel")
		if err != nil {
			return workflowProjectConfig{}, err
		}
		if maxParallel < 1 {
			return workflowProjectConfig{}, fmt.Errorf("max_parallel must be at least 1")
		}
		config.MaxParallel = maxParallel
	}
	outputs, err := workflowStringList(root, "workflow", "outputs")
	if err != nil {
		return workflowProjectConfig{}, err
	}
	config.Outputs = outputs
	return config, nil
}

func workflowStringList(root *yaml.Node, context string, key string) ([]string, error) {
	node := workflowMappingValue(root, key)
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s %s must be an array of strings", context, key)
	}
	values := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return nil, fmt.Errorf("%s %s entries must be strings", context, key)
		}
		values = append(values, strings.TrimSpace(item.Value))
	}
	return values, nil
}

func parseWorkflowNodes(node *yaml.Node) ([]workflowNode, error) {
	if node == nil {
		return nil, fmt.Errorf("steps are required")
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("steps must be an array")
	}
	if len(node.Content) == 0 {
		return nil, fmt.Errorf("steps must contain at least one item")
	}
	result := make([]workflowNode, 0, len(node.Content))
	for _, item := range node.Content {
		switch item.Kind {
		case yaml.MappingNode:
			if workflowMappingValue(item, "parallel") != nil {
				parallel, err := parseWorkflowParallelObject(item)
				if err != nil {
					return nil, err
				}
				result = append(result, parallel)
				continue
			}
			step, err := parseWorkflowStep(item)
			if err != nil {
				return nil, err
			}
			result = append(result, workflowStepNode{Step: step})
		case yaml.SequenceNode:
			parallel, err := parseWorkflowParallelArray(item)
			if err != nil {
				return nil, err
			}
			result = append(result, parallel)
		default:
			return nil, fmt.Errorf("workflow steps must be objects or nested arrays, got %s", yamlKindName(item.Kind))
		}
	}
	return result, nil
}

func parseWorkflowParallelArray(node *yaml.Node) (workflowParallelNode, error) {
	steps, err := parseWorkflowParallelSteps(node)
	if err != nil {
		return workflowParallelNode{}, err
	}
	return workflowParallelNode{Steps: steps}, nil
}

func parseWorkflowParallelObject(node *yaml.Node) (workflowParallelNode, error) {
	if err := workflowRequireOnlyKnownKeys(node, "parallel workflow group", map[string]struct{}{"parallel": {}}); err != nil {
		return workflowParallelNode{}, err
	}
	groupNode := workflowMappingValue(node, "parallel")
	if groupNode == nil || groupNode.Kind != yaml.MappingNode {
		return workflowParallelNode{}, fmt.Errorf("parallel must be an object with a steps array")
	}
	if err := workflowRequireOnlyKnownKeys(groupNode, "parallel", workflowAllowedParallelKeys()); err != nil {
		return workflowParallelNode{}, err
	}
	steps, err := parseWorkflowParallelSteps(workflowMappingValue(groupNode, "steps"))
	if err != nil {
		return workflowParallelNode{}, err
	}
	group := workflowParallelNode{Steps: steps}

	if maxParallelNode := firstMappingValue(groupNode, "maxParallel", "max_parallel"); maxParallelNode != nil {
		maxParallel, err := workflowIntValue(maxParallelNode, "maxParallel")
		if err != nil {
			return workflowParallelNode{}, err
		}
		if maxParallel < 1 {
			return workflowParallelNode{}, fmt.Errorf("maxParallel must be at least 1")
		}
		group.MaxParallel = maxParallel
	}
	sessionMode, err := workflowStringValue(groupNode, "parallel", "sessionMode", "session_mode")
	if err != nil {
		return workflowParallelNode{}, err
	}
	group.SessionMode, err = parseWorkflowSessionModeOverride(sessionMode)
	if err != nil {
		return workflowParallelNode{}, err
	}
	if group.SessionMode == workflowSessionShared && group.MaxParallel > 1 {
		return workflowParallelNode{}, fmt.Errorf("a parallel group with sessionMode shared must use maxParallel 1")
	}
	return group, nil
}

func parseWorkflowParallelSteps(node *yaml.Node) ([]workflowStep, error) {
	if node == nil {
		return nil, fmt.Errorf("parallel workflow group must not be empty")
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("parallel workflow groups must be arrays")
	}
	if len(node.Content) == 0 {
		return nil, fmt.Errorf("parallel workflow group must contain at least one step")
	}
	result := make([]workflowStep, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("parallel workflow groups must contain step objects, got %s", yamlKindName(item.Kind))
		}
		step, err := parseWorkflowStep(item)
		if err != nil {
			return nil, err
		}
		if step.SessionMode != "" {
			return nil, fmt.Errorf("parallel work item %q must not set sessionMode; set it on the parallel group instead", stepDisplayName(step, 0))
		}
		result = append(result, step)
	}
	return result, nil
}

func parseWorkflowStep(node *yaml.Node) (workflowStep, error) {
	if node == nil {
		return workflowStep{}, fmt.Errorf("workflow step must not be empty")
	}
	if node.Kind != yaml.MappingNode {
		return workflowStep{}, fmt.Errorf("workflow step must be an object")
	}
	if err := workflowRequireOnlyKnownKeys(node, "workflow step", workflowAllowedStepKeys()); err != nil {
		return workflowStep{}, err
	}
	variables, err := workflowStringMap(workflowMappingValue(node, "variables"), "workflow step", "variables")
	if err != nil {
		return workflowStep{}, err
	}
	name, err := workflowStringValue(node, "workflow step", "name", "id")
	if err != nil {
		return workflowStep{}, err
	}
	file, err := workflowStringValue(node, "workflow step", "file", "work", "path")
	if err != nil {
		return workflowStep{}, err
	}
	code, err := workflowStringValue(node, "workflow step", "code")
	if err != nil {
		return workflowStep{}, err
	}
	logPath, err := workflowStringValue(node, "workflow step", "log")
	if err != nil {
		return workflowStep{}, err
	}
	listingPath, err := workflowStringValue(node, "workflow step", "listing")
	if err != nil {
		return workflowStep{}, err
	}
	sessionMode, err := workflowStringValue(node, "workflow step", "sessionMode", "session_mode")
	if err != nil {
		return workflowStep{}, err
	}
	sessionMode, err = parseWorkflowSessionModeOverride(sessionMode)
	if err != nil {
		return workflowStep{}, err
	}
	step := workflowStep{
		Name:        name,
		File:        file,
		Code:        code,
		Log:         logPath,
		Listing:     listingPath,
		SessionMode: sessionMode,
		Variables:   variables,
	}
	if step.File == "" && strings.TrimSpace(step.Code) == "" {
		return workflowStep{}, fmt.Errorf("workflow step must define either file or code")
	}
	if step.Name == "" && step.File != "" {
		step.Name = filepath.Base(step.File)
	}
	return step, nil
}

func workflowAllowedProjectConfigKeys() map[string]struct{} {
	return map[string]struct{}{
		"$schema":            {},
		"version":            {},
		"name":               {},
		"maxParallel":        {},
		"max_parallel":       {},
		"sessionMode":        {},
		"session_mode":       {},
		"contextId":          {},
		"context_id":         {},
		"computeContextId":   {},
		"contextName":        {},
		"context_name":       {},
		"computeContextName": {},
		"includeOutput":      {},
		"include_output":     {},
		"keepSession":        {},
		"keep_session":       {},
		"outputs":            {},
		"defaults":           {},
		"steps":              {},
	}
}

func workflowAllowedProjectDefaultsKeys() map[string]struct{} {
	return map[string]struct{}{
		"contextId":          {},
		"context_id":         {},
		"computeContextId":   {},
		"contextName":        {},
		"context_name":       {},
		"computeContextName": {},
		"sessionMode":        {},
		"session_mode":       {},
		"includeOutput":      {},
		"include_output":     {},
		"keepSession":        {},
		"keep_session":       {},
	}
}

func workflowAllowedStepKeys() map[string]struct{} {
	return map[string]struct{}{
		"id":           {},
		"name":         {},
		"file":         {},
		"work":         {},
		"path":         {},
		"code":         {},
		"log":          {},
		"listing":      {},
		"sessionMode":  {},
		"session_mode": {},
		"variables":    {},
	}
}

func workflowAllowedParallelKeys() map[string]struct{} {
	return map[string]struct{}{
		"steps":        {},
		"maxParallel":  {},
		"max_parallel": {},
		"sessionMode":  {},
		"session_mode": {},
	}
}

func workflowAllowedUserConfigKeys() map[string]struct{} {
	return map[string]struct{}{
		"$schema":            {},
		"contextId":          {},
		"context_id":         {},
		"computeContextId":   {},
		"contextName":        {},
		"context_name":       {},
		"computeContextName": {},
		"autoexec":           {},
		"preCode":            {},
		"pre_code":           {},
		"postCode":           {},
		"post_code":          {},
		"variables":          {},
	}
}

func workflowRequireOnlyKnownKeys(node *yaml.Node, label string, allowed map[string]struct{}) error {
	if node == nil {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("%s must be an object", label)
	}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i]
		if _, ok := allowed[key.Value]; !ok {
			return fmt.Errorf("%s contains unknown field %q", label, key.Value)
		}
	}
	return nil
}

func workflowMappingNode(node *yaml.Node) (*yaml.Node, error) {
	if node == nil {
		return nil, fmt.Errorf("workflow file is empty")
	}
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return nil, fmt.Errorf("workflow file is empty")
		}
		node = node.Content[0]
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("workflow file must be a mapping object")
	}
	return node, nil
}

func workflowMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func workflowStringValue(node *yaml.Node, label string, keys ...string) (string, error) {
	for _, key := range keys {
		valueNode := workflowMappingValue(node, key)
		if valueNode == nil {
			continue
		}
		if valueNode.Kind != yaml.ScalarNode || valueNode.ShortTag() != "!!str" {
			return "", fmt.Errorf("%s.%s must be a string", label, key)
		}
		var text string
		if err := valueNode.Decode(&text); err != nil {
			return "", fmt.Errorf("%s.%s must be a string: %w", label, key, err)
		}
		if text != "" {
			return text, nil
		}
	}
	return "", nil
}

func workflowIntValue(node *yaml.Node, field string) (int, error) {
	var value int
	if err := node.Decode(&value); err != nil {
		return 0, fmt.Errorf("%s must be an integer", field)
	}
	return value, nil
}

func firstBoolValue(root *yaml.Node, fallback *yaml.Node, keys ...string) (*bool, error) {
	if value, err := workflowBoolValue(root, "workflow", keys...); value != nil || err != nil {
		return value, err
	}
	return workflowBoolValue(fallback, "defaults", keys...)
}

func firstStringValue(root *yaml.Node, fallback *yaml.Node, keys ...string) (string, error) {
	value, err := workflowStringValue(root, "workflow", keys...)
	if value != "" || err != nil {
		return value, err
	}
	return workflowStringValue(fallback, "defaults", keys...)
}

func firstMappingValue(node *yaml.Node, keys ...string) *yaml.Node {
	for _, key := range keys {
		if value := workflowMappingValue(node, key); value != nil {
			return value
		}
	}
	return nil
}

func parseWorkflowSessionModeOverride(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	return normalizeWorkflowSessionMode(value)
}

func workflowBoolValue(node *yaml.Node, label string, keys ...string) (*bool, error) {
	for _, key := range keys {
		valueNode := workflowMappingValue(node, key)
		if valueNode == nil {
			continue
		}
		if valueNode.Kind != yaml.ScalarNode || valueNode.ShortTag() != "!!bool" {
			return nil, fmt.Errorf("%s.%s must be a boolean", label, key)
		}
		var value bool
		if err := valueNode.Decode(&value); err != nil {
			return nil, fmt.Errorf("%s.%s must be a boolean: %w", label, key, err)
		}
		return &value, nil
	}
	return nil, nil
}

func workflowStringMap(node *yaml.Node, label string, field string) (map[string]string, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s.%s must be an object", label, field)
	}
	result := make(map[string]string, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if !isValidSASMacroName(key) {
			return nil, fmt.Errorf("%s.%s[%s] must be a valid SAS macro variable name", label, field, key)
		}
		valueNode := node.Content[i+1]
		if valueNode.Kind != yaml.ScalarNode || valueNode.ShortTag() != "!!str" {
			return nil, fmt.Errorf("%s.%s[%s] must be a string", label, field, key)
		}
		var value string
		if err := valueNode.Decode(&value); err != nil {
			return nil, fmt.Errorf("%s.%s[%s] must be a string", label, field, key)
		}
		if value != "" {
			result[key] = value
		}
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

func isValidSASMacroName(name string) bool {
	if len(name) == 0 || len(name) > 32 {
		return false
	}
	if len(name) >= 3 && strings.EqualFold(name[:3], "SYS") {
		return false
	}
	for i, r := range name {
		if r > unicode.MaxASCII {
			return false
		}
		if i == 0 {
			if !(r == '_' || ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z')) {
				return false
			}
			continue
		}
		if !(r == '_' || ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z') || ('0' <= r && r <= '9')) {
			return false
		}
	}
	return true
}

func yamlKindName(kind yaml.Kind) string {
	switch kind {
	case yaml.DocumentNode:
		return "document"
	case yaml.MappingNode:
		return "mapping"
	case yaml.SequenceNode:
		return "sequence"
	case yaml.ScalarNode:
		return "scalar"
	case yaml.AliasNode:
		return "alias"
	default:
		return "unknown"
	}
}

func resolveWorkflowPath(baseDir, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	if filepath.IsAbs(path) {
		return path, nil
	}
	return filepath.Clean(filepath.Join(baseDir, path)), nil
}

func writeWorkflowArtifactWithin(root, path string, content string) (string, error) {
	resolved, err := resolveWithinRoot(root, path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o700); err != nil {
		return "", err
	}
	if err := writeFileExclusive(resolved, []byte(content), 0o600); err != nil {
		return "", err
	}
	return resolved, nil
}

func writeWorkflowArtifact(baseDir, path string, content string) (string, error) {
	resolved, err := resolveWorkflowPath(baseDir, path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(resolved, []byte(content), 0o644); err != nil {
		return "", err
	}
	return resolved, nil
}

func artifactRunID(artifact *artifactSession) string {
	if artifact == nil {
		return ""
	}
	return artifact.RunID
}

func aggregateWorkflowStatus(nodes []workflowNodeResult) string {
	status := ""
	observe := func(next string) {
		switch next {
		case statusFailed, statusCanceled, statusTimedOut:
			status = statusFailed
		case statusUnknown, "":
			if status != statusFailed {
				status = statusUnknown
			}
		case statusWarning:
			if status == "" || status == statusSucceeded {
				status = statusWarning
			}
		case statusAccepted:
			if status == "" {
				status = statusAccepted
			}
		case statusSucceeded:
			if status == "" {
				status = statusSucceeded
			}
		}
	}
	for _, node := range nodes {
		if node.Kind == "parallel" {
			observe(aggregateWorkflowStatus(node.Children))
			continue
		}
		observe(node.Status)
	}
	if status == "" {
		// A step that never ran (for example a canceled parallel branch) has no
		// execution status. It must not aggregate as success.
		return statusUnknown
	}
	return status
}

func aggregateWorkflowQC(nodes []workflowNodeResult) qcSummary {
	summary := qcSummary{Status: qcNotRun}
	policies := map[string]struct{}{}
	observe := func(child workflowNodeResult) {
		summary.Errors += child.QC.Errors
		summary.Warnings += child.QC.Warnings
		summary.Messages = append(summary.Messages, child.QC.Messages...)
		if child.Status == "" {
			// A branch that was skipped or canceled never produced a QC
			// result. This must not be summarized as a pass.
			if summary.Status != qcFailed {
				summary.Status = qcIncomplete
			}
			if child.Name != "" {
				summary.Messages = append(summary.Messages, "step "+child.Name+" did not run to a QC result")
			}
		}
		if child.QC.Policy != "" {
			policies[child.QC.Policy] = struct{}{}
		}
		switch child.QC.Status {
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
	}
	for _, node := range nodes {
		children := node.Children
		if node.Kind != "parallel" {
			children = []workflowNodeResult{node}
		}
		for _, child := range children {
			observe(child)
		}
	}
	switch len(policies) {
	case 0:
		summary.Policy = ""
	case 1:
		for policy := range policies {
			summary.Policy = policy
		}
	default:
		summary.Policy = "mixed"
	}
	return summary
}

func writeWorkflowFailure(w io.Writer, output string, result workflowRunResult) error {
	result.OK = false
	if result.SchemaVersion == 0 {
		result.SchemaVersion = cliResultSchemaVersion
	}
	if err := writeWorkflowOutput(w, output, result); err != nil {
		return err
	}
	return exitError{code: exitCodeFor(result.Phase)}
}

func writeWorkflowOutput(w io.Writer, output string, result workflowRunResult) error {
	output, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if output == "json" {
		return writeJSON(w, result)
	}
	return writeWorkflowText(w, result)
}

func writeWorkflowText(w io.Writer, result workflowRunResult) error {
	if !result.OK {
		if result.Error != "" {
			if _, err := fmt.Fprintf(w, "error: %s\n", result.Error); err != nil {
				return err
			}
		}
		return nil
	}
	if result.Name != "" {
		if _, err := fmt.Fprintf(w, "workflow: %s\n", result.Name); err != nil {
			return err
		}
	}
	if result.SessionID != "" {
		if _, err := fmt.Fprintf(w, "session: %s\n", result.SessionID); err != nil {
			return err
		}
	}
	if result.ContextName != "" {
		if _, err := fmt.Fprintf(w, "context: %s\n", result.ContextName); err != nil {
			return err
		}
	}
	for _, step := range result.Steps {
		if err := writeWorkflowNodeText(w, step, 0); err != nil {
			return err
		}
	}
	return nil
}

func writeWorkflowNodeText(w io.Writer, result workflowNodeResult, indent int) error {
	prefix := strings.Repeat("  ", indent)
	if result.Kind == "parallel" {
		if _, err := fmt.Fprintf(w, "%sparallel\n", prefix); err != nil {
			return err
		}
		for _, child := range result.Children {
			if err := writeWorkflowNodeText(w, child, indent+1); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := fmt.Fprintf(w, "%s- %s", prefix, result.Name); err != nil {
		return err
	}
	if result.State != "" {
		if _, err := fmt.Fprintf(w, " [%s]", result.State); err != nil {
			return err
		}
	}
	if result.Error != "" {
		if _, err := fmt.Fprintf(w, " error=%s", result.Error); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	return nil
}
