package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dingdayu/go-viya"
)

const (
	runRecordSchemaVersion = 1
	runRecordFilename      = "run-record.json"
)

// Submission status vocabulary shared by run records and recovery. A local
// wait timeout never turns accepted work into a failure of remote execution,
// and a lost submission response is submission_unknown, never "not submitted".
const (
	submissionNotSubmitted     = "not_submitted"
	submissionSubmitting       = "submitting"
	submissionRejected         = "submission_rejected"
	submissionAccepted         = "accepted"
	submissionUnknown          = "submission_unknown"
	submissionRemoteTerminated = "remote_terminated"
)

// classifySubmitError distinguishes an explicit client/service rejection from
// an uncertain submission result. A 4xx response (except 408) is an explicit
// rejection; network errors, timeouts, 5xx, and ambiguous failures leave the
// submission result unknown and must not be retried automatically.
func classifySubmitError(err error) string {
	if err == nil {
		return submissionAccepted
	}
	apiErr, ok := viya.AsAPIError(err)
	if ok && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 && apiErr.StatusCode != 408 {
		return submissionRejected
	}
	return submissionUnknown
}

type runEnvironment struct {
	Endpoint    string `json:"endpoint,omitempty"`
	ContextID   string `json:"contextId,omitempty"`
	ContextName string `json:"contextName,omitempty"`
	Profile     string `json:"profile,omitempty"`
	Backend     string `json:"backend,omitempty"`
}

type runSourceProgram struct {
	Kind                string `json:"kind,omitempty"`
	LocalFile           string `json:"localFile,omitempty"`
	LocalFileSHA256     string `json:"localFileSha256,omitempty"`
	SubmittedCodeSHA256 string `json:"submittedCodeSha256,omitempty"`
	DerivedPodPath      string `json:"derivedPodPath,omitempty"`
	DerivedPodDir       string `json:"derivedPodDir,omitempty"`
	DerivedPodStatus    string `json:"derivedPodStatus,omitempty"`
	DerivedPodError     string `json:"derivedPodError,omitempty"`
	ActualPodReadSource string `json:"actualPodReadSource,omitempty"`
	ActualPodReadPath   string `json:"actualPodReadPath,omitempty"`
	HashSource          string `json:"hashSource,omitempty"`
	PodSourceVerified   bool   `json:"podSourceVerified,omitempty"`
}

type runSource struct {
	Operation      string           `json:"operation,omitempty"`
	PlanPath       string           `json:"planPath,omitempty"`
	PlanSHA256     string           `json:"planSha256,omitempty"`
	ProjectPath    string           `json:"projectPath,omitempty"`
	ProjectSHA256  string           `json:"projectSha256,omitempty"`
	ProgramFile    string           `json:"programFile,omitempty"`
	ProgramServer  string           `json:"programServerPath,omitempty"`
	ProgramSHA256  string           `json:"programSha256,omitempty"`
	CodeSHA256     string           `json:"codeSha256,omitempty"`
	RequestID      string           `json:"requestId,omitempty"`
	RequestVersion int              `json:"requestVersion,omitempty"`
	ProgramSource  runSourceProgram `json:"programSource,omitempty"`
}

type runRecordIDs struct {
	ContextID string `json:"contextId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	JobID     string `json:"jobId,omitempty"`
	FileSetID string `json:"fileSetId,omitempty"`
	RequestID string `json:"requestId,omitempty"`
}

type runRecordOutput struct {
	TaskID          string `json:"taskId,omitempty"`
	Name            string `json:"name"`
	Storage         string `json:"storage,omitempty"`
	StorageRoot     string `json:"storageRoot,omitempty"`
	DeclaredPath    string `json:"declaredPath,omitempty"`
	Path            string `json:"path,omitempty"`
	ServerPath      string `json:"serverPath,omitempty"`
	LocalPath       string `json:"localPath,omitempty"`
	LocalMapped     bool   `json:"localMapped,omitempty"`
	Role            string `json:"role,omitempty"`
	Verify          string `json:"verify,omitempty"`
	Allocation      string `json:"allocation,omitempty"`
	Deliver         string `json:"deliver,omitempty"`
	Status          string `json:"status,omitempty"`
	Source          string `json:"source,omitempty"`
	Verification    string `json:"verification,omitempty"`
	DeliveryStatus  string `json:"deliveryStatus,omitempty"`
	DeliveryPath    string `json:"deliveryPath,omitempty"`
	SourceSessionID string `json:"sourceSessionId,omitempty"`
	SourceJobID     string `json:"sourceJobId,omitempty"`
	Bytes           int64  `json:"bytes,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	Error           string `json:"error,omitempty"`
	HandoffReady    bool   `json:"handoffReady,omitempty"`
	ObservedSHA256  string `json:"observedSha256,omitempty"`
	OriginalSHA256  string `json:"originalSha256,omitempty"`
	HashCheck       string `json:"hashCheck,omitempty"`
	RecoveredPath   string `json:"recoveredPath,omitempty"`
}

type runRecordTask struct {
	ID                string             `json:"id"`
	SessionID         string             `json:"sessionId,omitempty"`
	JobID             string             `json:"jobId,omitempty"`
	State             string             `json:"state,omitempty"`
	Status            string             `json:"status,omitempty"`
	SubmissionStatus  string             `json:"submissionStatus,omitempty"`
	Execution         string             `json:"executionStatus,omitempty"`
	LogGate           string             `json:"logGateStatus,omitempty"`
	Artifacts         string             `json:"artifactStatus,omitempty"`
	ErrorCode         string             `json:"errorCode,omitempty"`
	Error             string             `json:"error,omitempty"`
	Outputs           []runRecordOutput  `json:"outputs,omitempty"`
	SubmittedAt       string             `json:"submittedAt,omitempty"`
	QCPolicy          string             `json:"qcPolicy,omitempty"`
	JobConditionKnown bool               `json:"jobConditionKnown,omitempty"`
	JobConditionCode  int                `json:"jobConditionCode,omitempty"`
	SYSCC             *int               `json:"syscc,omitempty"`
	Source            *programSourceInfo `json:"source,omitempty"`
}

// runRecord is the durable, non-secret local operational record written before
// remote resources are created and updated as soon as IDs are known. It is the
// input for read-only recovery and binds recovery to the original endpoint,
// backend, plan/project, and IDs.
// runRecordWorkflowScope persists the selected workflow scope and effective
// acceptance set so read-only recovery does not depend on the original YAML
// still existing on the recovery machine. A nil pointer on an older
// sas-workflow record means this information was not recorded.
type runRecordWorkflowScope struct {
	Target             string   `json:"target,omitempty"`
	SelectedSteps      []string `json:"selectedSteps"`
	AcceptanceRequired []string `json:"acceptanceRequired"`
	AcceptanceExplicit bool     `json:"acceptanceExplicit,omitempty"`
}

type runRecord struct {
	SchemaVersion      int                     `json:"schemaVersion"`
	Kind               string                  `json:"kind"`
	RunID              string                  `json:"runId,omitempty"`
	CreatedAt          string                  `json:"createdAt"`
	UpdatedAt          string                  `json:"updatedAt"`
	Backend            string                  `json:"backend"`
	Status             string                  `json:"status"`
	Phase              string                  `json:"phase,omitempty"`
	ErrorCode          string                  `json:"errorCode,omitempty"`
	Error              string                  `json:"error,omitempty"`
	Environment        runEnvironment          `json:"environment"`
	Source             runSource               `json:"source"`
	IDs                runRecordIDs            `json:"ids"`
	Tasks              []runRecordTask         `json:"tasks,omitempty"`
	Outputs            []runRecordOutput       `json:"outputs,omitempty"`
	ExpectedFiles      []string                `json:"expectedFiles,omitempty"`
	ExpectNAS          []runRecordOutput       `json:"expectedNasOutputs,omitempty"`
	LogFile            string                  `json:"logFile,omitempty"`
	SourceVerification string                  `json:"sourceVerification,omitempty"`
	FormalDelivery     bool                    `json:"formalDelivery,omitempty"`
	LogNAS             *runRecordOutput        `json:"logNasOutput,omitempty"`
	Inputs             map[string]string       `json:"inputs,omitempty"`
	NextStep           string                  `json:"nextStep,omitempty"`
	Warnings           []string                `json:"warnings,omitempty"`
	ArtifactDir        string                  `json:"artifactDir,omitempty"`
	State              string                  `json:"remoteState,omitempty"`
	InputSHA256        string                  `json:"inputSha256,omitempty"`
	LogSHA256          string                  `json:"logSha256,omitempty"`
	QCPolicy           string                  `json:"qcPolicy,omitempty"`
	WorkflowScope      *runRecordWorkflowScope `json:"workflowScope,omitempty"`
	JobConditionKnown  bool                    `json:"jobConditionKnown,omitempty"`
	JobConditionCode   int                     `json:"jobConditionCode,omitempty"`
	SYSCC              *int                    `json:"syscc,omitempty"`
}

// runRecorder serializes durable record updates for one operation.
type runRecorder struct {
	mu     sync.Mutex
	path   string
	record runRecord
	err    error
}

func newRunRecorder(dir, kind, runID string) (*runRecorder, error) {
	path := ""
	if strings.TrimSpace(dir) != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create run record directory: %w", err)
		}
		path = filepath.Join(dir, runRecordFilename)
	} else {
		stateDir, err := defaultRunStateDir()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return nil, fmt.Errorf("create run state directory: %w", err)
		}
		path = filepath.Join(stateDir, kind+"-"+runID+".json")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	record := runRecord{
		SchemaVersion: runRecordSchemaVersion,
		Kind:          kind,
		RunID:         runID,
		CreatedAt:     now,
		UpdatedAt:     now,
		Status:        submissionNotSubmitted,
		ArtifactDir:   dir,
	}
	recorder := &runRecorder{path: path, record: record}
	recorder.record.NextStep = runRecordNextStep(record, path)
	if err := recorder.writeLocked(); err != nil {
		return nil, err
	}
	return recorder, nil
}

func defaultRunStateDir() (string, error) {
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		return filepath.Join(cache, "viya-cli", "runs"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot determine a local state directory for the run record")
	}
	return filepath.Join(home, ".viya-cli", "runs"), nil
}

func (r *runRecorder) Path() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.path
}

func (r *runRecorder) Err() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *runRecorder) Snapshot() runRecord {
	if r == nil {
		return runRecord{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.record
}

func (r *runRecorder) Update(fn func(*runRecord)) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(&r.record)
	r.record.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	r.record.NextStep = runRecordNextStep(r.record, r.path)
	return r.writeLocked()
}

func (r *runRecorder) writeLocked() error {
	r.record.SchemaVersion = runRecordSchemaVersion
	r.record.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if r.record.NextStep == "" {
		r.record.NextStep = runRecordNextStep(r.record, r.path)
	}
	content, err := json.MarshalIndent(r.record, "", "  ")
	if err != nil {
		r.err = err
		return err
	}
	if err := writeFileAtomic(r.path, content, 0o600); err != nil {
		r.err = fmt.Errorf("write run record %s: %w", r.path, err)
		return r.err
	}
	return nil
}

func runRecordNextStep(record runRecord, recordPath string) string {
	if strings.TrimSpace(recordPath) != "" {
		return fmt.Sprintf("viya-cli recover --run-record %s", recordPath)
	}
	if record.ArtifactDir == "" {
		return "no persisted run record was requested; pass --artifact-dir on the next run to enable read-only recovery"
	}
	return fmt.Sprintf("viya-cli recover --run-record %s", filepath.Join(record.ArtifactDir, runRecordFilename))
}

func normalizeEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return strings.TrimRight(trimmed, "/")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String()
}

func loadRunRecord(path string) (runRecord, string, error) {
	var record runRecord
	if strings.TrimSpace(path) == "" {
		return record, "", fmt.Errorf("--run-record is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return record, "", fmt.Errorf("read run record %s: %w", path, err)
	}
	recordPath := path
	if info.IsDir() {
		recordPath = filepath.Join(path, runRecordFilename)
	}
	content, err := os.ReadFile(recordPath)
	if err != nil {
		return record, "", fmt.Errorf("read run record %s: %w", recordPath, err)
	}
	if err := json.Unmarshal(content, &record); err != nil {
		return record, "", fmt.Errorf("parse run record %s: %w", recordPath, err)
	}
	if record.SchemaVersion != runRecordSchemaVersion {
		return record, recordPath, fmt.Errorf("unsupported run record schemaVersion %d; this CLI supports %d", record.SchemaVersion, runRecordSchemaVersion)
	}
	if strings.TrimSpace(record.Kind) == "" || strings.TrimSpace(record.Backend) == "" {
		return record, recordPath, fmt.Errorf("run record %s is missing its operation kind or backend", recordPath)
	}
	expectedBackend := map[string]string{
		"run": "compute", "sas-workflow": "compute",
		"batch-run": "batch", "batch-collect": "batch",
		"job-execute": "job-execution",
	}[record.Kind]
	if expectedBackend == "" {
		return record, recordPath, fmt.Errorf("run record %s has unsupported kind %q", recordPath, record.Kind)
	}
	if record.Backend != expectedBackend {
		return record, recordPath, fmt.Errorf("run record %s binds kind %s to backend %s, not %s; refusing to switch execution backend", recordPath, record.Kind, record.Backend, expectedBackend)
	}
	return record, recordPath, nil
}

func writeRunCheckpointFile(dir, name string, value any) error {
	return writeRunCheckpoint(dir, name, value)
}
