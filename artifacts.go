package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/dingdayu/go-viya"
)

type artifactManifest struct {
	SchemaVersion     int                     `json:"schemaVersion"`
	Kind              string                  `json:"kind,omitempty"`
	RunID             string                  `json:"runId,omitempty"`
	CreatedAt         string                  `json:"createdAt"`
	ProgramSHA256     string                  `json:"programSha256"`
	LogSHA256         string                  `json:"logSha256,omitempty"`
	ListingSHA256     string                  `json:"listingSha256,omitempty"`
	ContextID         string                  `json:"contextId,omitempty"`
	ContextName       string                  `json:"contextName,omitempty"`
	ContextSource     string                  `json:"contextSource,omitempty"`
	SessionID         string                  `json:"sessionId,omitempty"`
	JobID             string                  `json:"jobId,omitempty"`
	State             string                  `json:"state,omitempty"`
	Status            string                  `json:"status,omitempty"`
	JobConditionCode  int                     `json:"jobConditionCode"`
	JobConditionKnown bool                    `json:"jobConditionKnown"`
	SYSCC             *int                    `json:"syscc,omitempty"`
	QC                qcSummary               `json:"qc"`
	Evidence          evidenceBundle          `json:"evidence"`
	Diagnostics       int                     `json:"diagnostics"`
	Artifacts         map[string]artifactFile `json:"artifacts,omitempty"`
	Error             string                  `json:"error,omitempty"`
	ErrorCode         string                  `json:"errorCode,omitempty"`
	Phase             string                  `json:"phase,omitempty"`
	ArtifactError     string                  `json:"artifactError,omitempty"`
}

type artifactFile struct {
	Path   string `json:"path"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
	Status string `json:"status"`
}

// writeSASArtifacts writes the program, Compute output, result, and manifest for
// one SAS execution. kind identifies the calling command so a bundle can be told
// apart without reading result.json.
func writeSASArtifacts(dir string, kind string, program string, result runResult, diagnostics []sasDiagnostic) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create artifact directory: %w", err)
	}

	files := map[string]artifactFile{}
	writeFile := func(name string, content []byte) error {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
		files[name] = artifactFile{Path: name, Bytes: len(content), SHA256: sha256HexBytes(content), Status: "collected"}
		return nil
	}

	if err := writeFile("program.sas", []byte(program)); err != nil {
		return "", err
	}
	// A missing log is not an empty log. Only persist evidence that was
	// actually collected; the manifest records the missing/partial status.
	if result.Evidence.Log.Status != evidenceMissing && result.Evidence.Log.Status != evidenceNotRequested && result.Evidence.Log.Status != evidenceEmpty {
		if err := writeFile("log.txt", []byte(result.Log)); err != nil {
			return "", err
		}
	}
	if result.Evidence.Listing.Status != evidenceMissing && result.Evidence.Listing.Status != evidenceNotRequested && result.Evidence.Listing.Status != evidenceEmpty {
		if err := writeFile("listing.txt", []byte(result.Listing)); err != nil {
			return "", err
		}
	}

	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode result.json: %w", err)
	}
	if err := writeFile("result.json", resultJSON); err != nil {
		return "", err
	}

	manifest := artifactManifest{
		SchemaVersion:     cliResultSchemaVersion,
		Kind:              kind,
		RunID:             result.RunID,
		CreatedAt:         time.Now().UTC().Format(time.RFC3339),
		ProgramSHA256:     sha256Hex(program),
		LogSHA256:         evidenceHash(result.Evidence.Log, result.Log),
		ListingSHA256:     evidenceHash(result.Evidence.Listing, result.Listing),
		ContextID:         result.ContextID,
		ContextName:       result.ContextName,
		ContextSource:     result.ContextSource,
		SessionID:         result.SessionID,
		JobID:             result.JobID,
		State:             result.State,
		Status:            result.Status,
		JobConditionCode:  result.JobConditionCode,
		JobConditionKnown: result.JobConditionKnown,
		SYSCC:             result.SYSCC,
		QC:                result.QC,
		Evidence:          result.Evidence,
		Diagnostics:       len(diagnostics),
		Artifacts:         files,
		Error:             result.Error,
		ErrorCode:         result.ErrorCode,
		Phase:             result.Phase,
		ArtifactError:     result.ArtifactError,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode manifest.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return "", fmt.Errorf("write manifest.json: %w", err)
	}

	return filepath.Clean(dir), nil
}

func evidenceHash(part evidencePart, text string) string {
	switch part.Status {
	case evidenceComplete, evidencePartial:
		if part.SHA256 != "" {
			return part.SHA256
		}
		return sha256Hex(text)
	case "":
		if text != "" {
			return sha256Hex(text)
		}
		return ""
	default:
		return ""
	}
}

type workflowArtifactManifest struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Kind          string                 `json:"kind"`
	RunID         string                 `json:"runId,omitempty"`
	CreatedAt     string                 `json:"createdAt"`
	Name          string                 `json:"name,omitempty"`
	PlanPath      string                 `json:"planPath,omitempty"`
	PlanSHA256    string                 `json:"planSha256"`
	ContextID     string                 `json:"contextId,omitempty"`
	ContextName   string                 `json:"contextName,omitempty"`
	ContextSource string                 `json:"contextSource,omitempty"`
	SessionID     string                 `json:"sessionId,omitempty"`
	Status        string                 `json:"status,omitempty"`
	QC            qcSummary              `json:"qc"`
	Deliverables  deliverableBundle      `json:"deliverables"`
	Sessions      []workflowSessionInfo  `json:"sessions,omitempty"`
	Steps         []workflowArtifactStep `json:"steps,omitempty"`
	Warnings      []string               `json:"warnings,omitempty"`
	Error         string                 `json:"error,omitempty"`
	ErrorCode     string                 `json:"errorCode,omitempty"`
	Phase         string                 `json:"phase,omitempty"`
	ArtifactError string                 `json:"artifactError,omitempty"`
}

type workflowArtifactStep struct {
	Kind              string                 `json:"kind,omitempty"`
	Name              string                 `json:"name,omitempty"`
	File              string                 `json:"file,omitempty"`
	Path              string                 `json:"path,omitempty"`
	SessionID         string                 `json:"sessionId,omitempty"`
	JobID             string                 `json:"jobId,omitempty"`
	State             string                 `json:"state,omitempty"`
	Status            string                 `json:"status,omitempty"`
	JobConditionCode  int                    `json:"jobConditionCode"`
	JobConditionKnown bool                   `json:"jobConditionKnown"`
	QC                qcSummary              `json:"qc"`
	Evidence          evidenceBundle         `json:"evidence"`
	Diagnostics       int                    `json:"diagnostics"`
	ProgramSHA256     string                 `json:"programSha256,omitempty"`
	LogSHA256         string                 `json:"logSha256,omitempty"`
	ListingSHA256     string                 `json:"listingSha256,omitempty"`
	Error             string                 `json:"error,omitempty"`
	Children          []workflowArtifactStep `json:"children,omitempty"`
}

// writeWorkflowArtifacts writes a workflow bundle:
//
//	manifest.json      workflow-level hashes, sessions, and step index
//	result.json        the same result the command prints as JSON
//	plan.<ext>         copy of the input workflow plan
//	steps/NN-name/     program.sas, log.txt, listing.txt per executed step
func writeWorkflowArtifacts(dir string, planPath string, planContent []byte, result workflowRunResult) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create artifact directory: %w", err)
	}

	planName := "plan"
	if ext := strings.ToLower(filepath.Ext(planPath)); ext != "" {
		planName += ext
	} else {
		planName += ".txt"
	}
	if err := os.WriteFile(filepath.Join(dir, planName), planContent, 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", planName, err)
	}

	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode result.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return "", fmt.Errorf("write result.json: %w", err)
	}

	index := 0
	steps, err := writeWorkflowStepArtifacts(dir, result.Steps, &index)
	if err != nil {
		return "", err
	}

	manifest := workflowArtifactManifest{
		SchemaVersion: cliResultSchemaVersion,
		Kind:          "workflow",
		RunID:         result.RunID,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Name:          result.Name,
		PlanPath:      planPath,
		PlanSHA256:    sha256HexBytes(planContent),
		ContextID:     result.ContextID,
		ContextName:   result.ContextName,
		ContextSource: result.ContextSource,
		SessionID:     result.SessionID,
		Status:        result.Status,
		QC:            result.QC,
		Deliverables:  result.Deliverables,
		Sessions:      result.Sessions,
		Steps:         steps,
		Warnings:      result.Warnings,
		Error:         result.Error,
		ErrorCode:     result.ErrorCode,
		Phase:         result.Phase,
		ArtifactError: result.ArtifactError,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode manifest.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return "", fmt.Errorf("write manifest.json: %w", err)
	}

	return filepath.Clean(dir), nil
}

func writeWorkflowStepArtifacts(dir string, nodes []workflowNodeResult, index *int) ([]workflowArtifactStep, error) {
	steps := make([]workflowArtifactStep, 0, len(nodes))
	for _, node := range nodes {
		if node.Kind == "parallel" {
			children, err := writeWorkflowStepArtifacts(dir, node.Children, index)
			if err != nil {
				return nil, err
			}
			steps = append(steps, workflowArtifactStep{
				Kind:     "parallel",
				Name:     node.Name,
				Error:    node.Error,
				Children: children,
			})
			continue
		}
		(*index)++
		step := workflowArtifactStep{
			Kind:              node.Kind,
			Name:              node.Name,
			File:              node.File,
			Path:              node.Path,
			SessionID:         node.SessionID,
			JobID:             node.JobID,
			State:             node.State,
			Status:            node.Status,
			JobConditionCode:  node.JobConditionCode,
			JobConditionKnown: node.JobConditionKnown,
			QC:                node.QC,
			Evidence:          node.Evidence,
			Diagnostics:       len(node.Diagnostics),
			ProgramSHA256:     sha256Hex(node.Program),
			LogSHA256:         evidenceHash(node.Evidence.Log, node.LogText),
			ListingSHA256:     evidenceHash(node.Evidence.Listing, node.ListingText),
			Error:             node.Error,
		}
		stepDir := filepath.Join(dir, "steps", fmt.Sprintf("%02d-%s", *index, sanitizeArtifactName(node.Name)))
		if err := os.MkdirAll(stepDir, 0o700); err != nil {
			return nil, fmt.Errorf("create step artifact directory: %w", err)
		}
		if err := writeStepArtifactFiles(stepDir, node); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, nil
}

func writeStepArtifactFiles(dir string, node workflowNodeResult) error {
	if err := os.WriteFile(filepath.Join(dir, "program.sas"), []byte(node.Program), 0o600); err != nil {
		return fmt.Errorf("write step program.sas: %w", err)
	}
	if node.Evidence.Log.Status != evidenceMissing && node.Evidence.Log.Status != evidenceNotRequested && node.Evidence.Log.Status != evidenceEmpty && node.Evidence.Log.Status != "" {
		if err := os.WriteFile(filepath.Join(dir, "log.txt"), []byte(node.LogText), 0o600); err != nil {
			return fmt.Errorf("write step log.txt: %w", err)
		}
	}
	if node.Evidence.Listing.Status != evidenceMissing && node.Evidence.Listing.Status != evidenceNotRequested && node.Evidence.Listing.Status != evidenceEmpty && node.Evidence.Listing.Status != "" {
		if err := os.WriteFile(filepath.Join(dir, "listing.txt"), []byte(node.ListingText), 0o600); err != nil {
			return fmt.Errorf("write step listing.txt: %w", err)
		}
	}
	resultJSON, err := json.MarshalIndent(node, "", "  ")
	if err != nil {
		return fmt.Errorf("encode step result.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return fmt.Errorf("write step result.json: %w", err)
	}
	return nil
}

// writeSessionEvidenceArtifacts persists recovered Compute evidence without
// writing a fabricated program or claiming that the job was resubmitted.
func writeSessionEvidenceArtifacts(dir string, result sessionEvidenceResult, logText, listingText string) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create artifact directory: %w", err)
	}
	if result.Evidence.Log.Status == evidenceComplete {
		if err := writeFileExclusive(filepath.Join(dir, "log.txt"), []byte(logText), 0o600); err != nil {
			return "", fmt.Errorf("write log.txt: %w", err)
		}
	}
	if result.Evidence.Listing.Status == evidenceComplete {
		if err := writeFileExclusive(filepath.Join(dir, "listing.txt"), []byte(listingText), 0o600); err != nil {
			return "", fmt.Errorf("write listing.txt: %w", err)
		}
	}
	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode result.json: %w", err)
	}
	if err := writeFileExclusive(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return "", fmt.Errorf("write result.json: %w", err)
	}
	manifest := map[string]any{
		"schemaVersion":     cliResultSchemaVersion,
		"kind":              "compute-recovery",
		"createdAt":         time.Now().UTC().Format(time.RFC3339),
		"sessionId":         result.SessionID,
		"jobId":             result.JobID,
		"state":             result.State,
		"status":            result.Status,
		"jobConditionKnown": result.JobConditionKnown,
		"jobConditionCode":  result.JobConditionCode,
		"syscc":             result.SYSCC,
		"evidence":          result.Evidence,
		"diagnostics":       len(result.Diagnostics),
		"error":             result.Error,
		"errorCode":         result.ErrorCode,
		"phase":             result.Phase,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode manifest.json: %w", err)
	}
	if err := writeFileExclusive(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return "", fmt.Errorf("write manifest.json: %w", err)
	}
	return filepath.Clean(dir), nil
}

func writeJobExecutionArtifacts(dir string, request viya.JobExecutionRequest, result jobExecutionActionResult, logInfo viya.JobExecutionLogInfo) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create artifact directory: %w", err)
	}
	requestJSON, err := json.MarshalIndent(request, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode request.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "request.json"), requestJSON, 0o600); err != nil {
		return "", fmt.Errorf("write request.json: %w", err)
	}
	logSHA := ""
	if logInfo.Available && strings.TrimSpace(logInfo.Content) != "" {
		logSHA = sha256Hex(logInfo.Content)
		if err := os.WriteFile(filepath.Join(dir, "job-log.txt"), []byte(logInfo.Content), 0o600); err != nil {
			return "", fmt.Errorf("write job-log.txt: %w", err)
		}
	}
	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode result.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return "", fmt.Errorf("write result.json: %w", err)
	}
	manifest := map[string]any{
		"schemaVersion":       cliResultSchemaVersion,
		"kind":                "job-execution-request",
		"runId":               result.RunID,
		"createdAt":           time.Now().UTC().Format(time.RFC3339),
		"requestId":           result.RequestID,
		"requestName":         result.RequestName,
		"requestVersion":      result.RequestVersion,
		"requestModifiedTime": result.RequestModifiedTime,
		"jobId":               result.JobID,
		"state":               result.State,
		"status":              result.Status,
		"qc":                  result.QC,
		"evidence":            result.Evidence,
		"jobLogSha256":        logSHA,
		"artifactDir":         result.ArtifactDir,
		"error":               result.Error,
		"errorCode":           result.ErrorCode,
		"phase":               result.Phase,
		"artifactError":       result.ArtifactError,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode manifest.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return "", fmt.Errorf("write manifest.json: %w", err)
	}
	return filepath.Clean(dir), nil
}

func writeBatchArtifacts(dir string, program string, result batchRunResult) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create artifact directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "program.sas"), []byte(program), 0o600); err != nil {
		return "", fmt.Errorf("write program.sas: %w", err)
	}
	resultJSON, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode result.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), resultJSON, 0o600); err != nil {
		return "", fmt.Errorf("write result.json: %w", err)
	}
	manifest := map[string]any{
		"schemaVersion": cliResultSchemaVersion,
		"kind":          "batch",
		"runId":         result.RunID,
		"createdAt":     time.Now().UTC().Format(time.RFC3339),
		"programSha256": sha256Hex(program),
		"contextId":     result.ContextID,
		"contextName":   result.ContextName,
		"jobId":         result.JobID,
		"fileSetId":     result.FileSetID,
		"state":         result.State,
		"status":        result.Status,
		"returnCode":    result.ReturnCode,
		"qc":            result.QC,
		"deliverables":  result.Deliverables,
		"fileSetKept":   result.FileSetKept,
		"cleanup":       result.Cleanup,
		"error":         result.Error,
		"errorCode":     result.ErrorCode,
		"phase":         result.Phase,
		"artifactError": result.ArtifactError,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode manifest.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestJSON, 0o600); err != nil {
		return "", fmt.Errorf("write manifest.json: %w", err)
	}
	return filepath.Clean(dir), nil
}

func sanitizeArtifactName(name string) string {
	name = strings.TrimSpace(name)
	var builder strings.Builder
	lastDash := false
	for _, r := range name {
		if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.') {
			if !lastDash {
				builder.WriteByte('-')
				lastDash = true
			}
			continue
		}
		builder.WriteRune(r)
		lastDash = false
	}
	cleaned := strings.Trim(builder.String(), "-.")
	if cleaned == "" {
		cleaned = "step"
	}
	if len(cleaned) > 60 {
		cleaned = cleaned[:60]
	}
	return cleaned
}

func sha256Hex(value string) string {
	return sha256HexBytes([]byte(value))
}

func sha256HexBytes(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}
