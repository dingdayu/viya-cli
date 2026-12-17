package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dingdayu/go-viya"
	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
)

const (
	planDeliverableVerified  = "verified"
	planDeliverableReference = "reference"
)

type planOutputResult struct {
	Name            string `json:"name"`
	Storage         string `json:"storage"`
	StorageRoot     string `json:"storageRoot,omitempty"`
	Path            string `json:"path"`
	DeclaredPath    string `json:"declaredPath,omitempty"`
	Role            string `json:"role,omitempty"`
	Verify          string `json:"verify"`
	Allocation      string `json:"allocation,omitempty"`
	Deliver         string `json:"deliver,omitempty"`
	Status          string `json:"status"`
	Source          string `json:"source,omitempty"`
	Verification    string `json:"verification,omitempty"`
	DeliveryStatus  string `json:"deliveryStatus,omitempty"`
	DeliveryPath    string `json:"deliveryPath,omitempty"`
	SourceSessionID string `json:"sourceSessionId,omitempty"`
	SourceJobID     string `json:"sourceJobId,omitempty"`
	ServerPath      string `json:"serverPath,omitempty"`
	LocalPath       string `json:"localPath,omitempty"`
	LocalMapped     bool   `json:"localMapped,omitempty"`
	HandoffReady    bool   `json:"handoffReady,omitempty"`
	Bytes           int64  `json:"bytes,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	RecoveredPath   string `json:"recoveredPath,omitempty"`
	Error           string `json:"error,omitempty"`
}

type planResolvedOutput struct {
	TaskID       string
	Name         string
	Storage      string
	StorageRoot  string
	DeclaredPath string
	Path         string
	ServerPath   string
	LocalPath    string
	LocalMapped  bool
	LocalError   string
	Role         string
	Verify       string
	Allocation   string
	Deliver      string
}

type planTaskResult struct {
	ID                string             `json:"id"`
	Name              string             `json:"name,omitempty"`
	Session           string             `json:"session,omitempty"`
	SessionMode       string             `json:"sessionMode"`
	Accepted          bool               `json:"accepted"`
	JobID             string             `json:"jobId,omitempty"`
	State             string             `json:"state,omitempty"`
	Status            string             `json:"status"`
	SubmissionStatus  string             `json:"submissionStatus,omitempty"`
	ExecutionStatus   string             `json:"executionStatus,omitempty"`
	LogGateStatus     string             `json:"logGateStatus,omitempty"`
	ArtifactStatus    string             `json:"artifactStatus,omitempty"`
	JobConditionCode  int                `json:"jobConditionCode"`
	JobConditionKnown bool               `json:"jobConditionKnown"`
	SYSCC             *int               `json:"syscc,omitempty"`
	QC                qcSummary          `json:"qc"`
	Evidence          evidenceBundle     `json:"evidence"`
	Diagnostics       []sasDiagnostic    `json:"diagnostics,omitempty"`
	ProgramSource     string             `json:"programSource"`
	ProgramFile       string             `json:"programFile,omitempty"`
	ProgramServerPath string             `json:"programServerPath,omitempty"`
	ProgramSHA256     string             `json:"programSha256,omitempty"`
	ProgramHashSource string             `json:"programHashSource,omitempty"`
	Source            *programSourceInfo `json:"source,omitempty"`
	Outputs           []planOutputResult `json:"outputs,omitempty"`
	BlockedBy         []string           `json:"blockedBy,omitempty"`
	BlockedInputs     []string           `json:"blockedInputs,omitempty"`
	NotTriggeredBy    []string           `json:"notTriggeredBy,omitempty"`
	Warnings          []string           `json:"warnings,omitempty"`
	Error             string             `json:"error,omitempty"`
	ErrorCode         string             `json:"errorCode,omitempty"`
	Phase             string             `json:"phase,omitempty"`
	RecoveredPath     string             `json:"recoveredPath,omitempty"`
	Log               string             `json:"log,omitempty"`
	Listing           string             `json:"listing,omitempty"`

	ProgramText string `json:"-"`
	LogText     string `json:"-"`
	ListingText string `json:"-"`
}

type planSessionInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role,omitempty"`
	Kept     bool   `json:"kept,omitempty"`
	External bool   `json:"external,omitempty"`
	Deleted  bool   `json:"deleted,omitempty"`
	Error    string `json:"error,omitempty"`
}

type planRunResult struct {
	SchemaVersion    int               `json:"schemaVersion"`
	OK               bool              `json:"ok"`
	Kind             string            `json:"kind"`
	Name             string            `json:"name,omitempty"`
	RunID            string            `json:"runId,omitempty"`
	SubmissionStatus string            `json:"submissionStatus,omitempty"`
	File             string            `json:"file,omitempty"`
	PlanSHA256       string            `json:"planSha256,omitempty"`
	Project          string            `json:"project,omitempty"`
	Review           *planReviewResult `json:"review,omitempty"`
	Workflow         *workflowSummary  `json:"workflow,omitempty"`
	ContextID        string            `json:"contextId,omitempty"`
	ContextName      string            `json:"contextName,omitempty"`
	ContextSource    string            `json:"contextSource,omitempty"`
	Status           string            `json:"status,omitempty"`
	QC               qcSummary         `json:"qc"`
	Tasks            []planTaskResult  `json:"tasks"`
	Sessions         []planSessionInfo `json:"sessions,omitempty"`
	Deliverables     deliverableBundle `json:"deliverables"`
	ArtifactDir      string            `json:"artifactDir,omitempty"`
	RunRecord        string            `json:"runRecord,omitempty"`
	ArtifactError    string            `json:"artifactError,omitempty"`
	Warnings         []string          `json:"warnings,omitempty"`
	ErrorCode        string            `json:"errorCode,omitempty"`
	Phase            string            `json:"phase,omitempty"`
	Error            string            `json:"error,omitempty"`
	Resume           *resumeInfo       `json:"resume,omitempty"`
}

type planReviewResult struct {
	Required    bool   `json:"required"`
	Independent bool   `json:"independent,omitempty"`
	Source      string `json:"denominatorSource,omitempty"`
}

type planRunOptions struct {
	cfg           cliConfig
	file          string
	artifactDir   string
	mounts        []project.Mount
	maxParallel   int
	qc            string
	includeOutput bool
	keepSession   bool
	target        string
}

type planSessionRegistry struct {
	client   *viya.Client
	keep     bool
	mu       sync.Mutex
	seq      int
	sessions []planSessionInfo
}

func newPlanSessionRegistry(client *viya.Client, keep bool) *planSessionRegistry {
	return &planSessionRegistry{client: client, keep: keep}
}

func (r *planSessionRegistry) adopt(id, role string) planSessionInfo {
	info := planSessionInfo{ID: id, Role: role, Kept: true, External: true}
	r.mu.Lock()
	r.sessions = append(r.sessions, info)
	r.mu.Unlock()
	return info
}

func (r *planSessionRegistry) keepAll(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for index := range r.sessions {
		if r.sessions[index].External || r.sessions[index].Deleted {
			continue
		}
		r.sessions[index].Kept = true
		if r.sessions[index].Error == "" {
			r.sessions[index].Error = reason
		}
	}
}

func (r *planSessionRegistry) create(ctx context.Context, contextID, name, role string) (planSessionInfo, error) {
	session, err := r.client.CreateComputeSession(ctx, contextID, viya.CreateComputeSessionRequest{Version: 3, Name: name})
	if err != nil {
		return planSessionInfo{}, err
	}
	if strings.TrimSpace(session.ID) == "" {
		return planSessionInfo{}, fmt.Errorf("Compute service did not return a session ID for %q", name)
	}
	info := planSessionInfo{ID: session.ID, Name: session.Name, Role: role, Kept: r.keep}
	if info.Name == "" {
		info.Name = name
	}
	r.mu.Lock()
	r.sessions = append(r.sessions, info)
	r.mu.Unlock()
	return info, nil
}

func (r *planSessionRegistry) nextName(base string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	return fmt.Sprintf("%s-%d", base, r.seq)
}

func (r *planSessionRegistry) infos() []planSessionInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]planSessionInfo(nil), r.sessions...)
}

func (r *planSessionRegistry) cleanup() []string {
	sessions := r.infos()
	var warnings []string
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for index := range sessions {
		info := &sessions[index]
		if info.External || info.Kept || info.Deleted {
			continue
		}
		if err := r.client.DeleteComputeSession(cleanupCtx, info.ID); err != nil {
			info.Kept = true
			info.Error = err.Error()
			warnings = append(warnings, fmt.Sprintf("delete session %s: %v", info.ID, err))
			continue
		}
		info.Deleted = true
	}
	r.mu.Lock()
	r.sessions = sessions
	r.mu.Unlock()
	return warnings
}

type planRunner struct {
	client        *viya.Client
	ctx           context.Context
	cfg           cliConfig
	loaded        plan.Plan
	manifest      *project.Manifest
	mounts        project.MountSet
	contextID     string
	baseName      string
	maxParallel   int
	qcOverride    string
	projectQC     string
	includeOutput bool
	artifactDir   string
	runID         string
	recorder      *runRecorder
	registry      *planSessionRegistry
	outputs       map[string]map[string]planResolvedOutput
	storageRoots  map[string]string

	sessionMu     sync.Mutex
	shared        map[string]planSessionInfo
	locks         map[string]*sync.Mutex
	recordMu      sync.Mutex
	recordFailed  error
	outputLocks   map[string]*sync.Mutex
	outputLocksMu sync.Mutex
}

func runPlan(parent context.Context, ioStreams cliIO, opts planRunOptions) (planRunResult, error) {
	check, loaded, manifest, mounts, err := checkPlan(planCheckOptions{
		file:        opts.file,
		mounts:      opts.mounts,
		qc:          opts.qc,
		maxParallel: opts.maxParallel,
		target:      opts.target,
	})
	resultKind := check.Kind
	if resultKind == "" {
		resultKind = plan.Kind
	}
	failure := planRunResult{
		SchemaVersion:    cliResultSchemaVersion,
		Kind:             resultKind,
		Name:             check.Name,
		File:             check.File,
		PlanSHA256:       check.PlanSHA256,
		Workflow:         check.Workflow,
		Tasks:            []planTaskResult{},
		QC:               qcSummary{Policy: qcPolicyErrors, Status: qcNotRun},
		Deliverables:     newDeliverableBundle(),
		SubmissionStatus: submissionNotSubmitted,
	}
	if err != nil {
		failure.OK = false
		failure.Error = err.Error()
		failure.ErrorCode = "usage.invalid_plan"
		failure.Phase = "usage"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
	}
	if !check.OK {
		failure.Kind = loaded.Kind
		failure.OK = false
		failure.Error = "workflow preflight failed: " + planIssueMessages(check.Issues)
		failure.ErrorCode = "preflight.failed"
		failure.Phase = "preflight"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
	}
	if opts.qc != "" {
		if err := plan.ValidateQC(opts.qc); err != nil {
			failure.Error = err.Error()
			failure.ErrorCode = "usage.invalid_qc_policy"
			failure.Phase = "usage"
			return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
		}
	}

	projectQC := ""
	if manifest != nil {
		projectQC = manifest.Runs.Compute.QC
	}
	if opts.qc == "" && projectQC != "" {
		if err := plan.ValidateQC(projectQC); err != nil {
			failure.Error = "project run config: " + err.Error()
			failure.ErrorCode = "preflight.failed"
			failure.Phase = "preflight"
			return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
		}
	}
	projectContextID, projectContextName := "", ""
	if manifest != nil {
		projectContextID = manifest.Runs.Compute.ContextID
		projectContextName = manifest.Runs.Compute.ContextName
	}

	maxParallel := effectivePlanMaxParallel(loaded, opts.maxParallel)
	if maxParallel < 1 {
		maxParallel = 1
	}

	artifactDir := opts.artifactDir
	if strings.TrimSpace(artifactDir) == "" {
		name := sanitizeArtifactName(loaded.Name)
		if name == "" {
			name = "plan"
		}
		artifactDir = filepath.Join("artifacts", name+"-"+newRunID())
	}
	artifact, err := prepareArtifactDir(artifactDir)
	if err != nil {
		failure.Error = err.Error()
		failure.ErrorCode = "artifact.preflight_failed"
		failure.Phase = "artifacts"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 5)
	}
	defer artifact.Close()
	failure.RunID = artifact.RunID
	failure.ArtifactDir = artifact.Dir
	opts.artifactDir = artifact.Dir

	resolvedOutputs, outputMapErr := resolvePlanOutputs(loaded, manifest, mounts, artifact.RunID)
	if outputMapErr != nil {
		failure.Error = outputMapErr.Error()
		failure.ErrorCode = "preflight.failed"
		failure.Phase = "preflight"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
	}
	claimPaths := planEffectiveClaimPaths(resolvedOutputs)
	releaseClaims, claimErr := claimPlanOutputPaths(claimPaths)
	if claimErr != nil {
		failure.OK = false
		failure.Error = claimErr.Error()
		failure.ErrorCode = "preflight.output_claimed"
		failure.Phase = "preflight"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
	}
	defer releaseClaims()
	recorder, recordErr := newRunRecorder(artifact.Dir, loaded.Kind, artifact.RunID)
	if recordErr != nil {
		failure.Error = recordErr.Error()
		failure.ErrorCode = "record.failed"
		failure.Phase = "record"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 5)
	}
	failure.RunRecord = recorder.Path()
	_ = recorder.Update(func(record *runRecord) {
		record.Backend = "compute"
		record.Phase = "auth"
		record.ArtifactDir = artifact.Dir
		record.Source = runSource{
			Operation:     loaded.Kind,
			PlanPath:      loaded.Path,
			PlanSHA256:    failure.PlanSHA256,
			ProjectPath:   manifestPath(manifest),
			ProjectSHA256: projectContentSHA(manifest),
		}
		record.Tasks = planRecordTasks(loaded, resolvedOutputs)
		record.Outputs = planRecordOutputs(resolvedOutputs)
		if loaded.Kind == plan.Kind {
			record.WorkflowScope = &runRecordWorkflowScope{
				Target:             strings.TrimSpace(opts.target),
				SelectedSteps:      selectedTaskIDs(loaded.Tasks),
				AcceptanceRequired: effectiveWorkflowAcceptance(loaded),
				AcceptanceExplicit: loaded.AcceptanceExplicit || len(loaded.Acceptance) > 0,
			}
		}
	})

	client, ctx, cancel, cfg, err := newConfiguredClientContext(parent, opts.cfg)
	if err != nil {
		_ = recorder.Update(func(record *runRecord) {
			record.Phase = "auth"
			record.ErrorCode = "auth.failed"
			record.Error = err.Error()
		})
		failure.Error = err.Error()
		failure.ErrorCode = "auth.failed"
		failure.Phase = "auth"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 3)
	}
	defer cancel()
	failure.Warnings = append(failure.Warnings, cfg.Warnings...)
	_ = recorder.Update(func(record *runRecord) {
		record.Environment.Endpoint = normalizeEndpoint(cfg.BaseURL)
		record.Environment.Profile = cfg.Profile
		record.Environment.Backend = "compute"
		record.Phase = "context"
	})

	selection := contextSelection{
		ID:           cfg.ContextID,
		Name:         cfg.ContextName,
		IDSource:     cfg.ContextIDSource,
		NameSource:   cfg.ContextNameSource,
		IDExplicit:   cfg.ContextIDSet,
		NameExplicit: cfg.ContextNameSet,
	}
	if !cfg.ContextIDSet && !cfg.ContextNameSet {
		if projectContextID != "" {
			selection.ID = projectContextID
			selection.IDSource = "project"
		}
		if projectContextName != "" {
			selection.Name = projectContextName
			selection.NameSource = "project"
		}
	}
	selected, err := resolveComputeContext(ctx, client, selection)
	if err != nil {
		_ = recorder.Update(func(record *runRecord) {
			record.Phase = "context"
			record.ErrorCode = "context.resolve_failed"
			record.Error = err.Error()
		})
		failure.Error = err.Error()
		failure.ErrorCode = "context.resolve_failed"
		failure.Phase = "context"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, exitCodeFor("context"))
	}
	failure.ContextID = selected.ID
	failure.ContextName = selected.Name
	failure.ContextSource = selected.Source
	_ = recorder.Update(func(record *runRecord) {
		record.Environment.ContextID = selected.ID
		record.Environment.ContextName = selected.Name
		record.IDs.ContextID = selected.ID
		record.Phase = "execute"
	})
	if failure.ContextSource == "" {
		failure.ContextSource = "plan"
	}
	failure.Project = ""
	if manifest != nil {
		failure.Project = manifest.Path
		if manifest.Review.Required || manifest.Review.Independent {
			failure.Review = &planReviewResult{Required: manifest.Review.Required, Independent: manifest.Review.Independent, Source: manifest.Review.DenominatorSource}
		}
	}

	registry := newPlanSessionRegistry(client, cfg.KeepSession || opts.keepSession)
	runner := &planRunner{
		client:        client,
		ctx:           ctx,
		cfg:           cfg,
		loaded:        loaded,
		manifest:      manifest,
		mounts:        mounts,
		contextID:     selected.ID,
		baseName:      planSessionBaseName(loaded.Name),
		maxParallel:   maxParallel,
		qcOverride:    opts.qc,
		projectQC:     projectQC,
		includeOutput: cfg.IncludeOutput || opts.includeOutput,
		artifactDir:   opts.artifactDir,
		runID:         artifact.RunID,
		recorder:      recorder,
		registry:      registry,
		outputs:       resolvedOutputs,
		storageRoots:  projectStorageRoots(manifest),
		shared:        map[string]planSessionInfo{},
		locks:         map[string]*sync.Mutex{},
		outputLocks:   map[string]*sync.Mutex{},
	}
	graph, graphErr := plan.BuildGraph(loaded.Tasks)
	if graphErr != nil {
		failure.Error = graphErr.Error()
		failure.ErrorCode = "preflight.failed"
		failure.Phase = "preflight"
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 2)
	}

	byID := map[string]plan.Task{}
	for _, task := range loaded.Tasks {
		byID[task.ID] = task
	}
	results := map[string]planTaskResult{}
	for _, level := range graph.Levels {
		stopReason := ""
		if ctx.Err() != nil {
			stopReason = "local run stopped"
		}
		if err := runner.recordErr(); err != nil {
			stopReason = "run record could not be written: " + err.Error()
		}
		if stopReason != "" {
			for _, id := range level {
				results[id] = planTaskResult{ID: id, Name: byID[id].Name, Status: statusNotStarted, SessionMode: planTaskSessionMode(loaded, byID[id]), QC: qcSummary{Policy: effectivePlanQC(loaded, byID[id], opts.qc, projectQC), Status: qcNotRun}, Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}, Error: "not dispatched: " + stopReason, ErrorCode: "plan.not_dispatched"}
			}
			continue
		}
		pending := make([]plan.Task, 0, len(level))
		for _, id := range level {
			task := byID[id]
			blockedBy, notTriggeredBy := evaluateWorkflowConditions(task, results)
			var inputProblems []string
			if len(notTriggeredBy) == 0 {
				inputProblems = runner.inputBlockers(task, results)
			}
			if len(blockedBy) == 0 && len(notTriggeredBy) > 0 {
				results[id] = planTaskResult{
					ID:             id,
					Name:           task.Name,
					SessionMode:    planTaskSessionMode(loaded, task),
					Status:         statusSkipped,
					NotTriggeredBy: notTriggeredBy,
					QC:             qcSummary{Policy: effectivePlanQC(loaded, task, opts.qc, projectQC), Status: qcNotRun},
					Evidence:       evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
					Error:          "condition not triggered by design: " + strings.Join(notTriggeredBy, ", "),
					ErrorCode:      "workflow.condition_not_triggered",
				}
				continue
			}
			if len(blockedBy) > 0 || len(inputProblems) > 0 {
				blockedInputs := make([]string, 0, len(inputProblems))
				for _, problem := range inputProblems {
					blockedInputs = append(blockedInputs, problem)
				}
				messageParts := []string{}
				if len(blockedBy) > 0 {
					messageParts = append(messageParts, "blocked by "+strings.Join(blockedBy, ", "))
				}
				if len(blockedInputs) > 0 {
					messageParts = append(messageParts, "required input not satisfied: "+strings.Join(blockedInputs, "; "))
				}
				errorCode := "plan.blocked"
				switch {
				case len(blockedBy) > 0:
					errorCode = "workflow.condition_unmet"
				case len(blockedInputs) > 0:
					errorCode = "workflow.input_missing"
				}
				results[id] = planTaskResult{
					ID:            id,
					Name:          task.Name,
					SessionMode:   planTaskSessionMode(loaded, task),
					Status:        statusBlocked,
					BlockedBy:     blockedBy,
					BlockedInputs: blockedInputs,
					QC:            qcSummary{Policy: effectivePlanQC(loaded, task, opts.qc, projectQC), Status: qcNotRun},
					Evidence:      evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)},
					Error:         strings.Join(messageParts, "; "),
					ErrorCode:     errorCode,
				}
				continue
			}
			pending = append(pending, task)
		}
		priorResults := make(map[string]planTaskResult, len(results))
		for id, result := range results {
			priorResults[id] = result
		}

		sem := make(chan struct{}, runner.maxParallel)
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, task := range pending {
			wg.Add(1)
			go func(task plan.Task) {
				defer wg.Done()
				if ctx.Err() != nil {
					result := planTaskResult{ID: task.ID, Name: task.Name, Status: statusNotStarted, SessionMode: planTaskSessionMode(loaded, task), QC: qcSummary{Policy: effectivePlanQC(loaded, task, opts.qc, projectQC), Status: qcNotRun}, Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}, Error: "not dispatched: local run stopped"}
					mu.Lock()
					results[task.ID] = result
					mu.Unlock()
					return
				}
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					result := planTaskResult{ID: task.ID, Name: task.Name, Status: statusNotStarted, SessionMode: planTaskSessionMode(loaded, task), QC: qcSummary{Policy: effectivePlanQC(loaded, task, opts.qc, projectQC), Status: qcNotRun}, Evidence: evidenceBundle{Log: newEvidencePart(evidenceNotRequested), Listing: newEvidencePart(evidenceNotRequested)}, Error: "not dispatched: local run stopped"}
					mu.Lock()
					results[task.ID] = result
					mu.Unlock()
					return
				}
				defer func() { <-sem }()
				releaseOutputLocks := runner.lockTaskOutputDirectories(task)
				result := runner.runTask(ctx, task, priorResults)
				releaseOutputLocks()
				mu.Lock()
				results[task.ID] = result
				mu.Unlock()
			}(task)
		}
		wg.Wait()
	}

	ordered := make([]planTaskResult, 0, len(loaded.Tasks))
	for _, id := range graph.Order {
		ordered = append(ordered, results[id])
	}
	failure.Tasks = ordered
	setPlanFailure := func(code, phase, message string) {
		if failure.ErrorCode == "" {
			failure.ErrorCode = code
			failure.Phase = phase
			failure.Error = message
		} else {
			failure.Warnings = append(failure.Warnings, message)
		}
	}
	syncRecorder := func() {
		if recorder == nil {
			return
		}
		_ = recorder.Update(func(record *runRecord) {
			record.Tasks = planRecordTasksFromResults(loaded, ordered, runner.outputs)
			record.Outputs = planRecordOutputsFromResults(ordered, runner.outputs)
			seenPolicies := map[string]struct{}{}
			for _, task := range ordered {
				if task.QC.Policy != "" {
					seenPolicies[task.QC.Policy] = struct{}{}
				}
			}
			if len(seenPolicies) == 1 {
				for policy := range seenPolicies {
					record.QCPolicy = policy
				}
			} else if len(seenPolicies) > 1 {
				record.QCPolicy = "mixed"
			}
			record.Status = planRecordSubmissionStatus(ctx, ordered)
			record.Phase = failure.Phase
			record.ErrorCode = failure.ErrorCode
			record.Error = failure.Error
			record.Warnings = failure.Warnings
			record.State = aggregatePlanRemoteState(ordered)
			for _, task := range ordered {
				if task.JobID != "" {
					record.IDs.JobID = task.JobID
				}
				if task.Session != "" {
					record.IDs.SessionID = task.Session
				}
			}
		})
	}

	keepReason := ""
	switch {
	case ctx.Err() != nil:
		keepReason = "local wait stopped; remote jobs may still be running"
		failure.Warnings = append(failure.Warnings, "local run stopped; Compute sessions created by this plan were kept because remote jobs may still be running. This CLI did not cancel the remote jobs")
	case runner.recordErr() != nil:
		keepReason = "run record could not be written; sessions kept so remote work can still be recovered"
		failure.Warnings = append(failure.Warnings, "sessions were kept because the run record could not be written; query the task/job IDs before reclaiming them")
	case planHasUnfinished(ordered):
		keepReason = "a task has no verified terminal state"
		failure.Warnings = append(failure.Warnings, "sessions were kept because at least one task has no verified terminal state; query the task/job IDs before reclaiming them")
	case planHasUncertainSubmission(ordered):
		keepReason = "a task submission did not return a job ID; the remote state is unknown"
		failure.Warnings = append(failure.Warnings, "sessions were kept because at least one submission returned no job ID; the request may have been accepted. Do not resubmit without checking the session")
	case planNeedsRecovery(ordered):
		keepReason = "required evidence or declared outputs are incomplete; sessions kept for read-only recovery"
		failure.Warnings = append(failure.Warnings, "sessions were kept because required log evidence or declared outputs were not collected; use `viya-cli recover` or `session evidence` before reclaiming them")
	}
	if keepReason != "" {
		registry.keepAll(keepReason)
	}
	// When a run directory was requested, defer session cleanup until after the
	// evidence is safely written. If artifact persistence fails, self-created
	// sessions stay alive so the caller can recover the remote evidence.
	if strings.TrimSpace(opts.artifactDir) == "" {
		failure.Warnings = append(failure.Warnings, registry.cleanup()...)
	}
	failure.Sessions = registry.infos()

	failure.Status = aggregatePlanStatus(ctx, ordered)
	failure.QC = aggregatePlanQC(loaded, ordered, opts.qc)
	failure.Deliverables = aggregatePlanDeliverables(loaded, ordered)
	failure.OK = true
	switch failure.Status {
	case statusSucceeded, statusWarning:
	default:
		failure.OK = false
		setPlanFailure("plan.task_failed", "execute", "one or more plan tasks did not succeed")
	}
	if failure.QC.Status == qcFailed || failure.QC.Status == qcIncomplete {
		failure.OK = false
		setPlanFailure("qc."+failure.QC.Status, "qc", "plan QC is "+failure.QC.Status+"; success cannot be asserted")
	}
	if failure.Deliverables.Status == deliverableIncomplete || failure.Deliverables.Status == deliverableMissing {
		failure.OK = false
		setPlanFailure("deliverables.incomplete", "collect", "declared plan outputs were not all verified; delivery is incomplete")
	}
	if failure.Deliverables.Status == planDeliverableReference {
		failure.Warnings = append(failure.Warnings, "declared outputs are remote references only; no bytes were verified. Formal delivery requires verify: bytes with a local mount")
	}
	if runner.recordErr() != nil {
		failure.OK = false
		setPlanFailure("record.failed", "record", runner.recordErr().Error())
	}
	if !failure.OK && failure.Error == "" {
		failure.Error = "plan run failed"
		failure.ErrorCode = "plan.failed"
		failure.Phase = "execute"
	}
	failure.Resume = &resumeInfo{ContextID: failure.ContextID, ContextName: failure.ContextName}
	syncRecorder()
	failure.SubmissionStatus = recorder.Snapshot().Status

	if opts.artifactDir != "" {
		dir, artifactState, artifactErr := writePlanArtifacts(opts.artifactDir, loaded, manifest, failure)
		if artifactErr != nil {
			registry.keepAll("artifact persistence failed; sessions kept because run evidence could not be saved")
			failure.Warnings = append(failure.Warnings, "sessions were kept because artifact persistence failed; collect evidence or reclaim them explicitly")
			failure.Sessions = registry.infos()
			failure.ArtifactError = artifactErr.Error()
			failure.OK = false
			setPlanFailure("artifact.failed", "artifacts", artifactErr.Error())
		} else {
			failure.ArtifactDir = dir
			failure.Warnings = append(failure.Warnings, registry.cleanup()...)
			failure.Sessions = registry.infos()
			if rewriteErr := rewritePlanResultArtifacts(dir, loaded, manifest, failure, artifactState); rewriteErr != nil {
				failure.ArtifactError = rewriteErr.Error()
				failure.OK = false
				setPlanFailure("artifact.failed", "artifacts", rewriteErr.Error())
			}
		}
	}
	syncRecorder()
	if !failure.OK {
		return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, planRunExitCode(failure))
	}
	return failure, writePlanRunOutput(ioStreams.stdout, opts.cfg.Output, failure, 0)
}

func projectContentSHA(manifest *project.Manifest) string {
	if manifest == nil || len(manifest.Content) == 0 {
		return ""
	}
	return sha256HexBytes(manifest.Content)
}

func projectStorageRoots(manifest *project.Manifest) map[string]string {
	roots := map[string]string{}
	if manifest == nil {
		return roots
	}
	for _, storage := range manifest.Storage {
		roots[storage.Name] = storage.ServerRoot
	}
	return roots
}

// resolvePlanOutputs computes the single effective SAS-side and local path for
// every task output. CLI-managed (allocation: run) outputs are placed under a
// deterministic run-ID directory so a rerun never shares a path with an older
// run and intermediate handoffs use the same isolated directory. Fixed outputs
// keep their declared path and are recorded as explicit references.
func resolvePlanOutputs(loaded plan.Plan, manifest *project.Manifest, mounts project.MountSet, runID string) (map[string]map[string]planResolvedOutput, error) {
	resolved := map[string]map[string]planResolvedOutput{}
	if manifest == nil {
		return resolved, nil
	}
	for _, task := range loaded.Tasks {
		byName := map[string]planResolvedOutput{}
		for _, output := range task.Outputs {
			cleaned, err := project.CleanRel(output.Path)
			if err != nil {
				return nil, err
			}
			allocation := plan.OutputAllocation(output)
			effectiveRel := cleaned
			if allocation == plan.AllocationRun {
				base := path.Base(cleaned)
				dir := path.Dir(cleaned)
				if dir == "." || dir == "" {
					effectiveRel = path.Join(runID, base)
				} else {
					effectiveRel = path.Join(dir, runID, base)
				}
			}
			location, err := manifest.Resolve(output.Storage, effectiveRel, mounts)
			if err != nil {
				return nil, fmt.Errorf("resolve output %s/%s: %w", task.ID, output.Name, err)
			}
			if location.LocalError != "" {
				return nil, fmt.Errorf("resolve output %s/%s: %s", task.ID, output.Name, location.LocalError)
			}
			byName[output.Name] = planResolvedOutput{
				TaskID:       task.ID,
				Name:         output.Name,
				Storage:      output.Storage,
				StorageRoot:  manifestStorageRoot(*manifest, output.Storage),
				DeclaredPath: cleaned,
				Path:         effectiveRel,
				ServerPath:   location.ServerPath,
				LocalPath:    location.LocalPath,
				LocalMapped:  location.LocalMapped,
				LocalError:   location.LocalError,
				Role:         effectiveOutputRole(output),
				Verify:       plan.OutputVerify(output),
				Allocation:   allocation,
				Deliver:      strings.ToLower(strings.TrimSpace(output.Deliver)),
			}
		}
		resolved[task.ID] = byName
	}
	return resolved, nil
}

func manifestStorageRoot(manifest project.Manifest, storageName string) string {
	for _, storage := range manifest.Storage {
		if storage.Name == storageName {
			return storage.ServerRoot
		}
	}
	return ""
}

func effectiveOutputRole(output plan.Output) string {
	if output.Role == "" {
		return plan.RoleDeliverable
	}
	return output.Role
}

func planRecordOutputs(resolved map[string]map[string]planResolvedOutput) []runRecordOutput {
	var outputs []runRecordOutput
	for _, task := range resolved {
		for _, output := range task {
			outputs = append(outputs, runRecordOutput{
				TaskID: output.TaskID, Name: output.Name, Storage: output.Storage,
				StorageRoot: output.StorageRoot, DeclaredPath: output.DeclaredPath,
				Path: output.Path, ServerPath: output.ServerPath, LocalPath: output.LocalPath,
				LocalMapped: output.LocalMapped, Role: output.Role, Verify: output.Verify,
				Allocation: output.Allocation, Deliver: output.Deliver,
			})
		}
	}
	sort.Slice(outputs, func(i, j int) bool {
		if outputs[i].TaskID != outputs[j].TaskID {
			return outputs[i].TaskID < outputs[j].TaskID
		}
		return outputs[i].Name < outputs[j].Name
	})
	return outputs
}

func planRecordTasks(loaded plan.Plan, resolved map[string]map[string]planResolvedOutput) []runRecordTask {
	tasks := make([]runRecordTask, 0, len(loaded.Tasks))
	for _, task := range loaded.Tasks {
		entry := runRecordTask{ID: task.ID, Status: statusNotStarted}
		for _, output := range resolved[task.ID] {
			entry.Outputs = append(entry.Outputs, runRecordOutput{
				TaskID: output.TaskID, Name: output.Name, Storage: output.Storage,
				StorageRoot: output.StorageRoot, DeclaredPath: output.DeclaredPath,
				Path: output.Path, ServerPath: output.ServerPath, LocalPath: output.LocalPath,
				LocalMapped: output.LocalMapped, Role: output.Role, Verify: output.Verify,
				Allocation: output.Allocation, Deliver: output.Deliver,
			})
		}
		sort.Slice(entry.Outputs, func(i, j int) bool { return entry.Outputs[i].Name < entry.Outputs[j].Name })
		tasks = append(tasks, entry)
	}
	return tasks
}

// planEffectiveClaimPaths lists the effective local paths of byte-verified
// CLI-managed outputs. Because run allocation includes the run ID, these paths
// are unique to this run; the local claim is only a local safety net and is not
// presented as cross-machine NAS locking.
func planEffectiveClaimPaths(resolved map[string]map[string]planResolvedOutput) []string {
	var paths []string
	for _, task := range resolved {
		for _, output := range task {
			if output.Verify == plan.VerifyBytes && output.Allocation == plan.AllocationRun && output.LocalMapped && output.LocalPath != "" {
				paths = append(paths, output.LocalPath)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

func planOutputClaimPaths(check planCheckResult) []string {
	var paths []string
	for _, task := range check.Tasks {
		for _, output := range task.Outputs {
			if output.Verify == plan.VerifyBytes && output.LocalMapped && output.Status == "ready" && output.LocalPath != "" {
				paths = append(paths, output.LocalPath)
			}
		}
	}
	return paths
}

// claimPlanOutputPaths takes an exclusive local claim for each byte-verified
// output path before any remote submission. Two runs on the same machine
// cannot both treat the same static output path as their own product. Remote
// writes inside SAS are still governed by the program and Viya permissions.
func claimPlanOutputPaths(paths []string) (func(), error) {
	if len(paths) == 0 {
		return func() {}, nil
	}
	lockDir := filepath.Join(os.TempDir(), "viya-cli-output-locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("create output claim directory: %w", err)
	}
	var acquired []string
	release := func() {
		for _, lockPath := range acquired {
			_ = os.Remove(lockPath)
		}
	}
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			release()
			return nil, fmt.Errorf("resolve output path %s: %w", path, err)
		}
		key := sha256HexBytes([]byte(strings.ToLower(filepath.Clean(absolute))))
		lockPath := filepath.Join(lockDir, key+".lock")
		file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			release()
			if os.IsExist(err) {
				return nil, fmt.Errorf("output path %s is already claimed by another viya-cli run; choose a unique output path", path)
			}
			return nil, fmt.Errorf("claim output path %s: %w", path, err)
		}
		_, _ = fmt.Fprintf(file, "path=%s\npid=%d\nstartedAt=%s\n", absolute, os.Getpid(), time.Now().UTC().Format(time.RFC3339))
		_ = file.Close()
		acquired = append(acquired, lockPath)
	}
	return release, nil
}

func planIssueMessages(issues []planIssue) string {
	messages := make([]string, 0, len(issues))
	for _, issue := range issues {
		if issue.Severity != "error" {
			continue
		}
		prefix := ""
		if issue.Task != "" {
			prefix = issue.Task + "."
		}
		if issue.Field != "" {
			prefix += issue.Field + ": "
		}
		messages = append(messages, prefix+issue.Message)
	}
	return strings.Join(messages, "; ")
}

func planTaskSessionMode(loaded plan.Plan, task plan.Task) string {
	if plan.EffectiveSession(loaded, task) == "" {
		return "isolated"
	}
	return "shared"
}

// workflowTaskSucceeded is the explicit success condition for a workflow step:
// the job reached a verified terminal state with successful execution, the
// configured SAS log gate passed (or QC was explicitly disabled), and declared
// outputs/handoffs were satisfied. Warnings are allowed only when the selected
// QC policy allows them (for example qc: errors allows warnings; qc: warnings
// and qc: strict fail them).
func workflowTaskSucceeded(result planTaskResult) bool {
	if result.Status != statusSucceeded && result.Status != statusWarning {
		return false
	}
	if result.JobID == "" || !isTerminalComputeState(result.State) {
		return false
	}
	switch result.QC.Status {
	case qcPassed:
	case qcNotRun:
		if result.QC.Policy != qcPolicyOff {
			return false
		}
	default:
		return false
	}
	switch result.ArtifactStatus {
	case "verified", "reference", "not_declared":
	default:
		return false
	}
	return true
}

func workflowTaskFailed(result planTaskResult) bool {
	switch result.Status {
	case statusFailed, statusCanceled, statusTimedOut:
		return true
	case statusSucceeded, statusWarning:
		// Execution may have completed while the log gate or required artifact
		// condition failed (for example warnings rejected by qc: warnings).
		// That is still a failed success condition for a diagnostic branch;
		// submission_unknown/blocked/not_started remain distinct.
		return !workflowTaskSucceeded(result)
	default:
		return false
	}
}

// evaluateWorkflowConditions resolves explicit AND conditions into three
// outcomes: satisfied (run), not_triggered (diagnostic condition designed not
// to match, e.g. A.Failed when A succeeded), and blocked (upstream failed,
// unknown, or not yet decided; upstream unknown is never treated as failed).
// Implicit inputs.from edges are reported by inputBlockers with the same
// success constraint and the specific output handoff requirement.
func evaluateWorkflowConditions(task plan.Task, results map[string]planTaskResult) (blocked, notTriggered []string) {
	if len(task.Conditions) == 0 {
		return failedNeeds(task, results), nil
	}
	for _, condition := range task.Conditions {
		if condition.Implicit {
			// inputs.from creates both a graph edge and an input handoff
			// requirement; inputBlockers reports the missing/unusable input as
			// workflow.input_missing rather than duplicating it as a pure
			// condition failure.
			continue
		}
		result, exists := results[condition.Task]
		description := condition.Task
		if condition.On == plan.ConditionFailed {
			description += ".Failed"
		}
		if !exists {
			blocked = append(blocked, description)
			continue
		}
		if result.Status == statusSkipped {
			notTriggered = append(notTriggered, description)
			continue
		}
		switch condition.On {
		case plan.ConditionFailed:
			if workflowTaskFailed(result) {
				continue
			}
			if workflowTaskSucceeded(result) {
				notTriggered = append(notTriggered, description)
				continue
			}
			blocked = append(blocked, description)
		default:
			if workflowTaskSucceeded(result) {
				continue
			}
			blocked = append(blocked, description)
		}
	}
	sort.Strings(blocked)
	sort.Strings(notTriggered)
	return blocked, notTriggered
}

func workflowExecutionBindingValue(result planTaskResult) string {
	switch result.Status {
	case statusBlocked:
		return "blocked"
	case statusNotStarted, statusSkipped:
		return "not_started"
	}
	switch strings.ToLower(strings.TrimSpace(result.ExecutionStatus)) {
	case "succeeded":
		return "succeeded"
	case "warning":
		return "warning"
	case "failed":
		return "failed"
	case "canceled":
		return "canceled"
	case "timedout", "timed_out":
		return "timed_out"
	case "accepted":
		return "running"
	case "unknown", "":
		return "unknown"
	default:
		return "unknown"
	}
}

func workflowGateBindingValue(result planTaskResult) string {
	switch result.QC.Status {
	case qcPassed:
		return "passed"
	case qcFailed:
		return "failed"
	case qcIncomplete:
		return "incomplete"
	default:
		return "not_run"
	}
}

func workflowArtifactBindingValue(result planTaskResult) string {
	switch result.ArtifactStatus {
	case "verified", "reference":
		return "satisfied"
	case "incomplete":
		return "incomplete"
	case "not_declared":
		return "not_declared"
	default:
		if result.Status == statusNotStarted || result.Status == statusBlocked || result.Status == statusSkipped {
			return "not_evaluated"
		}
		return "incomplete"
	}
}

func failedNeeds(task plan.Task, results map[string]planTaskResult) []string {
	var blocked []string
	for _, need := range task.Needs {
		result, exists := results[need]
		if !exists {
			blocked = append(blocked, need)
			continue
		}
		switch result.Status {
		case statusSucceeded, statusWarning:
		default:
			blocked = append(blocked, need)
		}
	}
	sort.Strings(blocked)
	return blocked
}

func planHasUnfinished(tasks []planTaskResult) bool {
	for _, task := range tasks {
		switch strings.ToLower(strings.TrimSpace(task.State)) {
		case "completed", "failed", "error", "canceled", "cancelled", "timedout", "timed_out", "warning":
			continue
		default:
			if task.JobID != "" {
				return true
			}
		}
	}
	return false
}

// planHasUncertainSubmission reports whether a task session may have accepted a
// job without returning an ID. Such a session must not be deleted automatically.
func planHasUncertainSubmission(tasks []planTaskResult) bool {
	for _, task := range tasks {
		if task.Session == "" || task.JobID != "" {
			continue
		}
		if task.Status == statusFailed || task.Status == statusUnknown {
			return true
		}
	}
	return false
}

func (r *planRunner) recordErr() error {
	r.recordMu.Lock()
	defer r.recordMu.Unlock()
	if r.recordFailed != nil {
		return r.recordFailed
	}
	if r.recorder != nil {
		return r.recorder.Err()
	}
	return nil
}

func (r *planRunner) markRecordFailed(err error) {
	if err == nil {
		return
	}
	r.recordMu.Lock()
	if r.recordFailed == nil {
		r.recordFailed = err
	}
	r.recordMu.Unlock()
}

func (r *planRunner) updateRecord(fn func(*runRecord)) error {
	if r.recorder == nil {
		return nil
	}
	err := r.recorder.Update(fn)
	if err != nil {
		r.recordMu.Lock()
		if r.recordFailed == nil {
			r.recordFailed = err
		}
		r.recordMu.Unlock()
	}
	return err
}

func planRecordTasksFromResults(loaded plan.Plan, ordered []planTaskResult, resolved map[string]map[string]planResolvedOutput) []runRecordTask {
	byID := map[string]planTaskResult{}
	for _, task := range ordered {
		byID[task.ID] = task
	}
	tasks := make([]runRecordTask, 0, len(loaded.Tasks))
	for _, task := range loaded.Tasks {
		result := byID[task.ID]
		entry := runRecordTask{
			ID: task.ID, SessionID: result.Session, JobID: result.JobID,
			State: result.State, Status: result.Status, SubmissionStatus: result.SubmissionStatus,
			Execution: result.ExecutionStatus, LogGate: result.LogGateStatus,
			Artifacts: result.ArtifactStatus, QCPolicy: result.QC.Policy,
			JobConditionKnown: result.JobConditionKnown, JobConditionCode: result.JobConditionCode,
			SYSCC: result.SYSCC, ErrorCode: result.ErrorCode, Error: result.Error,
		}
		for _, output := range resolved[task.ID] {
			entry.Outputs = append(entry.Outputs, runRecordOutput{
				TaskID: output.TaskID, Name: output.Name, Storage: output.Storage,
				StorageRoot: output.StorageRoot, DeclaredPath: output.DeclaredPath,
				Path: output.Path, ServerPath: output.ServerPath, LocalPath: output.LocalPath,
				LocalMapped: output.LocalMapped, Role: output.Role, Verify: output.Verify,
				Allocation: output.Allocation, Deliver: output.Deliver,
			})
		}
		for _, output := range result.Outputs {
			for index := range entry.Outputs {
				if entry.Outputs[index].Name != output.Name {
					continue
				}
				entry.Outputs[index].Deliver = output.Deliver
				entry.Outputs[index].Status = output.Status
				entry.Outputs[index].Source = output.Source
				entry.Outputs[index].Verification = output.Verification
				entry.Outputs[index].DeliveryStatus = output.DeliveryStatus
				entry.Outputs[index].DeliveryPath = output.DeliveryPath
				entry.Outputs[index].SourceSessionID = output.SourceSessionID
				entry.Outputs[index].SourceJobID = output.SourceJobID
				entry.Outputs[index].LocalPath = output.LocalPath
				entry.Outputs[index].LocalMapped = output.LocalMapped
				entry.Outputs[index].Bytes = output.Bytes
				entry.Outputs[index].SHA256 = output.SHA256
				entry.Outputs[index].Error = output.Error
				entry.Outputs[index].HandoffReady = output.HandoffReady
			}
		}
		sort.Slice(entry.Outputs, func(i, j int) bool { return entry.Outputs[i].Name < entry.Outputs[j].Name })
		tasks = append(tasks, entry)
	}
	return tasks
}

func planRecordOutputsFromResults(ordered []planTaskResult, resolved map[string]map[string]planResolvedOutput) []runRecordOutput {
	var outputs []runRecordOutput
	for _, task := range ordered {
		for _, output := range task.Outputs {
			item := runRecordOutput{
				TaskID: task.ID, Name: output.Name, Storage: output.Storage,
				StorageRoot: output.StorageRoot, DeclaredPath: output.DeclaredPath,
				Path: output.Path, ServerPath: output.ServerPath, LocalPath: output.LocalPath,
				LocalMapped: output.LocalMapped, Role: output.Role, Verify: output.Verify,
				Allocation: output.Allocation, Deliver: output.Deliver, Status: output.Status, Source: output.Source,
				Verification: output.Verification, DeliveryStatus: output.DeliveryStatus,
				DeliveryPath: output.DeliveryPath, SourceSessionID: output.SourceSessionID,
				SourceJobID: output.SourceJobID, Bytes: output.Bytes, SHA256: output.SHA256,
				Error: output.Error, HandoffReady: output.HandoffReady,
			}
			outputs = append(outputs, item)
		}
	}
	sort.Slice(outputs, func(i, j int) bool {
		if outputs[i].TaskID != outputs[j].TaskID {
			return outputs[i].TaskID < outputs[j].TaskID
		}
		return outputs[i].Name < outputs[j].Name
	})
	return outputs
}

func aggregatePlanRemoteState(tasks []planTaskResult) string {
	for _, task := range tasks {
		if task.State != "" {
			return task.State
		}
	}
	return ""
}

func planRecordSubmissionStatus(ctx context.Context, tasks []planTaskResult) string {
	if ctx.Err() != nil {
		return submissionAccepted
	}
	anyAccepted := false
	anyUnknown := false
	anyUnfinished := false
	anyTerminal := false
	anySubmitting := false
	anyRejected := false
	for _, task := range tasks {
		switch task.SubmissionStatus {
		case submissionSubmitting:
			anySubmitting = true
		case submissionRejected:
			anyRejected = true
		case submissionUnknown:
			anyUnknown = true
		}
		switch {
		case task.Status == statusNotStarted || task.Status == statusBlocked || task.Status == statusSkipped:
			continue
		case task.JobID == "" && (task.Status == statusFailed || task.Status == statusUnknown) && task.Session != "" && task.SubmissionStatus != submissionNotSubmitted && task.SubmissionStatus != submissionRejected:
			anyUnknown = true
		case task.JobID != "":
			anyAccepted = true
		}
		if task.JobID != "" {
			if isTerminalComputeState(task.State) {
				anyTerminal = true
			} else {
				anyUnfinished = true
			}
		}
	}
	switch {
	case anySubmitting:
		return submissionSubmitting
	case anyUnknown:
		return submissionUnknown
	case anyUnfinished || (anyAccepted && !anyTerminal):
		return submissionAccepted
	case anyTerminal && !anyUnfinished:
		return submissionRemoteTerminated
	case anyAccepted:
		return submissionAccepted
	case anyRejected:
		return submissionRejected
	default:
		return submissionNotSubmitted
	}
}

// planNeedsRecovery reports whether a self-created session still has recovery
// value: uncollected required log evidence, missing/invalid declared outputs,
// unknown terminal state, or a failed run-record/artifact write.
func planNeedsRecovery(tasks []planTaskResult) bool {
	for _, task := range tasks {
		if task.JobID != "" && !isTerminalComputeState(task.State) {
			return true
		}
		if task.Session != "" && task.JobID == "" && task.Status != statusNotStarted && task.Status != statusBlocked {
			return true
		}
		if task.SubmissionStatus == submissionSubmitting || task.SubmissionStatus == submissionUnknown {
			return true
		}
		if task.Evidence.Log.Status != evidenceComplete && task.Evidence.Log.Status != evidenceNotRequested {
			return true
		}
		for _, output := range task.Outputs {
			switch output.Status {
			case planDeliverableVerified, planDeliverableReference:
				if output.Status == planDeliverableReference && output.Allocation == plan.AllocationRun && !output.HandoffReady && output.Role == plan.RoleIntermediate {
					return true
				}
			default:
				return true
			}
		}
		if strings.HasPrefix(task.ErrorCode, "artifact.") || strings.HasPrefix(task.ErrorCode, "record.") {
			return true
		}
	}
	return false
}

func (r *planRunner) inputBlockers(task plan.Task, results map[string]planTaskResult) []string {
	var problems []string
	for _, input := range task.Inputs {
		if input.From == "" {
			continue
		}
		parts := strings.SplitN(input.From, ".", 2)
		if len(parts) != 2 {
			problems = append(problems, fmt.Sprintf("%s references invalid source %q", input.Name, input.From))
			continue
		}
		producerResult, exists := results[parts[0]]
		if !exists {
			problems = append(problems, fmt.Sprintf("%s depends on %s, which has not run", input.Name, input.From))
			continue
		}
		if !workflowTaskSucceeded(producerResult) {
			problems = append(problems, fmt.Sprintf("%s depends on %s, which did not satisfy its success condition (status %s)", input.Name, input.From, producerResult.Status))
			continue
		}
		var matched *planOutputResult
		for index := range producerResult.Outputs {
			if producerResult.Outputs[index].Name == parts[1] {
				matched = &producerResult.Outputs[index]
				break
			}
		}
		if matched == nil {
			problems = append(problems, fmt.Sprintf("%s source %s did not record output %s", input.Name, input.From, parts[1]))
			continue
		}
		switch {
		case matched.Status == planDeliverableVerified:
			// Verified bytes satisfy any consumer.
		case matched.Status == planDeliverableReference && matched.HandoffReady:
			// Existence/readability was verified inside the pod (or a mapped
			// mount) as an internal handoff condition. It remains a reference
			// for formal delivery and is not reported as byte-verified.
		case matched.Allocation == plan.AllocationFixed:
			problems = append(problems, fmt.Sprintf("%s source %s uses allocation: fixed; this run cannot prove the file was produced by %s", input.Name, input.From, parts[0]))
		default:
			problems = append(problems, fmt.Sprintf("%s source %s is %s (%s); required handoff is not verified", input.Name, input.From, matched.Status, firstNonEmpty(matched.Error, "not read")))
		}
	}
	return problems
}

func aggregatePlanStatus(ctx context.Context, tasks []planTaskResult) string {
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return statusTimedOut
		}
		return statusCanceled
	}
	var anyFailed, anyUnknown, anyBlocked, anyNotStarted, anyPooledCancel, anyWarning bool
	anySucceeded := false
	for _, task := range tasks {
		switch task.Status {
		case statusFailed:
			anyFailed = true
		case statusWarning:
			anyWarning = true
		case statusSucceeded:
			anySucceeded = true
		case statusCanceled, statusTimedOut:
			anyPooledCancel = true
		case statusUnknown:
			anyUnknown = true
		case statusBlocked:
			anyBlocked = true
		case statusNotStarted:
			anyNotStarted = true
		case statusSkipped:
			// A condition not triggered by design is not a failure.
		}
	}
	switch {
	case anyFailed:
		return statusFailed
	case anyPooledCancel:
		return statusCanceled
	case anyUnknown:
		return statusUnknown
	case anyBlocked:
		return statusBlocked
	case anyNotStarted:
		return statusNotStarted
	case anyWarning:
		return statusWarning
	case anySucceeded:
		return statusSucceeded
	default:
		return statusSucceeded
	}
}

func aggregatePlanQC(loaded plan.Plan, tasks []planTaskResult, override string) qcSummary {
	policy := "plan"
	if override != "" {
		policy = strings.ToLower(strings.TrimSpace(override))
	}
	summary := qcSummary{Policy: policy, Status: qcNotRun}
	seenPolicy := map[string]struct{}{}
	for _, task := range tasks {
		if task.Status == statusSkipped {
			continue
		}
		seenPolicy[task.QC.Policy] = struct{}{}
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
	}
	if len(seenPolicy) > 1 && override == "" {
		summary.Policy = "mixed"
	}
	for _, task := range tasks {
		for _, message := range task.QC.Messages {
			summary.Messages = append(summary.Messages, task.ID+": "+message)
		}
	}
	return summary
}

// effectiveWorkflowAcceptance returns the acceptance refs in effect for the
// current (possibly --target filtered) workflow scope. Explicit
// acceptance.required is never dropped silently; without it, non-intermediate
// outputs of the selected steps are the default acceptance set.
func effectiveWorkflowAcceptance(loaded plan.Plan) []string {
	if loaded.AcceptanceExplicit || len(loaded.Acceptance) > 0 {
		return append([]string{}, loaded.Acceptance...)
	}
	refs := []string{}
	for _, task := range loaded.Tasks {
		for _, output := range task.Outputs {
			if output.Role == plan.RoleIntermediate {
				continue
			}
			refs = append(refs, task.ID+"."+output.Name)
		}
	}
	return refs
}

func aggregatePlanDeliverables(loaded plan.Plan, tasks []planTaskResult) deliverableBundle {
	explicit := len(loaded.Acceptance) > 0 || loaded.AcceptanceExplicit
	requiredRefs := map[string]struct{}{}
	if explicit {
		for _, ref := range loaded.Acceptance {
			requiredRefs[ref] = struct{}{}
		}
	}
	type wanted struct {
		taskID string
		output plan.Output
	}
	resultsByTask := map[string]planTaskResult{}
	for _, task := range tasks {
		resultsByTask[task.ID] = task
	}
	var selected []wanted
	for _, task := range loaded.Tasks {
		result := resultsByTask[task.ID]
		for _, output := range task.Outputs {
			if explicit {
				if _, ok := requiredRefs[task.ID+"."+output.Name]; !ok {
					continue
				}
			} else {
				if output.Role == plan.RoleIntermediate {
					continue
				}
				// A diagnostic branch whose condition was not triggered by
				// design is not an expected deliverable unless explicitly
				// listed in acceptance.required.
				if result.Status == statusSkipped {
					continue
				}
			}
			selected = append(selected, wanted{taskID: task.ID, output: output})
		}
	}
	if len(selected) == 0 {
		return newDeliverableBundle()
	}
	bundle := deliverableBundle{Status: deliverableIncomplete, Expected: len(selected)}
	allReference := true
	for _, item := range selected {
		task := resultsByTask[item.taskID]
		var matched *planOutputResult
		for index := range task.Outputs {
			if task.Outputs[index].Name == item.output.Name {
				matched = &task.Outputs[index]
				break
			}
		}
		if matched == nil {
			entry := deliverableFile{
				Name: item.taskID + "." + item.output.Name, Required: true, Source: "plan-output",
				Status: deliverableMissing, Verification: "not-run",
				Error:     fmt.Sprintf("required output %s.%s was not recorded (task status %s)", item.taskID, item.output.Name, firstNonEmpty(task.Status, "not_started")),
				SourceJob: task.JobID, SourceSessionID: task.Session,
			}
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			allReference = false
			continue
		}
		output := *matched
		entry := deliverableFile{
			Name:            output.Name,
			Required:        true,
			Path:            output.DeliveryPath,
			ServerPath:      output.ServerPath,
			LocalPath:       output.LocalPath,
			Size:            int(output.Bytes),
			SHA256:          output.SHA256,
			Source:          "plan-output",
			SourceJob:       firstNonEmpty(output.SourceJobID, task.JobID),
			SourceSessionID: firstNonEmpty(output.SourceSessionID, task.Session),
			Verification:    output.Verification,
			DeliveryStatus:  output.DeliveryStatus,
			DeliveryPath:    output.DeliveryPath,
		}
		if output.LocalPath != "" {
			entry.Source = "plan-output-local-mount"
		}
		if output.DeliveryStatus == "saved" {
			entry.Source = "local-delivery:" + firstNonEmpty(output.Source, "artifact")
		}
		switch output.Status {
		case planDeliverableVerified:
			entry.Status = deliverableCollected
			if entry.Verification == "" {
				entry.Verification = "sha256-and-format"
			}
			bundle.Collected++
			allReference = false
		case planDeliverableReference:
			if !output.HandoffReady {
				entry.Status = deliverableIncomplete
				entry.Error = firstNonEmpty(output.Error, "reference path has no trusted existence evidence; required acceptance cannot be satisfied")
				bundle.Missing++
				allReference = false
				break
			}
			entry.Status = planDeliverableReference
			if entry.Verification == "" {
				entry.Verification = "reference-only"
			}
		case deliverableMissing, deliverableInvalid, deliverableUnreadable, deliverableUnsupported:
			entry.Status = output.Status
			entry.Error = output.Error
			bundle.Missing++
			allReference = false
		default:
			entry.Status = deliverableUnsupported
			entry.Error = output.Error
			bundle.Missing++
			allReference = false
		}
		bundle.Files = append(bundle.Files, entry)
	}
	switch {
	case bundle.Missing > 0:
		bundle.Status = deliverableIncomplete
	case bundle.Collected == len(selected):
		bundle.Status = deliverableCollected
	case allReference:
		bundle.Status = planDeliverableReference
	default:
		bundle.Status = deliverableIncomplete
	}
	if bundle.Status == planDeliverableReference {
		bundle.Reason = "outputs were recorded as remote references with existence checks; their bytes were not read"
	}
	return bundle
}

func planRunExitCode(result planRunResult) int {
	switch result.ErrorCode {
	case "usage.invalid_plan", "usage.invalid_qc_policy", "preflight.failed":
		return 2
	case "auth.failed":
		return 3
	case "qc.failed", "qc.incomplete":
		return 4
	case "deliverables.incomplete", "evidence.incomplete", "artifact.failed", "artifact.preflight_failed":
		return 5
	default:
		return exitCodeFor(result.Phase)
	}
}

func planSessionBaseName(name string) string {
	name = sanitizeArtifactName(name)
	if name == "" {
		name = "plan"
	}
	return "viya-cli-" + name
}

// runTask executes one plan node. It never resubmits after an uncertain
// submission; the job ID is recorded in the result as soon as it is known.
func (r *planRunner) runTask(ctx context.Context, task plan.Task, priorResults map[string]planTaskResult) planTaskResult {
	qcPolicy := effectivePlanQC(r.loaded, task, r.qcOverride, r.projectQC)
	result := planTaskResult{
		ID:               task.ID,
		Name:             task.Name,
		SessionMode:      planTaskSessionMode(r.loaded, task),
		ProgramSource:    "file",
		QC:               qcSummary{Policy: qcPolicy, Status: qcNotRun},
		ExecutionStatus:  statusNotStarted,
		LogGateStatus:    qcNotRun,
		SubmissionStatus: submissionNotSubmitted,
		ArtifactStatus:   "not_requested",
		Evidence:         evidenceBundle{Log: newEvidencePart(evidenceMissing), Listing: newEvidencePart(evidenceNotRequested)},
	}

	code, summary, err := r.programForTask(task, &result)
	if err != nil {
		result.Status = statusFailed
		result.ExecutionStatus = statusFailed
		result.Error = err.Error()
		result.ErrorCode = "plan.program_unavailable"
		return result
	}
	result.ProgramSHA256 = summary.SHA256
	result.ProgramHashSource = summary.HashSource
	dirPrepCode, dirPrepErr := buildRunDirectoryPrepareSAS(task.ID, r.outputs[task.ID])
	if dirPrepErr != nil {
		result.Status = statusFailed
		result.ExecutionStatus = statusFailed
		result.Error = dirPrepErr.Error()
		result.ErrorCode = "plan.directory_prepare_invalid"
		result.Phase = "preflight"
		return result
	}

	group := plan.EffectiveSession(r.loaded, task)
	var session planSessionInfo
	var unlock func()
	if group != "" {
		session, err = r.sharedSession(ctx, group)
		if err == nil {
			unlock = r.lockSession(group)
		}
	} else {
		session, err = r.registry.create(ctx, r.contextID, r.registry.nextName(r.baseName+"-"+task.ID), "task")
	}
	if err != nil {
		result.Status = statusFailed
		result.ExecutionStatus = statusFailed
		result.Error = err.Error()
		result.ErrorCode = "plan.session_failed"
		return result
	}
	if unlock != nil {
		defer unlock()
	}
	result.Session = session.ID
	if r.artifactDir != "" {
		checkpoint := map[string]any{
			"kind":      r.loaded.Kind + "-task-session",
			"plan":      r.loaded.Name,
			"task":      task.ID,
			"sessionId": session.ID,
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		}
		if checkpointErr := writeRunCheckpoint(r.artifactDir, "session-"+task.ID, checkpoint); checkpointErr != nil {
			// The session already exists; keep it and refuse to submit a job
			// whose recovery record could not be persisted.
			result.Status = statusFailed
			result.ExecutionStatus = statusFailed
			result.Error = "write session checkpoint: " + checkpointErr.Error()
			result.ErrorCode = "record.failed"
			result.Phase = "record"
			_ = r.updateRecord(func(record *runRecord) {
				updatePlanRecordTask(record, result)
				record.ErrorCode = result.ErrorCode
				record.Error = result.Error
			})
			return result
		}
	}
	if err := r.updateRecord(func(record *runRecord) {
		updatePlanRecordTask(record, result)
		record.Phase = "execute"
	}); err != nil {
		result.Status = statusFailed
		result.ExecutionStatus = statusFailed
		result.Error = err.Error()
		result.ErrorCode = "record.failed"
		result.Phase = "record"
		return result
	}

	variables := map[string]any{}
	macroValues := map[string]string{}
	for key, value := range task.Variables {
		variables[key] = value
		macroValues[key] = value
	}
	variables["VIYA_PLAN_NAME"] = r.loaded.Name
	macroValues["VIYA_PLAN_NAME"] = r.loaded.Name
	variables["VIYA_PLAN_TASK"] = task.ID
	macroValues["VIYA_PLAN_TASK"] = task.ID
	if r.runID != "" {
		variables["VIYA_RUN_ID"] = r.runID
		macroValues["VIYA_RUN_ID"] = r.runID
	}
	if r.manifest != nil {
		variables["VIYA_PROJECT_NAME"] = r.manifest.Name
		macroValues["VIYA_PROJECT_NAME"] = r.manifest.Name
		if root := r.taskProjectRoot(task); root != "" {
			variables["VIYA_PROJECT_ROOT"] = root
			macroValues["VIYA_PROJECT_ROOT"] = root
		}
	}
	if result.Source != nil {
		switch {
		case result.Source.DerivedPodPath != "":
			macroValues["VIYA_PROGRAM_PATH"] = result.Source.DerivedPodPath
			macroValues["VIYA_PROGRAM_DIR"] = result.Source.DerivedPodDir
			macroValues["VIYA_PROGRAM_FILE"] = path.Base(result.Source.DerivedPodPath)
		case result.Source.ActualPodReadSource == "storage-reference" && result.Source.ActualPodReadPath != "":
			macroValues["VIYA_PROGRAM_PATH"] = result.Source.ActualPodReadPath
			macroValues["VIYA_PROGRAM_DIR"] = path.Dir(result.Source.ActualPodReadPath)
			macroValues["VIYA_PROGRAM_FILE"] = path.Base(result.Source.ActualPodReadPath)
		}
	}
	// Deterministic per-output bindings. VIYA_OUTPUT_DIR is only set when all
	// declared outputs share one effective directory; multiple directories get
	// explicit per-output variables instead of silently binding the first.
	outputDirs := map[string]struct{}{}
	outputMap := r.outputs[task.ID]
	for _, outputSpec := range task.Outputs {
		resolved, ok := outputMap[outputSpec.Name]
		if !ok {
			continue
		}
		key := planOutputKey(outputSpec.Name)
		dir := posixDir(resolved.ServerPath)
		outputDirs[dir] = struct{}{}
		variables["VIYA_OUTPUT_DIR_"+key] = dir
		macroValues["VIYA_OUTPUT_DIR_"+key] = dir
		variables["VIYA_OUTPUT_PATH_"+key] = resolved.ServerPath
		macroValues["VIYA_OUTPUT_PATH_"+key] = resolved.ServerPath
		variables["VIYA_OUTPUT_FILE_"+key] = path.Base(resolved.ServerPath)
		macroValues["VIYA_OUTPUT_FILE_"+key] = path.Base(resolved.ServerPath)
	}
	if len(outputDirs) == 1 {
		for dir := range outputDirs {
			variables["VIYA_OUTPUT_DIR"] = dir
			macroValues["VIYA_OUTPUT_DIR"] = dir
		}
	}
	if r.manifest != nil {
		for _, input := range r.loaded.WorkflowInputs {
			location, resolveErr := r.manifest.Resolve(input.Storage, input.Path, r.mounts)
			if resolveErr != nil {
				result.Status = statusFailed
				result.ExecutionStatus = statusFailed
				result.Error = fmt.Sprintf("resolve workflow input %s: %v", input.Name, resolveErr)
				result.ErrorCode = "plan.input_unavailable"
				return result
			}
			macroValues["VIYA_INPUT_"+strings.ToUpper(input.Name)] = location.ServerPath
		}
	}
	// Declared upstream status bindings do not depend on a workflow root or
	// project manifest: a rootless script chain still receives them.
	for _, condition := range task.Conditions {
		upstream, exists := priorResults[condition.Task]
		if !exists {
			continue
		}
		prefix := "VIYA_STEP_" + strings.ToUpper(condition.Task)
		macroValues[prefix+"_EXECUTION"] = workflowExecutionBindingValue(upstream)
		macroValues[prefix+"_GATE"] = workflowGateBindingValue(upstream)
		macroValues[prefix+"_ARTIFACTS"] = workflowArtifactBindingValue(upstream)
	}
	inputPaths, inputErr := r.inputPaths(task)
	if inputErr != nil {
		result.Status = statusFailed
		result.ExecutionStatus = statusFailed
		result.Error = inputErr.Error()
		result.ErrorCode = "plan.input_unavailable"
		return result
	}
	for name, serverPath := range inputPaths {
		macroValues["VIYA_INPUT_"+strings.ToUpper(name)] = serverPath
	}
	preamble, err := buildSASBindingPreamble(macroValues, planBindingResetNames(r.loaded))
	if err != nil {
		result.Status = statusFailed
		result.ExecutionStatus = statusFailed
		result.Error = err.Error()
		result.ErrorCode = "plan.program_unavailable"
		return result
	}
	probeSnippet, probes := r.existenceProbe(task)
	if dirPrepCode != "" {
		code = preamble + "\n" + dirPrepCode + "\n" + code
	} else {
		code = preamble + "\n" + code
	}
	if probeSnippet != "" {
		code = code + "\n" + probeSnippet
	}
	for name, value := range macroValues {
		variables[name] = value
	}
	if result.Source != nil {
		result.Source.SubmittedCodeSHA256 = sha256Hex(strings.Join(splitCodeLines(code), "\n"))
	}
	result.ProgramText = code

	wantLog := true
	wantListing := r.includeOutput || r.artifactDir != ""
	var submittedJobID string
	var submitRecordErr error
	job, err := runComputeJob(ctx, r.client, session.ID, viya.CreateComputeJobRequest{
		Version:   3,
		Name:      taskDisplayName(task),
		Code:      splitCodeLines(code),
		Variables: variables,
	}, computeJobOptions{
		IncludeOutput: r.includeOutput,
		WantLog:       wantLog,
		WantListing:   wantListing,
		PollInterval:  r.cfg.PollInterval,
		QCPolicy:      qcPolicy,
		BeforeSubmit: func() error {
			if r.artifactDir != "" {
				checkpoint := map[string]any{
					"kind":        r.loaded.Kind + "-task-submitting",
					"plan":        r.loaded.Name,
					"task":        task.ID,
					"sessionId":   session.ID,
					"status":      submissionSubmitting,
					"submittedAt": time.Now().UTC().Format(time.RFC3339),
				}
				if checkpointErr := writeRunCheckpoint(r.artifactDir, "task-"+task.ID, checkpoint); checkpointErr != nil {
					wrapped := fmt.Errorf("write pre-submit checkpoint: %w", checkpointErr)
					r.markRecordFailed(wrapped)
					return wrapped
				}
			}
			if recordErr := r.updateRecord(func(record *runRecord) {
				for index := range record.Tasks {
					if record.Tasks[index].ID == task.ID {
						record.Tasks[index].SessionID = session.ID
						record.Tasks[index].SubmissionStatus = submissionSubmitting
						record.Tasks[index].Status = statusAccepted
						record.Tasks[index].SubmittedAt = time.Now().UTC().Format(time.RFC3339)
					}
				}
				record.IDs.SessionID = session.ID
				record.Status = submissionSubmitting
				record.Phase = "submit"
			}); recordErr != nil {
				return recordErr
			}
			return nil
		},
		OnSubmitted: func(jobID string) {
			submittedJobID = jobID
			if r.artifactDir != "" {
				checkpoint := map[string]any{
					"kind":        r.loaded.Kind + "-task",
					"plan":        r.loaded.Name,
					"task":        task.ID,
					"sessionId":   session.ID,
					"jobId":       jobID,
					"submittedAt": time.Now().UTC().Format(time.RFC3339),
				}
				if checkpointErr := writeRunCheckpoint(r.artifactDir, "task-"+task.ID, checkpoint); checkpointErr != nil {
					result.Warnings = append(result.Warnings, "write submission checkpoint: "+checkpointErr.Error())
					if submitRecordErr == nil {
						submitRecordErr = fmt.Errorf("write submission checkpoint: %w", checkpointErr)
					}
				}
			}
			if recordErr := r.updateRecord(func(record *runRecord) {
				for index := range record.Tasks {
					if record.Tasks[index].ID == task.ID {
						record.Tasks[index].SessionID = session.ID
						record.Tasks[index].JobID = jobID
						record.Tasks[index].Status = statusAccepted
						record.Tasks[index].SubmissionStatus = submissionAccepted
						record.Tasks[index].SubmittedAt = time.Now().UTC().Format(time.RFC3339)
					}
				}
				record.IDs.JobID = jobID
				record.IDs.SessionID = session.ID
				record.Status = submissionAccepted
			}); recordErr != nil && submitRecordErr == nil {
				submitRecordErr = recordErr
			}
		},
	})
	if job.PreSubmitFailed {
		result.Status = statusFailed
		result.ExecutionStatus = statusNotStarted
		result.SubmissionStatus = submissionNotSubmitted
		result.Error = err.Error()
		result.ErrorCode = "record.failed"
		result.Phase = "record"
		r.markRecordFailed(err)
		_ = r.updateRecord(func(record *runRecord) {
			updatePlanRecordTask(record, result)
			record.Phase = result.Phase
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
		})
		return result
	}
	if submittedJobID != "" && result.JobID == "" {
		result.JobID = submittedJobID
	}
	if job.JobID != "" {
		result.JobID = job.JobID
	}
	result.Accepted = result.JobID != ""
	result.State = job.State
	result.Status = job.Status
	if job.JobID != "" {
		result.SubmissionStatus = submissionAccepted
	} else if job.SubmitAttempted {
		if err != nil {
			result.SubmissionStatus = classifySubmitError(err)
		} else {
			result.SubmissionStatus = submissionUnknown
		}
	} else {
		result.SubmissionStatus = submissionNotSubmitted
	}
	result.ExecutionStatus = executionStatusFromState(job.State)
	result.JobConditionCode = job.JobConditionCode
	result.JobConditionKnown = job.JobConditionKnown
	result.SYSCC = job.SYSCC
	result.QC = job.QC
	result.LogGateStatus = job.QC.Status
	result.Evidence = job.Evidence
	result.Diagnostics = job.Diagnostics
	result.Warnings = append(result.Warnings, job.Warnings...)
	result.LogText = job.Log
	result.ListingText = job.Listing
	if submitRecordErr != nil {
		result.Status = statusUnknown
		result.Error = submitRecordErr.Error()
		result.ErrorCode = "record.failed"
		result.Phase = "record"
		_ = r.updateRecord(func(record *runRecord) {
			updatePlanRecordTask(record, result)
			record.Status = submissionUnknown
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
		})
		return result
	}
	if result.Status == "" {
		if err != nil {
			result.Status = statusUnknown
		} else {
			result.Status = statusSucceeded
		}
	}
	if ctx.Err() != nil {
		result.Status = statusCanceled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Status = statusTimedOut
		}
		result.Warnings = append(result.Warnings, "local wait stopped; the remote job may still be running and was not cancelled by this CLI")
	}
	if err != nil {
		result.Error = err.Error()
		if prepPath, prepFailed := directoryPrepareFailure(result.LogText); prepFailed {
			result.ErrorCode = "plan.directory_prepare_failed"
			result.Phase = "prepare"
			result.Error = fmt.Sprintf("run directory preparation failed on the target Compute pod for %s: the directory could not be created or verified (%v)", prepPath, err)
			result.Status = statusFailed
			result.LogGateStatus = result.QC.Status
			_ = r.updateRecord(func(record *runRecord) {
				updatePlanRecordTask(record, result)
				record.Status = planRecordSubmissionStatus(ctx, []planTaskResult{result})
				record.ErrorCode = result.ErrorCode
				record.Error = result.Error
			})
			return result
		}
		if result.JobID == "" {
			result.Status = statusUnknown
			result.ExecutionStatus = statusUnknown
			if result.SubmissionStatus == submissionRejected {
				result.ErrorCode = "plan.submission_rejected"
			} else {
				result.SubmissionStatus = submissionUnknown
				result.ErrorCode = "plan.submission_unknown"
			}
			result.Phase = "submit"
		} else {
			result.ErrorCode = "plan.task_failed"
			result.Phase = "execute"
		}
		result.LogGateStatus = result.QC.Status
		_ = r.updateRecord(func(record *runRecord) {
			updatePlanRecordTask(record, result)
			if result.JobID == "" {
				record.Status = result.SubmissionStatus
			} else if ctx.Err() != nil {
				record.Status = submissionAccepted
			}
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
		})
		return result
	}
	if result.Status == statusFailed || result.Status == statusUnknown {
		result.Error = fmt.Sprintf("task finished with status %s (QC %s)", result.Status, result.QC.Status)
		result.ErrorCode = "plan.task_failed"
		result.Phase = "execute"
		_ = r.updateRecord(func(record *runRecord) {
			updatePlanRecordTask(record, result)
			record.Status = planRecordSubmissionStatus(ctx, []planTaskResult{result})
			record.ErrorCode = result.ErrorCode
			record.Error = result.Error
		})
		return result
	}

	probeResults := parseExistenceProbes(result.LogText, probes, result.Evidence.Log.Status == evidenceComplete)
	result.Outputs = r.verifyOutputs(task, result.Session, result.JobID, probeResults)
	failedOutputs := false
	allVerified := true
	anyReference := false
	for _, output := range result.Outputs {
		switch output.Status {
		case planDeliverableVerified:
		case planDeliverableReference:
			anyReference = true
			allVerified = false
			if !output.HandoffReady {
				failedOutputs = true
				result.Warnings = append(result.Warnings, fmt.Sprintf("declared output %s is a reference without trusted existence evidence: %s", output.Name, firstNonEmpty(output.Error, output.ServerPath)))
			}
		default:
			allVerified = false
			failedOutputs = true
			result.Warnings = append(result.Warnings, fmt.Sprintf("declared output %s is %s: %s", output.Name, output.Status, firstNonEmpty(output.Error, output.ServerPath)))
		}
	}
	switch {
	case len(result.Outputs) == 0:
		result.ArtifactStatus = "not_declared"
	case failedOutputs:
		result.ArtifactStatus = "incomplete"
	case allVerified:
		result.ArtifactStatus = "verified"
	case anyReference:
		result.ArtifactStatus = "reference"
	default:
		result.ArtifactStatus = "incomplete"
	}
	if failedOutputs {
		first := ""
		for _, output := range result.Outputs {
			if output.Status != planDeliverableVerified && output.Status != planDeliverableReference {
				first = "declared output " + output.Name + " (" + output.Status + "): " + output.Error
				result.ErrorCode = "plan.artifact_missing"
				if output.Status == deliverableInvalid || output.Status == deliverableUnreadable || output.Status == deliverableUnsupported {
					result.ErrorCode = "plan.artifact_invalid"
				}
				if output.DeliveryStatus == "failed" {
					result.ErrorCode = "plan.delivery_failed"
					first = "local delivery for declared output " + output.Name + " failed after byte verification: " + output.Error
				}
				break
			}
			if output.Status == planDeliverableReference && !output.HandoffReady {
				first = "declared output " + output.Name + " (existence/handoff unverified): " + firstNonEmpty(output.Error, output.ServerPath)
				result.ErrorCode = "plan.handoff_unverified"
				break
			}
		}
		if first == "" {
			first = "declared outputs were not satisfied"
			result.ErrorCode = "plan.artifact_incomplete"
		}
		result.Status = statusFailed
		result.Phase = "collect"
		result.Error = first
	}
	if r.includeOutput {
		result.Log = result.LogText
		result.Listing = result.ListingText
	}
	_ = r.updateRecord(func(record *runRecord) {
		updatePlanRecordTask(record, result)
		record.Status = planRecordSubmissionStatus(ctx, []planTaskResult{result})
		record.State = result.State
		record.Phase = result.Phase
		record.ErrorCode = result.ErrorCode
		record.Error = result.Error
	})
	return result
}

func executionStatusFromState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "completed":
		return statusSucceeded
	case "failed", "error":
		return statusFailed
	case "warning":
		return statusWarning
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

func updatePlanRecordTask(record *runRecord, result planTaskResult) {
	for index := range record.Tasks {
		if record.Tasks[index].ID != result.ID {
			continue
		}
		entry := &record.Tasks[index]
		entry.SessionID = result.Session
		entry.JobID = result.JobID
		entry.State = result.State
		entry.Status = result.Status
		if result.SubmissionStatus != "" {
			entry.SubmissionStatus = result.SubmissionStatus
		}
		entry.Execution = result.ExecutionStatus
		entry.LogGate = result.LogGateStatus
		entry.Artifacts = result.ArtifactStatus
		entry.QCPolicy = result.QC.Policy
		entry.JobConditionKnown = result.JobConditionKnown
		entry.JobConditionCode = result.JobConditionCode
		entry.SYSCC = result.SYSCC
		entry.ErrorCode = result.ErrorCode
		entry.Error = result.Error
		if result.Source != nil {
			sourceCopy := *result.Source
			entry.Source = &sourceCopy
		} else {
			entry.Source = nil
		}
		for _, output := range result.Outputs {
			found := false
			for outIndex := range entry.Outputs {
				if entry.Outputs[outIndex].Name != output.Name {
					continue
				}
				entry.Outputs[outIndex].Deliver = output.Deliver
				entry.Outputs[outIndex].Status = output.Status
				entry.Outputs[outIndex].Source = output.Source
				entry.Outputs[outIndex].Verification = output.Verification
				entry.Outputs[outIndex].DeliveryStatus = output.DeliveryStatus
				entry.Outputs[outIndex].DeliveryPath = output.DeliveryPath
				entry.Outputs[outIndex].SourceSessionID = output.SourceSessionID
				entry.Outputs[outIndex].SourceJobID = output.SourceJobID
				entry.Outputs[outIndex].ServerPath = output.ServerPath
				entry.Outputs[outIndex].LocalPath = output.LocalPath
				entry.Outputs[outIndex].LocalMapped = output.LocalMapped
				entry.Outputs[outIndex].Bytes = output.Bytes
				entry.Outputs[outIndex].SHA256 = output.SHA256
				entry.Outputs[outIndex].Error = output.Error
				entry.Outputs[outIndex].HandoffReady = output.HandoffReady
				found = true
			}
			if !found {
				entry.Outputs = append(entry.Outputs, runRecordOutput{
					TaskID: result.ID, Name: output.Name, Storage: output.Storage,
					StorageRoot: output.StorageRoot, DeclaredPath: output.DeclaredPath,
					Path: output.Path, ServerPath: output.ServerPath, LocalPath: output.LocalPath,
					LocalMapped: output.LocalMapped, Role: output.Role, Verify: output.Verify,
					Allocation: output.Allocation, Deliver: output.Deliver, Status: output.Status, Source: output.Source,
					Verification: output.Verification, DeliveryStatus: output.DeliveryStatus,
					DeliveryPath: output.DeliveryPath, SourceSessionID: output.SourceSessionID,
					SourceJobID: output.SourceJobID, Bytes: output.Bytes, SHA256: output.SHA256,
					Error: output.Error, HandoffReady: output.HandoffReady,
				})
			}
		}
		return
	}
}

type existenceProbe struct {
	Key        string
	OutputName string
	ServerPath string
}

func (r *planRunner) existenceProbe(task plan.Task) (string, []existenceProbe) {
	var probes []existenceProbe
	var builder strings.Builder
	outputs := r.outputs[task.ID]
	for _, output := range task.Outputs {
		resolved, ok := outputs[output.Name]
		if !ok || resolved.Verify != plan.VerifyReference || resolved.LocalMapped || resolved.Allocation != plan.AllocationRun {
			continue
		}
		key := planOutputKey(output.Name)
		probes = append(probes, existenceProbe{Key: key, OutputName: output.Name, ServerPath: resolved.ServerPath})
		fmt.Fprintf(&builder, "%%put VIYA_CLI_FILEEXIST %s=%%sysfunc(fileexist(%s));\n", key, sasStringLiteral(resolved.ServerPath))
	}
	return builder.String(), probes
}

type existenceProbeResult struct {
	Value int
	Valid bool
	Error string
}

// parseExistenceProbes accepts only exact single emitted marker lines from a
// complete SAS log. SAS source echo lines (for example "%put
// VIYA_CLI_FILEEXIST KEY=%sysfunc(...)"), duplicate markers, conflicting
// values, malformed values, and logs that are not complete are untrusted and
// never release a dependent task.
func parseExistenceProbes(logText string, probes []existenceProbe, logComplete bool) map[string]existenceProbeResult {
	results := map[string]existenceProbeResult{}
	if len(probes) == 0 {
		return results
	}
	expected := map[string]existenceProbe{}
	for _, probe := range probes {
		expected[probe.Key] = probe
	}
	if !logComplete {
		for _, probe := range probes {
			results[probe.Key] = existenceProbeResult{Valid: false, Error: "SAS log evidence is not complete; in-pod existence markers are not trusted"}
		}
		return results
	}
	counts := map[string]int{}
	values := map[string][]int{}
	errorsByKey := map[string]string{}
	for _, line := range strings.Split(logText, "\n") {
		trimmed := strings.TrimSpace(line)
		const prefix = "VIYA_CLI_FILEEXIST "
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		rest := strings.TrimPrefix(trimmed, prefix)
		key, valueText, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		if _, wanted := expected[key]; !wanted {
			continue
		}
		counts[key]++
		valueText = strings.TrimSpace(valueText)
		if valueText != "0" && valueText != "1" {
			if errorsByKey[key] == "" {
				errorsByKey[key] = fmt.Sprintf("invalid in-pod existence marker for %s: %q", key, trimmed)
			}
			continue
		}
		value := 0
		if valueText == "1" {
			value = 1
		}
		values[key] = append(values[key], value)
	}
	for _, probe := range probes {
		switch {
		case counts[probe.Key] == 0:
			results[probe.Key] = existenceProbeResult{Valid: false, Error: fmt.Sprintf("no trusted in-pod existence marker found for %s", probe.Key)}
		case counts[probe.Key] > 1:
			results[probe.Key] = existenceProbeResult{Valid: false, Error: fmt.Sprintf("duplicate in-pod existence markers for %s (%d occurrences); refusing to guess", probe.Key, counts[probe.Key])}
		case errorsByKey[probe.Key] != "":
			results[probe.Key] = existenceProbeResult{Valid: false, Error: errorsByKey[probe.Key]}
		case len(values[probe.Key]) == 1:
			results[probe.Key] = existenceProbeResult{Value: values[probe.Key][0], Valid: true}
		default:
			results[probe.Key] = existenceProbeResult{Valid: false, Error: fmt.Sprintf("conflicting or malformed in-pod existence markers for %s", probe.Key)}
		}
	}
	return results
}

// taskProjectRoot reports the declared project root for this task. A storage
// program uses its own storage root; a local program uses the project's first
// declared storage root rather than guessing from an output subdirectory such
// as tfl.
func (r *planRunner) taskProjectRoot(task plan.Task) string {
	storageName := task.Program.Storage
	if storageName == "" && len(r.manifest.Storage) > 0 {
		storageName = r.manifest.Storage[0].Name
	}
	for _, storage := range r.manifest.Storage {
		if storage.Name == storageName {
			return storage.ServerRoot
		}
	}
	return ""
}

// inputPaths resolves the named inputs to SAS server paths. It never reads a
// local byte when a producer output is a remote reference.
func (r *planRunner) inputPaths(task plan.Task) (map[string]string, error) {
	paths := map[string]string{}
	if len(task.Inputs) == 0 {
		return paths, nil
	}
	if r.manifest == nil {
		return nil, fmt.Errorf("named inputs require a project manifest")
	}
	for _, input := range task.Inputs {
		if input.From != "" {
			parts := strings.SplitN(input.From, ".", 2)
			if len(parts) != 2 {
				return nil, fmt.Errorf("input %s reference %q is not task.output", input.Name, input.From)
			}
			resolved, exists := r.outputs[parts[0]][parts[1]]
			if !exists {
				return nil, fmt.Errorf("input %s references unknown artifact %s", input.Name, input.From)
			}
			paths[input.Name] = resolved.ServerPath
			continue
		}
		location, err := r.manifest.Resolve(input.Storage, input.Path, r.mounts)
		if err != nil {
			return nil, fmt.Errorf("input %s: %w", input.Name, err)
		}
		paths[input.Name] = location.ServerPath
	}
	return paths, nil
}

// buildPlanPreamble binds only macro variables and clears standard per-run
// variables that are not bound in this call so a reused session cannot keep a
// stale path. It never emits _SASPROGRAMFILE or rewrites program logic.
func buildPlanPreamble(values map[string]string) (string, error) {
	return buildSASBindingPreamble(values, standardViyaBindingNames())
}

// planBindingResetNames covers every CLI-owned binding used by any task in the
// plan (standard names, per-output keys, input keys) so a shared session never
// carries a previous task's binding into the next task.
func planBindingResetNames(loaded plan.Plan) []string {
	names := append([]string(nil), standardViyaBindingNames()...)
	seen := map[string]struct{}{}
	for _, name := range names {
		seen[name] = struct{}{}
	}
	add := func(name string) {
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}
	for _, task := range loaded.Tasks {
		for _, output := range task.Outputs {
			key := planOutputKey(output.Name)
			add("VIYA_OUTPUT_DIR_" + key)
			add("VIYA_OUTPUT_PATH_" + key)
			add("VIYA_OUTPUT_FILE_" + key)
		}
		for _, input := range task.Inputs {
			add("VIYA_INPUT_" + strings.ToUpper(input.Name))
		}
		for name := range task.Variables {
			if strings.HasPrefix(strings.ToUpper(name), "VIYA_") {
				add(name)
			}
		}
	}
	for _, input := range loaded.WorkflowInputs {
		add("VIYA_INPUT_" + strings.ToUpper(input.Name))
	}
	for _, task := range loaded.Tasks {
		prefix := "VIYA_STEP_" + strings.ToUpper(task.ID)
		add(prefix + "_EXECUTION")
		add(prefix + "_GATE")
		add(prefix + "_ARTIFACTS")
	}
	return names
}

func taskDisplayName(task plan.Task) string {
	if strings.TrimSpace(task.Name) != "" {
		return task.Name
	}
	return task.ID
}

func (r *planRunner) sharedSession(ctx context.Context, group string) (planSessionInfo, error) {
	r.sessionMu.Lock()
	defer r.sessionMu.Unlock()
	if info, exists := r.shared[group]; exists {
		return info, nil
	}
	info, err := r.registry.create(ctx, r.contextID, r.registry.nextName(r.baseName+"-"+group), "shared:"+group)
	if err != nil {
		return planSessionInfo{}, err
	}
	r.shared[group] = info
	return info, nil
}

// lockTaskOutputDirectories serializes steps that share a CLI-managed output
// directory so parallel jobs do not race while creating the same directory.
func (r *planRunner) lockTaskOutputDirectories(task plan.Task) func() {
	dirSet := map[string]struct{}{}
	for _, output := range r.outputs[task.ID] {
		if output.Allocation != plan.AllocationRun || output.ServerPath == "" || output.StorageRoot == "" {
			continue
		}
		dir := posixDir(output.ServerPath)
		rel, ok := serverPathWithinRoot(dir, output.StorageRoot)
		if !ok || rel == "." {
			dirSet[dir] = struct{}{}
			continue
		}
		root := strings.TrimSuffix(output.StorageRoot, "/")
		if output.StorageRoot == "/" {
			root = ""
		}
		segments := strings.Split(rel, "/")
		for index := 1; index <= len(segments); index++ {
			dirSet[root+"/"+strings.Join(segments[:index], "/")] = struct{}{}
		}
	}
	dirs := make([]string, 0, len(dirSet))
	for dir := range dirSet {
		dirs = append(dirs, dir)
	}
	if len(dirs) == 0 {
		return func() {}
	}
	sort.Strings(dirs)
	locks := make([]*sync.Mutex, 0, len(dirs))
	var previous string
	for _, dir := range dirs {
		if dir == previous {
			continue
		}
		previous = dir
		r.outputLocksMu.Lock()
		lock := r.outputLocks[dir]
		if lock == nil {
			lock = &sync.Mutex{}
			r.outputLocks[dir] = lock
		}
		r.outputLocksMu.Unlock()
		locks = append(locks, lock)
	}
	for _, lock := range locks {
		lock.Lock()
	}
	return func() {
		for index := len(locks) - 1; index >= 0; index-- {
			locks[index].Unlock()
		}
	}
}

func (r *planRunner) lockSession(group string) func() {
	r.sessionMu.Lock()
	lock := r.locks[group]
	if lock == nil {
		lock = &sync.Mutex{}
		r.locks[group] = lock
	}
	r.sessionMu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// programForTask returns the exact code submitted. A local file is submitted
// unchanged. A storage program is submitted as a %include reference, and its
// bytes are hashed only when a local mount was actually read.
func (r *planRunner) programForTask(task plan.Task, result *planTaskResult) (string, planProgramSummary, error) {
	summary := planProgramSummary{Source: "file"}
	if task.Program.File != "" {
		programPath := task.Program.File
		if !filepath.IsAbs(programPath) {
			programPath = filepath.Join(r.loaded.Dir, programPath)
		}
		content, err := os.ReadFile(programPath)
		if err != nil {
			return "", summary, fmt.Errorf("read program %s: %w", programPath, err)
		}
		if strings.TrimSpace(string(content)) == "" {
			return "", summary, fmt.Errorf("program %s is empty", programPath)
		}
		summary.File = programPath
		summary.SHA256 = sha256HexBytes(content)
		summary.HashSource = "local-file"
		summary.LocalFileSHA256 = summary.SHA256
		sourceInfo, sourceErr := newProgramSource("", programPath, string(content), string(content), r.manifest, r.mounts)
		if sourceErr != nil {
			return "", summary, sourceErr
		}
		setProgramActualPodRead(&sourceInfo, "compute-job-code", "")
		summary.DerivedPodPath = sourceInfo.DerivedPodPath
		summary.DerivedPodDir = sourceInfo.DerivedPodDir
		summary.DerivedPodStatus = sourceInfo.DerivedPodStatus
		summary.DerivedPodError = sourceInfo.DerivedPodError
		summary.ActualPodRead = sourceInfo.ActualPodReadSource
		result.ProgramFile = programPath
		result.Source = &sourceInfo
		return string(content), summary, nil
	}

	summary.Source = "storage-reference"
	summary.Storage = task.Program.Storage
	summary.Path = task.Program.Path
	if r.manifest == nil {
		return "", summary, fmt.Errorf("storage program %s:%s requires a project manifest", task.Program.Storage, task.Program.Path)
	}
	location, err := r.manifest.Resolve(task.Program.Storage, task.Program.Path, r.mounts)
	if err != nil {
		return "", summary, err
	}
	summary.ServerPath = location.ServerPath
	result.ProgramServerPath = location.ServerPath
	if location.LocalMapped && location.LocalExists {
		if digest, verifyErr := project.VerifyLocal(location, localRootForMount(r.mounts, location.Storage)); verifyErr == nil {
			summary.SHA256 = digest.SHA256
			summary.HashSource = "local-mount"
		} else {
			result.Warnings = append(result.Warnings, "local mount program could not be hashed: "+verifyErr.Error())
		}
	}
	sourceInfo := programSourceInfo{
		Kind:                "storage-reference",
		DerivedPodStatus:    "not_applicable",
		ActualPodReadSource: "storage-reference",
		ActualPodReadPath:   location.ServerPath,
		HashSource:          summary.HashSource,
	}
	result.Source = &sourceInfo
	summary.ActualPodRead = sourceInfo.ActualPodReadSource
	// The gateway receives a reference, not the program body. Never pretend
	// the reference has a verified remote hash.
	code := fmt.Sprintf("%%include %s;", sasStringLiteral(location.ServerPath))
	return code, summary, nil
}

func (r *planRunner) verifyOutputs(task plan.Task, sessionID string, jobID string, probeResults map[string]existenceProbeResult) []planOutputResult {
	results := make([]planOutputResult, 0, len(task.Outputs))
	resolvedMap := r.outputs[task.ID]
	for outputIndex, output := range task.Outputs {
		verify := plan.OutputVerify(output)
		role := effectiveOutputRole(output)
		allocation := plan.OutputAllocation(output)
		entry := planOutputResult{
			Name: output.Name, Storage: output.Storage, Path: output.Path,
			DeclaredPath: output.Path, Role: role, Verify: verify, Allocation: allocation,
			Deliver: strings.ToLower(strings.TrimSpace(output.Deliver)),
		}
		resolved, exists := resolvedMap[output.Name]
		if !exists {
			entry.Status = deliverableUnsupported
			entry.Source = "plan"
			entry.Verification = "unresolved"
			entry.Error = "output was not resolved to an effective path"
			results = append(results, entry)
			continue
		}
		entry.Storage = resolved.Storage
		entry.StorageRoot = resolved.StorageRoot
		entry.Path = resolved.Path
		entry.DeclaredPath = resolved.DeclaredPath
		entry.Role = resolved.Role
		entry.Verify = resolved.Verify
		entry.Allocation = resolved.Allocation
		entry.Deliver = resolved.Deliver
		entry.ServerPath = resolved.ServerPath
		entry.LocalPath = resolved.LocalPath
		entry.LocalMapped = resolved.LocalMapped
		if resolved.LocalError != "" {
			entry.Status = deliverableUnsupported
			entry.Source = "plan"
			entry.Verification = "unresolved"
			entry.Error = resolved.LocalError
			results = append(results, entry)
			continue
		}
		completeVerified := func(content []byte, source, verification string) {
			entry.Status = planDeliverableVerified
			entry.Source = source
			entry.Verification = verification
			entry.HandoffReady = true
			entry.Bytes = int64(len(content))
			entry.SHA256 = sha256HexBytes(content)
			entry.SourceSessionID = sessionID
			entry.SourceJobID = jobID
			if resolved.Deliver == plan.DeliverLocal {
				rel := planDeliveryRelativePath(task.ID, output.Name, resolved.ServerPath, outputIndex)
				saved, err := saveLocalDelivery(r.artifactDir, rel, content)
				if err != nil {
					entry.Status = deliverableUnreadable
					entry.Verification = "bytes-verified-local-delivery-write-failed"
					entry.DeliveryStatus = "failed"
					entry.HandoffReady = false
					entry.Error = err.Error()
					return
				}
				entry.DeliveryStatus = "saved"
				entry.DeliveryPath = saved
			}
		}

		if allocation == plan.AllocationFixed {
			// A fixed or externally managed path cannot prove this run produced
			// the file. It is recorded as a reference only.
			entry.Source = "remote-reference"
			entry.Verification = "reference-only"
			entry.Status = planDeliverableReference
			if resolved.LocalMapped {
				if _, statErr := os.Stat(resolved.LocalPath); statErr == nil {
					digest, verifyErr := project.VerifyLocal(project.Location{
						Storage: resolved.Storage, Path: resolved.Path, ServerPath: resolved.ServerPath,
						LocalPath: resolved.LocalPath, LocalMapped: true, LocalExists: true,
					}, localRootForMount(r.mounts, resolved.Storage))
					if verifyErr != nil {
						entry.Status = deliverableUnreadable
						entry.Error = verifyErr.Error()
						entry.Verification = "local-check-failed"
					} else if err := validateLocalContent(resolved.LocalPath, resolved.LocalPath, digest.Bytes); err != nil {
						entry.Status = deliverableInvalid
						entry.Error = err.Error()
						entry.Verification = "local-format-invalid"
					} else {
						entry.Source = "local-mount"
						entry.Verification = "reference-only-not-this-run"
						entry.Bytes = digest.Bytes
					}
				} else if os.IsNotExist(statErr) {
					entry.Status = deliverableMissing
					entry.Source = "local-mount"
					entry.Verification = "not-found"
					entry.Error = fmt.Sprintf("fixed output %s is not present at %s", output.Name, resolved.ServerPath)
				} else {
					entry.Status = deliverableUnreadable
					entry.Source = "local-mount"
					entry.Verification = "local-stat-failed"
					entry.Error = statErr.Error()
				}
			}
			results = append(results, entry)
			continue
		}

		switch verify {
		case plan.VerifyReference:
			entry.Status = planDeliverableReference
			entry.Source = "remote-reference"
			entry.Verification = "reference-only"
			if resolved.LocalMapped {
				if _, statErr := os.Stat(resolved.LocalPath); statErr == nil {
					digest, verifyErr := project.VerifyLocal(project.Location{
						Storage: resolved.Storage, Path: resolved.Path, ServerPath: resolved.ServerPath,
						LocalPath: resolved.LocalPath, LocalMapped: true, LocalExists: true,
					}, localRootForMount(r.mounts, resolved.Storage))
					if verifyErr != nil {
						entry.Status = deliverableUnreadable
						entry.Source = "local-mount"
						entry.Verification = "local-check-failed"
						entry.Error = verifyErr.Error()
					} else if err := validateLocalContent(resolved.LocalPath, resolved.LocalPath, digest.Bytes); err != nil {
						entry.Status = deliverableInvalid
						entry.Source = "local-mount"
						entry.Verification = "local-format-invalid"
						entry.Error = err.Error()
					} else {
						entry.Source = "local-mount"
						entry.Verification = "existence-and-format-check"
						entry.Bytes = digest.Bytes
						entry.SHA256 = digest.SHA256
						entry.HandoffReady = true
					}
				} else if os.IsNotExist(statErr) {
					entry.Status = deliverableMissing
					entry.Source = "local-mount"
					entry.Verification = "not-found"
					entry.Error = fmt.Sprintf("declared output %s was not found at %s", output.Name, resolved.ServerPath)
				} else {
					entry.Status = deliverableUnreadable
					entry.Source = "local-mount"
					entry.Verification = "local-stat-failed"
					entry.Error = statErr.Error()
				}
			} else if probe, ok := probeResults[planOutputKey(output.Name)]; ok {
				entry.Source = "compute-pod-probe"
				entry.Verification = "pod-existence-check"
				if !probe.Valid {
					entry.HandoffReady = false
					entry.Verification = "pod-existence-check-untrusted"
					entry.Error = probe.Error
				} else if probe.Value == 1 {
					entry.HandoffReady = true
				} else {
					entry.Status = deliverableMissing
					entry.Verification = "pod-existence-check-missing"
					entry.Error = fmt.Sprintf("the in-pod existence check reported %s missing at %s", output.Name, resolved.ServerPath)
				}
			} else {
				entry.HandoffReady = false
				entry.Error = "reference path was recorded, but no trusted in-pod existence marker confirmed the file"
			}
			results = append(results, entry)
		case plan.VerifyBytes:
			if !resolved.LocalMapped {
				if sessionID != "" && sdkSupportsComputeFileRead(r.client) {
					readCtx, cancelRead := context.WithTimeout(context.Background(), 2*time.Minute)
					content, readErr := readComputeFileViaSession(readCtx, r.client, sessionID, resolved.ServerPath, maxComputeFileReadBytes)
					cancelRead()
					if readErr != nil {
						entry.Status = deliverableUnreadable
						entry.Source = "compute-file-session"
						entry.Verification = "compute-file-read-failed"
						entry.Error = readErr.Error()
						results = append(results, entry)
						continue
					}
					if formatErr := validateComputeFileFormat(firstNonEmpty(resolved.Path, output.Name), content.Content, content.ContentType); formatErr != nil {
						entry.Status = deliverableInvalid
						entry.Source = "compute-file-session"
						entry.Verification = "compute-file-format-invalid"
						entry.Error = formatErr.Error()
						entry.Bytes = content.Bytes
						entry.SHA256 = content.SHA256
						results = append(results, entry)
						continue
					}
					completeVerified(content.Content, "compute-file-session", "compute-file-sha256-and-format")
					results = append(results, entry)
					continue
				}
				entry.Status = deliverableUnsupported
				entry.Source = "remote-reference"
				entry.Verification = "reference-only"
				entry.Error = "storage is not mapped on this machine and no Compute file read channel is available; bytes cannot be verified"
				results = append(results, entry)
				continue
			}
			entry.Source = "local-mount"
			if _, statErr := os.Stat(resolved.LocalPath); statErr != nil {
				if os.IsNotExist(statErr) {
					entry.Status = deliverableMissing
					entry.Verification = "not-found"
				} else {
					entry.Status = deliverableUnreadable
					entry.Verification = "local-stat-failed"
				}
				entry.Error = fmt.Sprintf("declared output %s is not at %s: %v", output.Name, resolved.LocalPath, statErr)
				results = append(results, entry)
				continue
			}
			location := project.Location{
				Storage: resolved.Storage, Path: resolved.Path, ServerPath: resolved.ServerPath,
				LocalPath: resolved.LocalPath, LocalMapped: true, LocalExists: true,
			}
			digest, verifyErr := project.VerifyLocal(location, localRootForMount(r.mounts, resolved.Storage))
			if verifyErr != nil {
				entry.Status = deliverableUnreadable
				entry.Verification = "local-read-failed"
				entry.Error = verifyErr.Error()
				results = append(results, entry)
				continue
			}
			if resolved.Deliver == plan.DeliverLocal {
				content, readErr := readLocalOutputBytes(resolved.LocalPath, maxBatchDeliverableBytes)
				if readErr != nil {
					entry.Status = deliverableUnreadable
					entry.Verification = "bytes-verified-local-delivery-read-failed"
					entry.DeliveryStatus = "failed"
					entry.Error = readErr.Error()
					results = append(results, entry)
					continue
				}
				if err := validateDeliverableBytes(firstNonEmpty(resolved.Path, output.Name), content); err != nil {
					entry.Status = deliverableInvalid
					entry.Verification = "local-format-invalid"
					entry.DeliveryStatus = "failed"
					entry.Error = err.Error()
					entry.Bytes = int64(len(content))
					entry.SHA256 = sha256HexBytes(content)
					results = append(results, entry)
					continue
				}
				if sha256HexBytes(content) != digest.SHA256 || int64(len(content)) != digest.Bytes {
					entry.Status = deliverableUnreadable
					entry.Verification = "bytes-verified-local-delivery-read-inconsistent"
					entry.DeliveryStatus = "failed"
					entry.Error = fmt.Sprintf("local output %s changed between verification and local delivery read", resolved.LocalPath)
					results = append(results, entry)
					continue
				}
				completeVerified(content, "local-mount", "sha256-and-format")
				results = append(results, entry)
				continue
			}
			if err := validateLocalContent(resolved.LocalPath, resolved.LocalPath, digest.Bytes); err != nil {
				entry.Status = deliverableInvalid
				entry.Verification = "local-format-invalid"
				entry.Error = err.Error()
				entry.Bytes = digest.Bytes
				entry.SHA256 = digest.SHA256
				results = append(results, entry)
				continue
			}
			entry.Status = planDeliverableVerified
			entry.Source = "local-mount"
			entry.Verification = "sha256-and-format"
			entry.HandoffReady = true
			entry.Bytes = digest.Bytes
			entry.SHA256 = digest.SHA256
			entry.SourceSessionID = sessionID
			entry.SourceJobID = jobID
			results = append(results, entry)
		}
	}
	return results
}

func sasStringLiteral(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `""`)
	return `"` + escaped + `"`
}

func posixDir(serverPath string) string {
	index := strings.LastIndex(serverPath, "/")
	if index <= 0 {
		return "/"
	}
	return serverPath[:index]
}

func writePlanRunOutput(w io.Writer, output string, result planRunResult, code int) error {
	normalized, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if normalized == "json" {
		if err := writeJSON(w, result); err != nil {
			return err
		}
	} else if err := writePlanRunText(w, result); err != nil {
		return err
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
}

func writePlanRunText(w io.Writer, result planRunResult) error {
	if result.Error != "" {
		if _, err := fmt.Fprintf(w, "error: %s\n", result.Error); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "workflow: %s\n", firstNonEmpty(result.Name, result.File)); err != nil {
		return err
	}
	if result.Status != "" {
		if _, err := fmt.Fprintf(w, "status: %s\n", result.Status); err != nil {
			return err
		}
	}
	if result.QC.Status != "" {
		if _, err := fmt.Fprintf(w, "qc: %s (policy: %s, errors: %d, warnings: %d)\n", result.QC.Status, result.QC.Policy, result.QC.Errors, result.QC.Warnings); err != nil {
			return err
		}
	}
	for _, task := range result.Tasks {
		line := fmt.Sprintf("task %s: %s", task.ID, task.Status)
		if task.Session != "" {
			line += " (session " + task.Session + ")"
		}
		if task.JobID != "" {
			line += " job " + task.JobID
		}
		if task.Error != "" {
			line += " - " + task.Error
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
		for _, output := range task.Outputs {
			if _, err := fmt.Fprintf(w, "  output %s: %s (%s)\n", output.Name, output.Status, firstNonEmpty(output.ServerPath, output.Path)); err != nil {
				return err
			}
		}
		for _, diagnostic := range task.Diagnostics {
			if diagnostic.Severity == "note" || diagnostic.Severity == "warning" {
				continue
			}
			line := diagnostic.LogLine
			if line == 0 {
				line = diagnostic.Line
			}
			if diagnostic.SourceFile != "" && diagnostic.SourceLine > 0 {
				if _, err := fmt.Fprintf(w, "  %s: %s:%d (log line %d): %s\n", diagnostic.Severity, diagnostic.SourceFile, diagnostic.SourceLine, line, diagnostic.Message); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintf(w, "  %s (log line %d): %s\n", diagnostic.Severity, line, diagnostic.Message); err != nil {
				return err
			}
		}
	}
	if result.Deliverables.Status != "" && result.Deliverables.Status != deliverableNotRequested {
		if _, err := fmt.Fprintf(w, "deliverables: %s (%d/%d)\n", result.Deliverables.Status, result.Deliverables.Collected, result.Deliverables.Expected); err != nil {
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
