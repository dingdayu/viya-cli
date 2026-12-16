package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
)

// planIssue is the CLI form of a plan or project validation problem.
type planIssue struct {
	Severity string `json:"severity"`
	Task     string `json:"task,omitempty"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
}

type planMountSummary struct {
	Storage   string `json:"storage"`
	LocalRoot string `json:"localRoot"`
}

type planProjectSummary struct {
	Name     string `json:"name,omitempty"`
	Path     string `json:"path,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Version  int    `json:"version,omitempty"`
	Storages int    `json:"storageCount,omitempty"`
	Study    string `json:"study,omitempty"`
	SAP      string `json:"sapVersion,omitempty"`
	TFLCount int    `json:"tflCount,omitempty"`
	RawCount int    `json:"rawCount,omitempty"`
	Outputs  int    `json:"outputCount,omitempty"`
	Review   string `json:"review,omitempty"`
}

type planProgramSummary struct {
	Source           string `json:"source"`
	File             string `json:"file,omitempty"`
	Storage          string `json:"storage,omitempty"`
	Path             string `json:"path,omitempty"`
	ServerPath       string `json:"serverPath,omitempty"`
	LocalPath        string `json:"localPath,omitempty"`
	LocalMapped      bool   `json:"localMapped,omitempty"`
	LocalFileSHA256  string `json:"localFileSha256,omitempty"`
	DerivedPodPath   string `json:"derivedPodPath,omitempty"`
	DerivedPodDir    string `json:"derivedPodDir,omitempty"`
	DerivedPodStatus string `json:"derivedPodStatus,omitempty"`
	DerivedPodError  string `json:"derivedPodError,omitempty"`
	ActualPodRead    string `json:"actualPodReadSource,omitempty"`
	SHA256           string `json:"sha256,omitempty"`
	HashSource       string `json:"hashSource,omitempty"`
	Error            string `json:"error,omitempty"`
}

type planOutputSummary struct {
	Name        string `json:"name"`
	Storage     string `json:"storage"`
	Path        string `json:"path"`
	Role        string `json:"role,omitempty"`
	Verify      string `json:"verify"`
	Allocation  string `json:"allocation,omitempty"`
	ServerPath  string `json:"serverPath,omitempty"`
	LocalPath   string `json:"localPath,omitempty"`
	LocalMapped bool   `json:"localMapped,omitempty"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
}

type planTaskSummary struct {
	ID          string              `json:"id"`
	Name        string              `json:"name,omitempty"`
	Needs       []string            `json:"needs,omitempty"`
	Session     string              `json:"session"`
	SessionMode string              `json:"sessionMode"`
	QC          string              `json:"qc"`
	Program     planProgramSummary  `json:"program"`
	Inputs      []planInputSummary  `json:"inputs,omitempty"`
	Outputs     []planOutputSummary `json:"outputs,omitempty"`
	Variables   []string            `json:"variables,omitempty"`
}

type planInputSummary struct {
	Name        string `json:"name"`
	From        string `json:"from,omitempty"`
	Storage     string `json:"storage,omitempty"`
	Path        string `json:"path,omitempty"`
	ServerPath  string `json:"serverPath,omitempty"`
	LocalPath   string `json:"localPath,omitempty"`
	LocalMapped bool   `json:"localMapped,omitempty"`
	LocalExists bool   `json:"localExists,omitempty"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
}

type planSessionSummary struct {
	Name  string   `json:"name"`
	Mode  string   `json:"mode"`
	Tasks []string `json:"tasks"`
}

type planCapabilities struct {
	ComputeSessions  string   `json:"computeSessions"`
	Batch            string   `json:"batch"`
	OutputCollection string   `json:"outputCollection"`
	NoLocalMount     string   `json:"withoutLocalMount"`
	DataPreview      string   `json:"dataPreview"`
	Limits           []string `json:"limits,omitempty"`
}

type planCheckResult struct {
	SchemaVersion int                  `json:"schemaVersion"`
	OK            bool                 `json:"ok"`
	Kind          string               `json:"kind"`
	Version       int                  `json:"version"`
	Name          string               `json:"name,omitempty"`
	File          string               `json:"file"`
	PlanSHA256    string               `json:"planSha256"`
	Project       *planProjectSummary  `json:"project,omitempty"`
	Mounts        []planMountSummary   `json:"mounts,omitempty"`
	Graph         plan.Graph           `json:"graph"`
	Sessions      []planSessionSummary `json:"sessions"`
	Tasks         []planTaskSummary    `json:"tasks"`
	Capabilities  planCapabilities     `json:"capabilities"`
	Issues        []planIssue          `json:"issues,omitempty"`
	ErrorCode     string               `json:"errorCode,omitempty"`
	Phase         string               `json:"phase,omitempty"`
	Error         string               `json:"error,omitempty"`
}

type planCheckOptions struct {
	file        string
	project     string
	mounts      []project.Mount
	qc          string
	maxParallel int
	offline     bool
}

// checkPlan is the shared preflight for `compute plan check` and
// `compute plan run`. It is offline: it reads local files and never contacts
// Viya.
func checkPlan(opts planCheckOptions) (planCheckResult, plan.Plan, *project.Manifest, project.MountSet, error) {
	result := planCheckResult{SchemaVersion: cliResultSchemaVersion, Kind: plan.Kind, Graph: plan.Graph{Order: []string{}, Levels: [][]string{}, Edges: []plan.Edge{}}, Sessions: []planSessionSummary{}, Tasks: []planTaskSummary{}}
	loaded, issues, err := plan.Load(opts.file)
	if err != nil {
		result.Error = err.Error()
		return result, plan.Plan{}, nil, project.MountSet{}, err
	}
	result.File = loaded.Path
	result.Name = loaded.Name
	result.Version = loaded.Version
	result.Kind = loaded.Kind
	if len(loaded.Raw) > 0 {
		sum := sha256.Sum256(loaded.Raw)
		result.PlanSHA256 = hex.EncodeToString(sum[:])
	}
	if maxParallel := effectivePlanMaxParallel(loaded, opts.maxParallel); maxParallel <= 0 {
		issues = append(issues, plan.Issue{Severity: "error", Field: "maxParallel", Message: "maxParallel must be at least 1"})
	}

	mounts := project.NewMountSet(opts.mounts)
	for _, issue := range mounts.Issues() {
		result.Issues = append(result.Issues, planIssue{Severity: issue.Severity, Field: issue.Field, Message: issue.Message})
	}
	for _, mount := range opts.mounts {
		result.Mounts = append(result.Mounts, planMountSummary{Storage: mount.Storage, LocalRoot: mount.LocalRoot})
	}
	sort.Slice(result.Mounts, func(i, j int) bool { return result.Mounts[i].Storage < result.Mounts[j].Storage })

	var manifest *project.Manifest
	projectPath := strings.TrimSpace(opts.project)
	switch {
	case projectPath != "" && !filepath.IsAbs(projectPath):
		// A --project flag is a local CLI path and resolves from the current
		// directory.
		absolute, absErr := filepath.Abs(projectPath)
		if absErr != nil {
			issues = append(issues, plan.Issue{Severity: "error", Field: "project", Message: absErr.Error()})
		} else {
			projectPath = absolute
		}
	case projectPath == "":
		projectPath = strings.TrimSpace(loaded.Project)
		if projectPath != "" && !filepath.IsAbs(projectPath) {
			// The plan's project field is relative to the plan file.
			projectPath = filepath.Join(loaded.Dir, projectPath)
		}
	}
	if projectPath != "" {
		loadedManifest, projectIssues, loadErr := project.Load(projectPath)
		if loadErr != nil {
			issues = append(issues, plan.Issue{Severity: "error", Field: "project", Message: loadErr.Error()})
		} else {
			manifest = &loadedManifest
			for _, issue := range projectIssues {
				severity := issue.Severity
				issues = append(issues, plan.Issue{Severity: severity, Field: "project." + issue.Field, Message: issue.Message})
			}
			summary := planProjectSummary{
				Name:     loadedManifest.Name,
				Path:     loadedManifest.Path,
				Kind:     loadedManifest.Kind,
				Version:  loadedManifest.Version,
				Storages: len(loadedManifest.Storage),
				Study:    loadedManifest.Study.Protocol,
				SAP:      loadedManifest.Study.SAP.Version,
				TFLCount: len(loadedManifest.TFL),
				RawCount: len(loadedManifest.Raw),
				Outputs:  len(loadedManifest.Outputs),
			}
			if loadedManifest.Review.Required || loadedManifest.Review.Independent {
				summary.Review = "required"
			}
			result.Project = &summary
			issues = append(issues, planProjectConflictIssues(loaded, loadedManifest)...)
		}
	}

	for _, issue := range issues {
		if issue.Severity == "" {
			issue.Severity = "error"
		}
		result.Issues = append(result.Issues, planIssue{Severity: issue.Severity, Task: issue.Task, Field: issue.Field, Message: issue.Message})
	}

	graph, graphErr := plan.BuildGraph(loaded.Tasks)
	if graphErr != nil {
		result.Graph = plan.Graph{Order: []string{}, Levels: [][]string{}, Edges: []plan.Edge{}}
	} else {
		result.Graph = graph
	}

	projectQC := ""
	if manifest != nil {
		projectQC = manifest.Runs.Compute.QC
	}
	result.Tasks = summarizePlanTasks(loaded, manifest, mounts, opts.qc, projectQC, &result)
	if manifest != nil {
		result.Issues = append(result.Issues, planResolvedPathConflictIssues(loaded, *manifest, mounts)...)
	}
	result.Issues = append(result.Issues, planBindingIssues(loaded, manifest, mounts, &result)...)
	result.Sessions = summarizePlanSessions(loaded, graph)
	outputCollection := "verify: bytes reads and validates bytes through a local mount; without a mount a reference output only records its server path"
	if sdkTypeSupportsComputeFileRead() {
		outputCollection = "verify: bytes reads and validates bytes through a local mount or the read-only Compute file channel supplied by the linked candidate SDK; without a channel a reference output only records its server path"
	}
	result.Capabilities = planCapabilities{
		ComputeSessions:  "isolated by default; tasks with the same explicit session run one at a time in a shared session",
		Batch:            "not orchestrated by compute plan; use batch run/collect separately",
		OutputCollection: outputCollection,
		NoLocalMount:     "server paths are used as-is; /pubdata is never probed as a local path",
		DataPreview:      "field/label/type discovery is row-free by default; row preview requires an explicit opt-in",
		Limits: []string{
			"no loops, conditional expressions, templates, or automatic retries",
			"dependency comes only from needs, never from task order or coincident paths",
			"CLI-managed outputs are isolated under the allocated run ID; fixed outputs are explicit references",
			"remote files written by SAS are still governed by the program and Viya permissions",
		},
	}
	result.OK = !hasPlanErrors(result.Issues)
	return result, loaded, manifest, mounts, nil
}

// planProjectConflictIssues rejects a plan path that would overwrite an
// existing project reference (program, macro, raw snapshot, or TFL shell).
// Project-declared expected outputs are intentionally allowed as plan output
// destinations; other outputs remain the plan's own namespace.
func planProjectConflictIssues(loaded plan.Plan, manifest project.Manifest) []plan.Issue {
	primaryStorage := ""
	if len(manifest.Storage) > 0 {
		primaryStorage = manifest.Storage[0].Name
	}
	protected := map[string]string{}
	addProtected := func(storage, rel, label string) {
		cleaned, err := project.CleanRel(rel)
		if err != nil || storage == "" {
			return
		}
		key := strings.ToLower(storage) + "\x00" + strings.ToLower(cleaned)
		if _, exists := protected[key]; !exists {
			protected[key] = label
		}
	}
	for index, ref := range manifest.Programs {
		addProtected(ref.Storage, ref.Path, fmt.Sprintf("project program %s (programs[%d])", firstNonEmpty(ref.Name, "unnamed"), index))
	}
	for index, ref := range manifest.Macros {
		addProtected(ref.Storage, ref.Path, fmt.Sprintf("project macro %s (macros[%d])", firstNonEmpty(ref.Name, "unnamed"), index))
	}
	for index, raw := range manifest.Raw {
		addProtected(raw.Storage, raw.Path, fmt.Sprintf("project raw snapshot %s (raw[%d])", firstNonEmpty(raw.Name, "unnamed"), index))
	}
	for index, tfl := range manifest.TFL {
		if tfl.Shell != "" {
			addProtected(primaryStorage, tfl.Shell, fmt.Sprintf("project TFL shell %s (tfl[%d])", tfl.Number, index))
		}
	}
	var issues []plan.Issue
	checkPath := func(taskID, field, storage, rel, label string) {
		cleaned, err := project.CleanRel(rel)
		if err != nil || storage == "" {
			return
		}
		key := strings.ToLower(storage) + "\x00" + strings.ToLower(cleaned)
		if other, exists := protected[key]; exists {
			issues = append(issues, plan.Issue{
				Severity: "error",
				Task:     taskID,
				Field:    field,
				Message:  fmt.Sprintf("%s %s:%s conflicts with %s", label, storage, rel, other),
			})
		}
	}
	for _, task := range loaded.Tasks {
		// Reading an existing project program/input is allowed; only an
		// output that would overwrite a protected project file is rejected.
		for index, output := range task.Outputs {
			checkPath(task.ID, fmt.Sprintf("outputs[%d].path", index), output.Storage, output.Path, "plan output "+output.Name)
		}
	}
	return issues
}

func checkReadableInput(location project.Location) error {
	if location.LocalPath == "" {
		return fmt.Errorf("no local path")
	}
	info, err := os.Stat(location.LocalPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", location.LocalPath)
	}
	file, err := os.Open(location.LocalPath)
	if err != nil {
		return err
	}
	return file.Close()
}

// planOutputKey maps an output name to a deterministic SAS macro-safe suffix.
func planOutputKey(name string) string {
	var builder strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			builder.WriteRune(r)
		default:
			builder.WriteByte('_')
		}
	}
	key := strings.Trim(builder.String(), "_")
	if key == "" {
		return "OUTPUT"
	}
	if key[0] >= '0' && key[0] <= '9' {
		key = "_" + key
	}
	return key
}

// planResolvedPathConflictIssues compares paths after project resolution to the
// actual SAS server path and (when mapped) the local path. This catches storage
// aliases, nested roots, case/separator variants, recognized local mapping
// aliases, and file/directory prefix conflicts that a storage-relative check
// cannot see.
func planResolvedPathConflictIssues(loaded plan.Plan, manifest project.Manifest, mounts project.MountSet) []planIssue {
	var entries []project.PathEntry
	add := func(kind, owner, storage, rel string, mapped bool, writer, protected bool) {
		if storage == "" || rel == "" {
			return
		}
		location, err := manifest.Resolve(storage, rel, mounts)
		if err != nil {
			return
		}
		entries = append(entries, project.PathEntry{
			Kind: kind, Owner: owner, Storage: storage, Path: rel,
			ServerPath: location.ServerPath, LocalPath: location.LocalPath,
			LocalMapped: location.LocalMapped, Writer: writer, Protected: protected,
		})
	}
	for _, ref := range manifest.Programs {
		add("project program", ref.Name, ref.Storage, ref.Path, false, false, true)
	}
	for _, ref := range manifest.Macros {
		add("project macro", ref.Name, ref.Storage, ref.Path, false, false, true)
	}
	for _, raw := range manifest.Raw {
		add("project raw snapshot", raw.Name, raw.Storage, raw.Path, false, false, true)
	}
	primaryStorage := ""
	if len(manifest.Storage) > 0 {
		primaryStorage = manifest.Storage[0].Name
	}
	for _, tfl := range manifest.TFL {
		if tfl.Shell != "" {
			add("project TFL shell", tfl.Number, primaryStorage, tfl.Shell, false, false, true)
		}
	}
	for _, task := range loaded.Tasks {
		if task.Program.Storage != "" && task.Program.Path != "" {
			add("program", task.ID, task.Program.Storage, task.Program.Path, false, false, true)
		}
		for _, input := range task.Inputs {
			if input.From == "" && input.Storage != "" && input.Path != "" {
				add("input", task.ID+"/"+input.Name, input.Storage, input.Path, false, false, true)
			}
		}
		for _, output := range task.Outputs {
			add("output", task.ID+"/"+output.Name, output.Storage, output.Path, false, true, false)
		}
	}
	var issues []planIssue
	for _, conflict := range project.FindPathConflicts(entries) {
		issues = append(issues, planIssue{Severity: "error", Field: "paths", Message: conflict.Message})
	}
	return issues
}

// planBindingIssues validates the deterministic macro bindings a task receives
// before any remote resource is created. Path values must be safe for a %let
// preamble and output names must not collide after macro-safe sanitization.
func planBindingIssues(loaded plan.Plan, manifest *project.Manifest, mounts project.MountSet, result *planCheckResult) []planIssue {
	var issues []planIssue
	add := func(task, field, format string, args ...any) {
		issues = append(issues, planIssue{Severity: "error", Task: task, Field: field, Message: fmt.Sprintf(format, args...)})
	}
	safeValue := func(task, field, value string) {
		if strings.ContainsAny(value, ";\r\n") {
			add(task, field, "binding value %q contains a semicolon or newline; refusing to build an unsafe SAS preamble", value)
		}
	}
	for _, task := range loaded.Tasks {
		seen := map[string]string{}
		for index, output := range task.Outputs {
			key := planOutputKey(output.Name)
			if other, exists := seen[key]; exists {
				add(task.ID, fmt.Sprintf("outputs[%d].name", index), "output %q and %q have the same macro binding key %s", other, output.Name, key)
			}
			seen[key] = output.Name
			if manifest != nil && output.Storage != "" && output.Path != "" {
				if location, err := manifest.Resolve(output.Storage, output.Path, mounts); err == nil {
					safeValue(task.ID, fmt.Sprintf("outputs[%d].path", index), location.ServerPath)
				}
			}
		}
		for index, input := range task.Inputs {
			if input.From != "" {
				continue
			}
			if manifest != nil && input.Storage != "" && input.Path != "" {
				if location, err := manifest.Resolve(input.Storage, input.Path, mounts); err == nil {
					safeValue(task.ID, fmt.Sprintf("inputs[%d].path", index), location.ServerPath)
				}
			}
		}
		if manifest != nil && task.Program.Storage != "" && task.Program.Path != "" {
			if location, err := manifest.Resolve(task.Program.Storage, task.Program.Path, mounts); err == nil {
				safeValue(task.ID, "program.path", location.ServerPath)
			}
		}
	}
	return issues
}

func effectivePlanMaxParallel(loaded plan.Plan, override int) int {
	if override > 0 {
		return override
	}
	if loaded.MaxParallel > 0 {
		return loaded.MaxParallel
	}
	return 1
}

func hasPlanErrors(issues []planIssue) bool {
	for _, issue := range issues {
		if issue.Severity == "error" {
			return true
		}
	}
	return false
}

func summarizePlanTasks(loaded plan.Plan, manifest *project.Manifest, mounts project.MountSet, qcOverride string, projectQC string, result *planCheckResult) []planTaskSummary {
	summaries := make([]planTaskSummary, 0, len(loaded.Tasks))
	for _, task := range loaded.Tasks {
		summary := planTaskSummary{
			ID:          task.ID,
			Name:        task.Name,
			Needs:       append([]string(nil), task.Needs...),
			Session:     plan.EffectiveSession(loaded, task),
			SessionMode: "isolated",
			QC:          effectivePlanQC(loaded, task, qcOverride, projectQC),
			Program:     planProgramSummary{Source: "file"},
		}
		if summary.Session != "" {
			summary.SessionMode = "shared"
		} else {
			summary.Session = "task:" + task.ID
		}
		for key := range task.Variables {
			summary.Variables = append(summary.Variables, key)
		}
		sort.Strings(summary.Variables)

		if task.Program.File != "" {
			programPath := task.Program.File
			if !filepath.IsAbs(programPath) {
				programPath = filepath.Join(loaded.Dir, programPath)
			}
			summary.Program.File = programPath
			summary.Program.DerivedPodStatus = "unmapped"
			if manifest != nil {
				resolution := manifest.ResolveClientPath(programPath, mounts)
				switch resolution.Status {
				case "mapped":
					summary.Program.DerivedPodStatus = "mapped"
					summary.Program.DerivedPodPath = resolution.ServerPath
					summary.Program.DerivedPodDir = path.Dir(resolution.ServerPath)
				case "conflict", "invalid":
					summary.Program.DerivedPodStatus = resolution.Status
					summary.Program.DerivedPodError = resolution.Error
					result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.file", Message: resolution.Error})
				default:
					summary.Program.DerivedPodStatus = "unmapped"
				}
			}
			info, statErr := os.Stat(programPath)
			switch {
			case statErr != nil:
				summary.Program.Error = fmt.Sprintf("referenced SAS file %s is not readable: %v", programPath, statErr)
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.file", Message: summary.Program.Error})
			case info.IsDir():
				summary.Program.Error = fmt.Sprintf("referenced SAS path %s is a directory", programPath)
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.file", Message: summary.Program.Error})
			default:
				content, readErr := os.ReadFile(programPath)
				if readErr != nil {
					summary.Program.Error = readErr.Error()
					result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.file", Message: readErr.Error()})
				} else if strings.TrimSpace(string(content)) == "" {
					summary.Program.Error = fmt.Sprintf("referenced SAS file %s is empty", programPath)
					result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.file", Message: summary.Program.Error})
				} else {
					summary.Program.LocalFileSHA256 = sha256HexBytes(content)
					summary.Program.SHA256 = summary.Program.LocalFileSHA256
					summary.Program.HashSource = "local-file"
				}
			}
		} else {
			summary.Program.Source = "storage-reference"
			summary.Program.Storage = task.Program.Storage
			summary.Program.Path = task.Program.Path
			if manifest == nil {
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.storage", Message: "a storage program requires a project manifest so the server root is known"})
			} else if location, resolveErr := manifest.Resolve(task.Program.Storage, task.Program.Path, mounts); resolveErr != nil {
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.path", Message: resolveErr.Error()})
			} else {
				summary.Program.ServerPath = location.ServerPath
				summary.Program.LocalPath = location.LocalPath
				summary.Program.LocalMapped = location.LocalMapped
				if location.LocalError != "" {
					result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.path", Message: location.LocalError})
				} else if location.LocalMapped && !location.LocalExists {
					summary.Program.Error = fmt.Sprintf("declared program %s:%s is missing at %s", task.Program.Storage, task.Program.Path, location.LocalPath)
					result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.path", Message: summary.Program.Error})
				} else if location.LocalMapped && location.LocalExists {
					if digest, verifyErr := project.VerifyLocal(location, localRootForMount(mounts, task.Program.Storage)); verifyErr == nil {
						if digest.Bytes == 0 {
							summary.Program.Error = fmt.Sprintf("declared program %s is empty", location.ServerPath)
							result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: "program.path", Message: summary.Program.Error})
						} else {
							summary.Program.SHA256 = digest.SHA256
							summary.Program.HashSource = "local-mount"
						}
					} else {
						result.Issues = append(result.Issues, planIssue{Severity: "warning", Task: task.ID, Field: "program.path", Message: verifyErr.Error()})
					}
				}
			}
		}

		for _, input := range task.Inputs {
			inputSummary := planInputSummary{Name: input.Name, From: input.From, Storage: input.Storage, Path: input.Path, Status: "unverified"}
			summary.Inputs = append(summary.Inputs, inputSummary)
			index := len(summary.Inputs) - 1
			if input.From != "" {
				summary.Inputs[index].Status = "upstream"
				parts := strings.SplitN(input.From, ".", 2)
				if len(parts) == 2 && manifest != nil {
					for _, producer := range loaded.Tasks {
						if producer.ID != parts[0] {
							continue
						}
						for _, output := range producer.Outputs {
							if output.Name == parts[1] {
								if location, resolveErr := manifest.Resolve(output.Storage, output.Path, mounts); resolveErr == nil {
									summary.Inputs[index].ServerPath = location.ServerPath
									summary.Inputs[index].LocalMapped = location.LocalMapped
								}
							}
						}
					}
				}
				continue
			}
			if manifest == nil {
				summary.Inputs[index].Status = "unsupported"
				summary.Inputs[index].Error = "a storage input requires a project manifest"
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("inputs[%d]", index), Message: summary.Inputs[index].Error})
				continue
			}
			location, resolveErr := manifest.Resolve(input.Storage, input.Path, mounts)
			if resolveErr != nil {
				summary.Inputs[index].Status = "unsupported"
				summary.Inputs[index].Error = resolveErr.Error()
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("inputs[%d].path", index), Message: resolveErr.Error()})
				continue
			}
			summary.Inputs[index].ServerPath = location.ServerPath
			summary.Inputs[index].LocalPath = location.LocalPath
			summary.Inputs[index].LocalMapped = location.LocalMapped
			summary.Inputs[index].LocalExists = location.LocalExists
			if location.LocalError != "" {
				summary.Inputs[index].Status = "unreadable"
				summary.Inputs[index].Error = location.LocalError
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("inputs[%d].path", index), Message: location.LocalError})
				continue
			}
			if !location.LocalMapped {
				// Without a client mount the remote input is unverified, not
				// missing; this command is offline and never probes /pubdata.
				summary.Inputs[index].Status = "unverified"
				continue
			}
			if !location.LocalExists {
				summary.Inputs[index].Status = "missing"
				summary.Inputs[index].Error = fmt.Sprintf("declared input %s is missing at %s (%s)", input.Name, location.ServerPath, location.LocalPath)
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("inputs[%d].path", index), Message: summary.Inputs[index].Error})
				continue
			}
			if err := checkReadableInput(location); err != nil {
				summary.Inputs[index].Status = "unreadable"
				summary.Inputs[index].Error = fmt.Sprintf("declared input %s is unreadable: %v", input.Name, err)
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("inputs[%d].path", index), Message: summary.Inputs[index].Error})
				continue
			}
			summary.Inputs[index].Status = "present"
		}

		for _, output := range task.Outputs {
			verify := plan.OutputVerify(output)
			role := output.Role
			if role == "" {
				role = plan.RoleDeliverable
			}
			allocation := plan.OutputAllocation(output)
			outputSummary := planOutputSummary{Name: output.Name, Storage: output.Storage, Path: output.Path, Role: role, Verify: verify, Allocation: allocation, Status: "ready"}
			summary.Outputs = append(summary.Outputs, outputSummary)
			index := len(summary.Outputs) - 1
			if manifest == nil {
				summary.Outputs[index].Status = "unsupported"
				summary.Outputs[index].Error = "a declared output requires a project manifest so the server root is known"
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("outputs[%d]", index), Message: summary.Outputs[index].Error})
				continue
			}
			location, resolveErr := manifest.Resolve(output.Storage, output.Path, mounts)
			if resolveErr != nil {
				summary.Outputs[index].Status = "unsupported"
				summary.Outputs[index].Error = resolveErr.Error()
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("outputs[%d].path", index), Message: resolveErr.Error()})
				continue
			}
			summary.Outputs[index].ServerPath = location.ServerPath
			summary.Outputs[index].LocalPath = location.LocalPath
			summary.Outputs[index].LocalMapped = location.LocalMapped
			if location.LocalError != "" {
				summary.Outputs[index].Status = "unsupported"
				summary.Outputs[index].Error = location.LocalError
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("outputs[%d].path", index), Message: location.LocalError})
				continue
			}
			if allocation == plan.AllocationFixed && verify == plan.VerifyBytes {
				summary.Outputs[index].Status = "unsupported"
				summary.Outputs[index].Error = "allocation: fixed cannot prove this run produced an existing path; declare verify: reference or use allocation: run"
				result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("outputs[%d].allocation", index), Message: summary.Outputs[index].Error})
				continue
			}
			switch verify {
			case plan.VerifyReference:
				summary.Outputs[index].Status = "reference"
			case plan.VerifyBytes:
				if !location.LocalMapped && !sdkTypeSupportsComputeFileRead() {
					summary.Outputs[index].Status = "unsupported"
					summary.Outputs[index].Error = "verify: bytes requires a local mount for " + output.Storage + " (or a linked SDK with the read-only Compute file channel); map it with --mount or use verify: reference"
					result.Issues = append(result.Issues, planIssue{Severity: "error", Task: task.ID, Field: fmt.Sprintf("outputs[%d].verify", index), Message: summary.Outputs[index].Error})
					continue
				}
				// allocation: run writes under a run-specific directory; the
				// declared template path is not the target, so an old file at
				// the static template path cannot be mistaken for this run's
				// product.
			}
		}
		summaries = append(summaries, summary)
	}
	return summaries
}

// LocalRootForMount returns the local root for a location's storage. It keeps
// verification call sites explicit about which mount root bounds the path.
func localRootForMount(mounts project.MountSet, storage string) string {
	root, _ := mounts.Lookup(storage)
	return root
}

func summarizePlanSessions(loaded plan.Plan, graph plan.Graph) []planSessionSummary {
	sessions := []planSessionSummary{}
	byName := map[string]*planSessionSummary{}
	order := []string{}
	for _, task := range loaded.Tasks {
		name := plan.EffectiveSession(loaded, task)
		if name == "" {
			sessions = append(sessions, planSessionSummary{Name: "task:" + task.ID, Mode: "isolated", Tasks: []string{task.ID}})
			continue
		}
		if byName[name] == nil {
			byName[name] = &planSessionSummary{Name: name, Mode: "shared"}
			order = append(order, name)
		}
		byName[name].Tasks = append(byName[name].Tasks, task.ID)
	}
	for _, name := range order {
		// Shared tasks are already validated as totally ordered; show them in
		// graph order so dispatch order is explicit.
		rank := map[string]int{}
		for index, id := range graph.Order {
			rank[id] = index
		}
		sort.Slice(byName[name].Tasks, func(i, j int) bool {
			return rank[byName[name].Tasks[i]] < rank[byName[name].Tasks[j]]
		})
		sessions = append(sessions, *byName[name])
	}
	return sessions
}

func effectivePlanQC(loaded plan.Plan, task plan.Task, override string, projectQC string) string {
	if override != "" {
		return strings.ToLower(strings.TrimSpace(override))
	}
	if task.QC != "" {
		return strings.ToLower(strings.TrimSpace(task.QC))
	}
	if loaded.Defaults.QC != "" {
		return strings.ToLower(strings.TrimSpace(loaded.Defaults.QC))
	}
	if projectQC != "" {
		return strings.ToLower(strings.TrimSpace(projectQC))
	}
	return qcPolicyErrors
}

func writePlanCheckText(w io.Writer, result planCheckResult) error {
	if result.Error != "" {
		_, err := fmt.Fprintf(w, "error: %s\n", result.Error)
		return err
	}
	if _, err := fmt.Fprintf(w, "compute plan %q: %s\n", result.Name, result.File); err != nil {
		return err
	}
	if result.Project != nil {
		if _, err := fmt.Fprintf(w, "project: %s (%s)\n", result.Project.Name, result.Project.Path); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "graph order: %s\n", strings.Join(result.Graph.Order, " -> ")); err != nil {
		return err
	}
	for _, session := range result.Sessions {
		if _, err := fmt.Fprintf(w, "session %s (%s): %s\n", session.Name, session.Mode, strings.Join(session.Tasks, ", ")); err != nil {
			return err
		}
	}
	for _, task := range result.Tasks {
		program := task.Program.File
		if program == "" {
			program = task.Program.Storage + ":" + task.Program.Path + " -> " + task.Program.ServerPath
		}
		if _, err := fmt.Fprintf(w, "task %s [%s, qc %s] -> %s\n", task.ID, task.SessionMode, task.QC, program); err != nil {
			return err
		}
		for _, input := range task.Inputs {
			if _, err := fmt.Fprintf(w, "  input %s (%s): %s\n", input.Name, input.Status, firstNonEmpty(input.ServerPath, firstNonEmpty(input.From, input.Path))); err != nil {
				return err
			}
		}
		for _, output := range task.Outputs {
			if _, err := fmt.Fprintf(w, "  output %s (%s, %s, %s): %s\n", output.Name, output.Role, output.Verify, output.Status, firstNonEmpty(output.ServerPath, output.Path)); err != nil {
				return err
			}
		}
	}
	caps := result.Capabilities
	if caps.ComputeSessions != "" {
		if _, err := fmt.Fprintf(w, "capability sessions: %s\n", caps.ComputeSessions); err != nil {
			return err
		}
	}
	if caps.Batch != "" {
		if _, err := fmt.Fprintf(w, "capability batch: %s\n", caps.Batch); err != nil {
			return err
		}
	}
	if caps.OutputCollection != "" {
		if _, err := fmt.Fprintf(w, "capability outputs: %s\n", caps.OutputCollection); err != nil {
			return err
		}
	}
	if caps.NoLocalMount != "" {
		if _, err := fmt.Fprintf(w, "capability no-mount: %s\n", caps.NoLocalMount); err != nil {
			return err
		}
	}
	if caps.DataPreview != "" {
		if _, err := fmt.Fprintf(w, "capability data preview: %s\n", caps.DataPreview); err != nil {
			return err
		}
	}
	for _, limit := range caps.Limits {
		if _, err := fmt.Fprintf(w, "limit: %s\n", limit); err != nil {
			return err
		}
	}
	for _, issue := range result.Issues {
		prefix := issue.Severity
		if issue.Task != "" {
			prefix += " " + issue.Task
		}
		if issue.Field != "" {
			prefix += "." + issue.Field
		}
		if _, err := fmt.Fprintf(w, "%s: %s\n", prefix, issue.Message); err != nil {
			return err
		}
	}
	if result.OK {
		_, err := fmt.Fprintln(w, "plan check passed")
		return err
	}
	_, err := fmt.Fprintln(w, "plan check failed")
	return err
}
