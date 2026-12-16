// Package plan implements the versioned compute-plan format: an explicit DAG
// of Compute tasks. It is intentionally small. It has no loops, conditionals,
// templates, automatic retries, or array-order dependency inference, and it
// does not orchestrate Batch jobs.
package plan

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	Kind         = "compute-plan"
	KindWorkflow = "sas-workflow"
	Version      = 1
)

// Plan is one versioned Compute DAG. Paths on disk are local to the machine
// that checks or runs the plan and are not part of the document.
type Plan struct {
	Schema      string   `json:"$schema,omitempty" yaml:"$schema,omitempty"`
	Kind        string   `json:"kind" yaml:"kind"`
	Version     int      `json:"version" yaml:"version"`
	Name        string   `json:"name" yaml:"name"`
	Project     string   `json:"project,omitempty" yaml:"project,omitempty"`
	MaxParallel int      `json:"maxParallel,omitempty" yaml:"maxParallel,omitempty"`
	Defaults    Defaults `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	Tasks       []Task   `json:"tasks" yaml:"tasks"`

	// Workflow-only normalized metadata. The compute-plan parser never sets
	// these fields, so old compute-plan semantics do not acquire workflow
	// inference or conditional dependencies.
	WorkflowRoot   string   `json:"-" yaml:"-"`
	WorkflowInputs []Input  `json:"-" yaml:"-"`
	Acceptance     []string `json:"-" yaml:"-"`

	Path string `json:"-" yaml:"-"`
	Dir  string `json:"-" yaml:"-"`
	Raw  []byte `json:"-" yaml:"-"`
}

type Defaults struct {
	QC      string `json:"qc,omitempty" yaml:"qc,omitempty"`
	Session string `json:"session,omitempty" yaml:"session,omitempty"`
}

// Condition is one normalized workflow dependency condition. On is either
// "succeeded" (default bare dependency) or "failed" (diagnostic branch).
type Condition struct {
	Task     string `json:"task" yaml:"task"`
	On       string `json:"on" yaml:"on"`
	Implicit bool   `json:"implicit,omitempty" yaml:"implicit,omitempty"`
}

const (
	ConditionSucceeded = "succeeded"
	ConditionFailed    = "failed"
)

// Task is one DAG node. ID is the stable node identity; Needs names other IDs
// only. Array order never implies a dependency.
type Task struct {
	ID        string            `json:"id" yaml:"id"`
	Name      string            `json:"name,omitempty" yaml:"name,omitempty"`
	Needs     []string          `json:"needs,omitempty" yaml:"needs,omitempty"`
	Program   Program           `json:"program" yaml:"program"`
	Inputs    []Input           `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	Variables map[string]string `json:"variables,omitempty" yaml:"variables,omitempty"`
	Outputs   []Output          `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	QC        string            `json:"qc,omitempty" yaml:"qc,omitempty"`
	// Session names an explicit shared Compute session group. Tasks in one
	// group run one at a time and must be ordered by Needs. An empty value
	// means an isolated session for this task.
	Session string `json:"session,omitempty" yaml:"session,omitempty"`
	// Conditions carries normalized workflow dependency conditions. The old
	// compute-plan parser leaves it empty and never infers conditions.
	Conditions []Condition `json:"conditions,omitempty" yaml:"-"`
}

// Program has exactly one source: a local SAS file submitted as-is, or an
// existing program on shared storage submitted as a reference (%include).
type Program struct {
	File    string `json:"file,omitempty" yaml:"file,omitempty"`
	Storage string `json:"storage,omitempty" yaml:"storage,omitempty"`
	Path    string `json:"path,omitempty" yaml:"path,omitempty"`
}

// Input names an upstream artifact or an existing project file. It is a
// reference only: the DAG never uploads study data implicitly.
type Input struct {
	Name string `json:"name" yaml:"name"`
	// From is "task.output" for an upstream task's declared output.
	From    string `json:"from,omitempty" yaml:"from,omitempty"`
	Storage string `json:"storage,omitempty" yaml:"storage,omitempty"`
	Path    string `json:"path,omitempty" yaml:"path,omitempty"`
}

type Output struct {
	Name    string `json:"name" yaml:"name"`
	Storage string `json:"storage" yaml:"storage"`
	Path    string `json:"path" yaml:"path"`
	// Verify declares the acceptance channel for the delivered bytes:
	// "bytes" requires a local mount (or another verified byte channel) before
	// the run is allowed; "reference" records the remote reference without
	// claiming byte verification.
	Verify string `json:"verify,omitempty" yaml:"verify,omitempty"`
	// Role is "deliverable" (default) or "intermediate". Intermediate data
	// handoffs are tracked but do not count as TFL deliverables.
	Role string `json:"role,omitempty" yaml:"role,omitempty"`
	// Allocation declares who manages the output path. "run" (default) means
	// the CLI resolves the output into a run-specific directory under the
	// declared path and binds it to temporary programs. "fixed" means the SAS
	// program or an external process owns the exact declared path; the CLI
	// does not rewrite the path and records it as a reference, not as proof
	// that this run produced the file.
	Allocation string `json:"allocation,omitempty" yaml:"allocation,omitempty"`
	// Deliver is empty (verify only) or "local" (also write verified bytes
	// exclusively into the artifact directory as a local delivery package).
	Deliver string `json:"deliver,omitempty" yaml:"deliver,omitempty"`
}

const (
	RoleDeliverable  = "deliverable"
	RoleIntermediate = "intermediate"
)

const (
	VerifyBytes     = "bytes"
	VerifyReference = "reference"
)

const (
	AllocationRun   = "run"
	AllocationFixed = "fixed"
)

const (
	DeliverLocal = "local"
)

// OutputAllocation returns the effective path-allocation mode for an output.
func OutputAllocation(output Output) string {
	if strings.TrimSpace(output.Allocation) == "" {
		return AllocationRun
	}
	return strings.ToLower(strings.TrimSpace(output.Allocation))
}

// Issue is one validation problem.
type Issue struct {
	Severity string `json:"severity"`
	Task     string `json:"task,omitempty"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
}

func (i Issue) String() string {
	prefix := i.Severity
	if i.Task != "" {
		prefix += " " + i.Task
	}
	if i.Field != "" {
		prefix += "." + i.Field
	}
	return prefix + ": " + i.Message
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
var sasNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Load reads and validates a plan. It resolves relative program paths against
// the plan directory but does not stat them; use Check for filesystem facts.
func Load(file string) (Plan, []Issue, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return Plan{}, nil, fmt.Errorf("read compute plan %s: %w", file, err)
	}
	return Parse(file, content)
}

func Parse(file string, content []byte) (Plan, []Issue, error) {
	var plan Plan
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&plan); err != nil {
		return Plan{}, nil, fmt.Errorf("parse compute plan %s: %w", file, err)
	}
	absolute, err := absolutePath(file)
	if err != nil {
		return Plan{}, nil, err
	}
	plan.Path = absolute
	plan.Dir = filepath.Dir(absolute)
	plan.Raw = append([]byte(nil), content...)
	issues := Validate(plan)
	return plan, issues, nil
}

func absolutePath(file string) (string, error) {
	absolute, err := filepath.Abs(file)
	if err != nil {
		return "", fmt.Errorf("resolve plan path %s: %w", file, err)
	}
	return absolute, nil
}

// Validate checks document semantics without touching the filesystem.
func Validate(plan Plan) []Issue {
	var issues []Issue
	add := func(severity, task, field, format string, args ...any) {
		issues = append(issues, Issue{Severity: severity, Task: task, Field: field, Message: fmt.Sprintf(format, args...)})
	}

	if plan.Kind != Kind && plan.Kind != KindWorkflow {
		add("error", "", "kind", "kind must be %q or %q", Kind, KindWorkflow)
	}
	if plan.Version != Version {
		add("error", "", "version", "unsupported compute-plan version %d; this CLI supports version %d", plan.Version, Version)
	}
	if strings.TrimSpace(plan.Name) == "" {
		add("error", "", "name", "name is required")
	}
	if plan.MaxParallel < 0 {
		add("error", "", "maxParallel", "maxParallel must be at least 1")
	}
	if len(plan.Tasks) == 0 {
		add("error", "", "tasks", "at least one task is required")
	}
	if err := ValidateQC(plan.Defaults.QC); err != nil {
		add("error", "", "defaults.qc", "%v", err)
	}
	for index, task := range plan.Tasks {
		label := task.ID
		if label == "" {
			label = fmt.Sprintf("tasks[%d]", index)
		}
		if task.ID == "" {
			add("error", label, "id", "task id is required")
		} else if !idPattern.MatchString(task.ID) {
			add("error", label, "id", "task id %q must match %s", task.ID, idPattern)
		}
		if err := ValidateQC(task.QC); err != nil {
			add("error", label, "qc", "%v", err)
		}
		for name, value := range task.Variables {
			if !sasNamePattern.MatchString(name) {
				add("error", label, "variables", "variable name %q must be a SAS macro-safe identifier", name)
			}
			if strings.ContainsAny(value, ";\r\n") {
				add("error", label, "variables."+name, "variable value must not contain a semicolon or newline")
			}
		}
		validateProgram(label, task.Program, add)
		for needIndex, need := range task.Needs {
			if strings.TrimSpace(need) == "" {
				add("error", label, fmt.Sprintf("needs[%d]", needIndex), "need is empty")
			} else if need == task.ID {
				add("error", label, fmt.Sprintf("needs[%d]", needIndex), "a task cannot depend on itself")
			}
		}
		if len(task.Inputs) > 0 {
			seenInputs := map[string]struct{}{}
			for inputIndex, input := range task.Inputs {
				field := fmt.Sprintf("inputs[%d]", inputIndex)
				if !sasNamePattern.MatchString(input.Name) {
					add("error", label, field+".name", "input name %q must be a SAS macro-safe identifier", input.Name)
				} else if _, exists := seenInputs[input.Name]; exists {
					add("error", label, field+".name", "duplicate input name %q", input.Name)
				}
				seenInputs[input.Name] = struct{}{}
				fromSet := strings.TrimSpace(input.From) != ""
				storageSet := strings.TrimSpace(input.Storage) != ""
				pathSet := strings.TrimSpace(input.Path) != ""
				switch {
				case fromSet && (storageSet || pathSet):
					add("error", label, field, "input must use either from or storage+path, not both")
				case !fromSet && !(storageSet && pathSet):
					add("error", label, field, "input needs from, or storage and path")
				case fromSet:
					parts := strings.SplitN(input.From, ".", 2)
					if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
						add("error", label, field+".from", "input reference %q must be task.output", input.From)
					}
				case storageSet && pathSet:
					if _, err := cleanRel(input.Path); err != nil {
						add("error", label, field+".path", "%v", err)
					}
				}
			}
		}
		if len(task.Outputs) > 0 {
			seen := map[string]struct{}{}
			for outputIndex, output := range task.Outputs {
				field := fmt.Sprintf("outputs[%d]", outputIndex)
				if strings.TrimSpace(output.Name) == "" {
					add("error", label, field+".name", "output name is required")
				} else if _, exists := seen[output.Name]; exists {
					add("error", label, field+".name", "duplicate output name %q in one task", output.Name)
				}
				seen[output.Name] = struct{}{}
				if output.Storage == "" {
					add("error", label, field+".storage", "storage is required")
				}
				if _, err := cleanRel(output.Path); err != nil {
					add("error", label, field+".path", "%v", err)
				}
				switch output.Verify {
				case "", VerifyBytes, VerifyReference:
				default:
					add("error", label, field+".verify", "verify must be %q or %q", VerifyBytes, VerifyReference)
				}
				switch output.Role {
				case "", RoleDeliverable, RoleIntermediate:
				default:
					add("error", label, field+".role", "role must be %q or %q", RoleDeliverable, RoleIntermediate)
				}
				switch strings.ToLower(strings.TrimSpace(output.Allocation)) {
				case "", AllocationRun, AllocationFixed:
				default:
					add("error", label, field+".allocation", "allocation must be %q or %q", AllocationRun, AllocationFixed)
				}
				switch strings.ToLower(strings.TrimSpace(output.Deliver)) {
				case "":
				case DeliverLocal:
					if OutputVerify(output) != VerifyBytes {
						add("error", label, field+".deliver", "deliver: local requires verify: bytes")
					}
					if OutputAllocation(output) == AllocationFixed {
						add("error", label, field+".deliver", "deliver: local requires allocation: run; fixed paths cannot prove this run produced the file")
					}
				default:
					add("error", label, field+".deliver", "deliver must be %q or empty", DeliverLocal)
				}
			}
		}
	}

	tasks := map[string]Task{}
	for _, task := range plan.Tasks {
		if task.ID == "" {
			continue
		}
		if _, exists := tasks[task.ID]; exists {
			add("error", task.ID, "id", "duplicate task id %q", task.ID)
			continue
		}
		tasks[task.ID] = task
	}
	for _, task := range plan.Tasks {
		seenNeeds := map[string]struct{}{}
		for _, need := range task.Needs {
			if need == "" || need == task.ID {
				continue
			}
			if _, exists := seenNeeds[need]; exists {
				add("error", task.ID, "needs", "duplicate need %q", need)
			}
			seenNeeds[need] = struct{}{}
			if _, exists := tasks[need]; !exists {
				add("error", task.ID, "needs", "unknown need %q", need)
			}
		}
		if len(task.Conditions) > 0 {
			seenConditions := map[string]struct{}{}
			for index, condition := range task.Conditions {
				field := fmt.Sprintf("conditions[%d]", index)
				if condition.Task == "" || condition.Task == task.ID {
					add("error", task.ID, field, "condition task must name another task")
					continue
				}
				if _, exists := tasks[condition.Task]; !exists {
					add("error", task.ID, field, "unknown condition task %q", condition.Task)
					continue
				}
				if condition.On != ConditionSucceeded && condition.On != ConditionFailed {
					add("error", task.ID, field+".on", "condition must be succeeded or failed")
				}
				if _, exists := seenNeeds[condition.Task]; !exists {
					add("error", task.ID, field, "condition task %q must also be present in needs", condition.Task)
				}
				key := condition.Task + "\x00" + condition.On
				if _, exists := seenConditions[key]; exists {
					add("error", task.ID, field, "duplicate condition %s.%s", condition.Task, condition.On)
				}
				seenConditions[key] = struct{}{}
			}
		}
	}
	if len(plan.Acceptance) > 0 {
		seenAcceptance := map[string]struct{}{}
		for index, ref := range plan.Acceptance {
			field := fmt.Sprintf("acceptance.required[%d]", index)
			if _, exists := seenAcceptance[ref]; exists {
				add("error", "", field, "duplicate acceptance reference %q", ref)
				continue
			}
			seenAcceptance[ref] = struct{}{}
			parts := strings.SplitN(ref, ".", 2)
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				add("error", "", field, "acceptance reference %q must be task.output", ref)
				continue
			}
			producer, exists := tasks[parts[0]]
			if !exists {
				add("error", "", field, "unknown task %q", parts[0])
				continue
			}
			found := false
			for _, output := range producer.Outputs {
				if output.Name == parts[1] {
					found = true
					break
				}
			}
			if !found {
				add("error", "", field, "task %q has no output %q", parts[0], parts[1])
			}
		}
	}

	if _, err := BuildGraph(plan.Tasks); err != nil {
		add("error", "", "tasks", "%v", err)
	}

	for _, task := range plan.Tasks {
		for inputIndex, input := range task.Inputs {
			if strings.TrimSpace(input.From) == "" {
				continue
			}
			parts := strings.SplitN(input.From, ".", 2)
			if len(parts) != 2 {
				continue
			}
			producer, exists := tasks[parts[0]]
			if !exists {
				add("error", task.ID, fmt.Sprintf("inputs[%d].from", inputIndex), "unknown task %q", parts[0])
				continue
			}
			found := false
			for _, output := range producer.Outputs {
				if output.Name == parts[1] {
					found = true
					break
				}
			}
			if !found {
				add("error", task.ID, fmt.Sprintf("inputs[%d].from", inputIndex), "task %q has no output %q", parts[0], parts[1])
				continue
			}
			if !ordered(tasks, task.ID, parts[0]) {
				add("error", task.ID, fmt.Sprintf("inputs[%d].from", inputIndex), "input producer %q must be an upstream dependency in needs", parts[0])
			}
		}
	}

	// One shared session may have only one in-flight job, so tasks in the
	// same group must be totally ordered by Needs.
	groups := map[string][]string{}
	for _, task := range plan.Tasks {
		group := effectiveSession(plan.Defaults, task)
		if group == "" {
			continue
		}
		groups[group] = append(groups[group], task.ID)
	}
	for group, ids := range groups {
		sort.Strings(ids)
		for i := 0; i < len(ids); i++ {
			for j := i + 1; j < len(ids); j++ {
				if !ordered(tasks, ids[i], ids[j]) && !ordered(tasks, ids[j], ids[i]) {
					add("error", ids[i], "session", "tasks %q and %q share session %q but are not ordered by needs; one shared session permits one in-flight job", ids[i], ids[j], group)
				}
			}
		}
	}

	// Programs, inputs, and outputs share one storage namespace. Multiple
	// readers may reference the same path, but two writers and a writer
	// overwriting a program/input are rejected. Compare case-insensitively
	// because a Windows SMB mount or case-insensitive server filesystem treats
	// case variants as the same file. Resolution after a project manifest and
	// mounts add server-path and local-alias checks in plan_check.go.
	paths := map[string]string{}
	pathStorage := map[string]string{}
	pathRel := map[string]string{}
	pathKey := func(storage, cleaned string) string {
		return strings.ToLower(storage) + "\x00" + strings.ToLower(cleaned)
	}
	addPath := func(taskID, field, prefix, owner, storage, rel string, writer bool) {
		cleaned, err := cleanRel(rel)
		if err != nil || storage == "" {
			return
		}
		key := pathKey(storage, cleaned)
		stored := prefix + " " + owner
		other, exists := paths[key]
		if exists {
			otherWriter := strings.HasPrefix(other, "output ")
			if writer || otherWriter {
				add("error", taskID, field, "%s %s conflicts with %s", prefix, rel, other)
				return
			}
			// Multiple readers of one path are allowed.
			return
		}
		paths[key] = stored
		pathStorage[key] = storage
		pathRel[key] = cleaned
	}
	for _, task := range plan.Tasks {
		addPath(task.ID, "program.path", "program", task.ID, task.Program.Storage, task.Program.Path, false)
	}
	for _, task := range plan.Tasks {
		for inputIndex, input := range task.Inputs {
			if input.Storage == "" || input.Path == "" {
				continue
			}
			addPath(task.ID, fmt.Sprintf("inputs[%d].path", inputIndex), "input", task.ID+"/"+input.Name, input.Storage, input.Path, false)
		}
	}
	for _, task := range plan.Tasks {
		for outputIndex, output := range task.Outputs {
			addPath(task.ID, fmt.Sprintf("outputs[%d].path", outputIndex), "output", task.ID+"/"+output.Name, output.Storage, output.Path, true)
		}
	}
	// A declared file path must not be a directory prefix of another declared
	// path in the same logical storage.
	for aKey, aRel := range pathRel {
		for bKey, bRel := range pathRel {
			if aKey >= bKey || pathStorage[aKey] != pathStorage[bKey] {
				continue
			}
			lowerA := strings.ToLower(aRel)
			lowerB := strings.ToLower(bRel)
			if strings.HasPrefix(lowerA, lowerB+"/") {
				add("error", "", "paths", "%s conflicts with %s: one path is a directory prefix of the other", aRel, bRel)
			} else if strings.HasPrefix(lowerB, lowerA+"/") {
				add("error", "", "paths", "%s conflicts with %s: one path is a directory prefix of the other", aRel, bRel)
			}
		}
	}
	return issues
}

func validateProgram(task string, program Program, add func(severity, task, field, format string, args ...any)) {
	sources := 0
	if strings.TrimSpace(program.File) != "" {
		sources++
	}
	storageSet := strings.TrimSpace(program.Storage) != ""
	pathSet := strings.TrimSpace(program.Path) != ""
	if storageSet || pathSet {
		sources++
		if !storageSet || !pathSet {
			add("error", task, "program", "a storage program needs both storage and path")
		}
	}
	switch {
	case sources == 0:
		add("error", task, "program", "program needs file, or storage and path")
	case sources > 1:
		add("error", task, "program", "program must define exactly one source: file, or storage and path")
	}
	if storageSet && pathSet {
		if _, err := cleanRel(program.Path); err != nil {
			add("error", task, "program.path", "%v", err)
		}
	}
	if strings.Contains(program.File, "\x00") {
		add("error", task, "program.file", "file contains a NUL byte")
	}
}

// ValidateQC accepts only the documented policies; an empty value means the
// plan default.
func ValidateQC(value string) error {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "off", "errors", "warnings", "strict":
		return nil
	default:
		return fmt.Errorf("unsupported qc policy %q; use off, errors, warnings, or strict", value)
	}
}

func cleanRel(value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return "", fmt.Errorf("path is empty")
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(normalized, "//") {
		return "", fmt.Errorf("path %q is UNC-style; project paths are storage-relative", value)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("path %q contains a Windows drive letter; project paths are storage-relative", value)
	}
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("path %q must be relative to a project storage root", value)
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == "" {
		return "", fmt.Errorf("path %q does not name a file", value)
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q escapes the storage root", value)
	}
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return "", fmt.Errorf("path %q must not contain .. segments", value)
		}
	}
	return cleaned, nil
}

// OutputVerify resolves the acceptance channel. Intermediates default to a
// reference because they are not formal deliverables; deliverables default to
// byte verification.
func OutputVerify(output Output) string {
	if output.Verify != "" {
		return output.Verify
	}
	if output.Role == RoleIntermediate {
		return VerifyReference
	}
	return VerifyBytes
}

func effectiveSession(defaults Defaults, task Task) string {
	if strings.TrimSpace(task.Session) != "" {
		return strings.TrimSpace(task.Session)
	}
	return strings.TrimSpace(defaults.Session)
}

// EffectiveSession is the exported form used by runners.
func EffectiveSession(plan Plan, task Task) string {
	return effectiveSession(plan.Defaults, task)
}

// ordered reports whether to depends (transitively) on from.
func ordered(tasks map[string]Task, to, from string) bool {
	seen := map[string]struct{}{}
	var visit func(id string) bool
	visit = func(id string) bool {
		if id == from {
			return true
		}
		if _, ok := seen[id]; ok {
			return false
		}
		seen[id] = struct{}{}
		for _, need := range tasks[id].Needs {
			if visit(need) {
				return true
			}
		}
		return false
	}
	return visit(to)
}

// HasErrors reports whether any issue blocks a run.
func HasErrors(issues []Issue) bool {
	for _, issue := range issues {
		if issue.Severity == "error" {
			return true
		}
	}
	return false
}

// Edge is one dependency edge.
type Edge struct {
	Task string `json:"task"`
	Need string `json:"need"`
}

// Graph is the resolved DAG. Levels group tasks whose dependencies are all in
// earlier levels; order is a deterministic topological order.
type Graph struct {
	Order  []string   `json:"order"`
	Levels [][]string `json:"levels"`
	Edges  []Edge     `json:"edges"`
}

// BuildGraph validates IDs, references, and cycles and returns a deterministic
// graph. Tasks are sorted by ID inside each level so parallel dispatch does not
// depend on document order.
func BuildGraph(tasks []Task) (Graph, error) {
	byID := map[string]Task{}
	for _, task := range tasks {
		if task.ID == "" {
			return Graph{}, fmt.Errorf("task id is empty")
		}
		if _, exists := byID[task.ID]; exists {
			return Graph{}, fmt.Errorf("duplicate task id %q", task.ID)
		}
		byID[task.ID] = task
	}
	for _, task := range tasks {
		for _, need := range task.Needs {
			if need == task.ID {
				return Graph{}, fmt.Errorf("task %q depends on itself", task.ID)
			}
			if _, exists := byID[need]; !exists {
				return Graph{}, fmt.Errorf("task %q needs unknown task %q", task.ID, need)
			}
		}
	}

	indegree := map[string]int{}
	dependents := map[string][]string{}
	for _, task := range tasks {
		indegree[task.ID] = len(uniqueStrings(task.Needs))
		for _, need := range uniqueStrings(task.Needs) {
			dependents[need] = append(dependents[need], task.ID)
		}
	}
	remaining := make([]string, 0, len(tasks))
	for id := range byID {
		remaining = append(remaining, id)
	}
	sort.Strings(remaining)

	graph := Graph{Edges: []Edge{}}
	for _, task := range tasks {
		for _, need := range uniqueStrings(task.Needs) {
			graph.Edges = append(graph.Edges, Edge{Task: task.ID, Need: need})
		}
	}
	sort.Slice(graph.Edges, func(i, j int) bool {
		if graph.Edges[i].Task != graph.Edges[j].Task {
			return graph.Edges[i].Task < graph.Edges[j].Task
		}
		return graph.Edges[i].Need < graph.Edges[j].Need
	})

	done := map[string]bool{}
	for len(done) < len(byID) {
		level := make([]string, 0)
		for _, id := range remaining {
			if done[id] || indegree[id] > 0 {
				continue
			}
			level = append(level, id)
		}
		if len(level) == 0 {
			var cycle []string
			for _, id := range remaining {
				if !done[id] {
					cycle = append(cycle, id)
				}
			}
			sort.Strings(cycle)
			return Graph{}, fmt.Errorf("dependency cycle involving %s", strings.Join(cycle, ", "))
		}
		sort.Strings(level)
		graph.Levels = append(graph.Levels, level)
		graph.Order = append(graph.Order, level...)
		for _, id := range level {
			done[id] = true
			for _, dependent := range dependents[id] {
				indegree[dependent]--
			}
		}
	}
	return graph, nil
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
