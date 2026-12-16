package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
)

type planArtifactManifest struct {
	SchemaVersion int                `json:"schemaVersion"`
	Kind          string             `json:"kind"`
	RunID         string             `json:"runId,omitempty"`
	CreatedAt     string             `json:"createdAt"`
	Name          string             `json:"name,omitempty"`
	PlanPath      string             `json:"planPath,omitempty"`
	PlanSHA256    string             `json:"planSha256"`
	ProjectPath   string             `json:"projectPath,omitempty"`
	ProjectSHA256 string             `json:"projectSha256,omitempty"`
	Workflow      *workflowSummary   `json:"workflow,omitempty"`
	ContextID     string             `json:"contextId,omitempty"`
	ContextName   string             `json:"contextName,omitempty"`
	Status        string             `json:"status,omitempty"`
	QC            qcSummary          `json:"qc"`
	Deliverables  deliverableBundle  `json:"deliverables"`
	Sessions      []planSessionInfo  `json:"sessions,omitempty"`
	Tasks         []planArtifactTask `json:"tasks,omitempty"`
	Warnings      []string           `json:"warnings,omitempty"`
	Error         string             `json:"error,omitempty"`
	ErrorCode     string             `json:"errorCode,omitempty"`
	Phase         string             `json:"phase,omitempty"`
	ArtifactError string             `json:"artifactError,omitempty"`
}

type planArtifactTask struct {
	ID                string             `json:"id"`
	Name              string             `json:"name,omitempty"`
	Session           string             `json:"session,omitempty"`
	SessionMode       string             `json:"sessionMode,omitempty"`
	Accepted          bool               `json:"accepted"`
	JobID             string             `json:"jobId,omitempty"`
	State             string             `json:"state,omitempty"`
	Status            string             `json:"status,omitempty"`
	JobConditionCode  int                `json:"jobConditionCode"`
	JobConditionKnown bool               `json:"jobConditionKnown"`
	QC                qcSummary          `json:"qc"`
	Evidence          evidenceBundle     `json:"evidence"`
	ProgramSource     string             `json:"programSource,omitempty"`
	ProgramSHA256     string             `json:"programSha256,omitempty"`
	ProgramHashSource string             `json:"programHashSource,omitempty"`
	LogSHA256         string             `json:"logSha256,omitempty"`
	ListingSHA256     string             `json:"listingSha256,omitempty"`
	Outputs           []planOutputResult `json:"outputs,omitempty"`
	BlockedBy         []string           `json:"blockedBy,omitempty"`
	Error             string             `json:"error,omitempty"`
	ErrorCode         string             `json:"errorCode,omitempty"`
	ArtifactDir       string             `json:"artifactDir,omitempty"`
}

type planArtifactState struct {
	tasks      []planArtifactTask
	projectSHA string
}

// writePlanArtifacts writes the plan, project, result, manifest, and per-task
// evidence into a new run directory. Every file is created exclusively so a
// same-named earlier file can never be mistaken for this run's product.
func writePlanArtifacts(dir string, loaded plan.Plan, manifest *project.Manifest, result planRunResult) (string, planArtifactState, error) {
	state := planArtifactState{}
	if dir == "" {
		return "", state, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", state, fmt.Errorf("create artifact directory: %w", err)
	}
	planName := "plan"
	if loaded.Kind == plan.KindWorkflow {
		planName = "workflow"
	}
	ext := strings.ToLower(filepath.Ext(loaded.Path))
	if ext != "" {
		planName += ext
	} else {
		planName += ".yaml"
	}
	if err := writeFileExclusive(filepath.Join(dir, planName), loaded.Raw, 0o600); err != nil {
		return "", state, fmt.Errorf("write %s: %w", planName, err)
	}
	if manifest != nil && loaded.Kind != plan.KindWorkflow {
		content := manifest.Content
		if err := writeFileExclusive(filepath.Join(dir, "project"+artifactExtension(manifest.Path)), content, 0o600); err != nil {
			return "", state, fmt.Errorf("write project copy: %w", err)
		}
		state.projectSHA = sha256HexBytes(content)
	}

	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", state, fmt.Errorf("encode result.json: %w", err)
	}
	if err := writeFileExclusive(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return "", state, fmt.Errorf("write result.json: %w", err)
	}

	index := 0
	tasks := make([]planArtifactTask, 0, len(result.Tasks))
	for _, task := range result.Tasks {
		index++
		entry := planArtifactTask{
			ID:                task.ID,
			Name:              task.Name,
			Session:           task.Session,
			SessionMode:       task.SessionMode,
			Accepted:          task.Accepted,
			JobID:             task.JobID,
			State:             task.State,
			Status:            task.Status,
			JobConditionCode:  task.JobConditionCode,
			JobConditionKnown: task.JobConditionKnown,
			QC:                task.QC,
			Evidence:          task.Evidence,
			ProgramSource:     task.ProgramSource,
			ProgramSHA256:     task.ProgramSHA256,
			ProgramHashSource: task.ProgramHashSource,
			LogSHA256:         evidenceHash(task.Evidence.Log, task.LogText),
			ListingSHA256:     evidenceHash(task.Evidence.Listing, task.ListingText),
			Outputs:           task.Outputs,
			BlockedBy:         task.BlockedBy,
			Error:             task.Error,
			ErrorCode:         task.ErrorCode,
		}
		taskDir := filepath.Join(dir, "tasks", fmt.Sprintf("%02d-%s", index, sanitizeArtifactName(task.ID)))
		if err := os.MkdirAll(taskDir, 0o700); err != nil {
			return "", state, fmt.Errorf("create task artifact directory: %w", err)
		}
		entry.ArtifactDir = taskDir
		if task.ProgramText != "" {
			if err := writeFileExclusive(filepath.Join(taskDir, "program.sas"), []byte(task.ProgramText), 0o600); err != nil {
				return "", state, fmt.Errorf("write %s program.sas: %w", task.ID, err)
			}
		}
		if task.Evidence.Log.Status == evidenceComplete || task.Evidence.Log.Status == evidencePartial {
			if err := writeFileExclusive(filepath.Join(taskDir, "log.txt"), []byte(task.LogText), 0o600); err != nil {
				return "", state, fmt.Errorf("write %s log.txt: %w", task.ID, err)
			}
		}
		if task.ListingText != "" && (task.Evidence.Listing.Status == evidenceComplete || task.Evidence.Listing.Status == evidencePartial) {
			if err := writeFileExclusive(filepath.Join(taskDir, "listing.txt"), []byte(task.ListingText), 0o600); err != nil {
				return "", state, fmt.Errorf("write %s listing.txt: %w", task.ID, err)
			}
		}
		taskResult, err := json.MarshalIndent(task, "", "  ")
		if err != nil {
			return "", state, fmt.Errorf("encode %s result.json: %w", task.ID, err)
		}
		if err := writeFileExclusive(filepath.Join(taskDir, "result.json"), taskResult, 0o600); err != nil {
			return "", state, fmt.Errorf("write %s result.json: %w", task.ID, err)
		}
		tasks = append(tasks, entry)
	}
	state.tasks = tasks

	manifestJSON, err := planArtifactManifestJSON(loaded, manifest, result, state)
	if err != nil {
		return "", state, err
	}
	if err := writeFileExclusive(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return "", state, fmt.Errorf("write manifest.json: %w", err)
	}
	return filepath.Clean(dir), state, nil
}

// rewritePlanResultArtifacts updates result.json and manifest.json after a
// late cleanup decision (for example, a kept session warning). The directory is
// owned and locked by this run; other evidence files remain exclusive.
func rewritePlanResultArtifacts(dir string, loaded plan.Plan, manifest *project.Manifest, result planRunResult, state planArtifactState) error {
	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return fmt.Errorf("encode result.json: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return fmt.Errorf("rewrite result.json: %w", err)
	}
	manifestJSON, err := planArtifactManifestJSON(loaded, manifest, result, state)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return fmt.Errorf("rewrite manifest.json: %w", err)
	}
	return nil
}

func planArtifactManifestJSON(loaded plan.Plan, manifest *project.Manifest, result planRunResult, state planArtifactState) ([]byte, error) {
	manifestOut := planArtifactManifest{
		SchemaVersion: cliResultSchemaVersion,
		Kind:          loaded.Kind,
		RunID:         result.RunID,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Name:          result.Name,
		PlanPath:      loaded.Path,
		PlanSHA256:    sha256HexBytes(loaded.Raw),
		ProjectPath:   firstNonEmpty(result.Project, manifestPath(manifest)),
		ProjectSHA256: state.projectSHA,
		Workflow:      result.Workflow,
		ContextID:     result.ContextID,
		ContextName:   result.ContextName,
		Status:        result.Status,
		QC:            result.QC,
		Deliverables:  result.Deliverables,
		Sessions:      result.Sessions,
		Tasks:         state.tasks,
		Warnings:      result.Warnings,
		Error:         result.Error,
		ErrorCode:     result.ErrorCode,
		Phase:         result.Phase,
		ArtifactError: result.ArtifactError,
	}
	manifestJSON, err := json.MarshalIndent(manifestOut, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode manifest.json: %w", err)
	}
	return manifestJSON, nil
}

func artifactExtension(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return ".yaml"
	}
	return ext
}

func manifestPath(manifest *project.Manifest) string {
	if manifest == nil {
		return ""
	}
	return manifest.Path
}
