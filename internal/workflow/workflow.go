// Package workflow parses the single-file SAS workflow format and normalizes
// it into the shared internal DAG. It adds only bounded dependency conditions
// (succeeded / failed), automatic input-producer edges, and workflow metadata;
// it does not implement a second scheduler.
package workflow

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dingdayu/viya-cli/internal/plan"
	"github.com/dingdayu/viya-cli/internal/project"
	"gopkg.in/yaml.v3"
)

const (
	Kind        = plan.Kind
	Version     = plan.Version
	StorageName = "root"
)

type Document struct {
	Schema      string     `json:"$schema,omitempty" yaml:"$schema,omitempty"`
	Kind        string     `json:"kind" yaml:"kind"`
	Version     int        `json:"version" yaml:"version"`
	Name        string     `json:"name" yaml:"name"`
	Study       *Study     `json:"study,omitempty" yaml:"study,omitempty"`
	Root        string     `json:"root,omitempty" yaml:"root,omitempty"`
	MaxParallel int        `json:"maxParallel,omitempty" yaml:"maxParallel,omitempty"`
	Defaults    Defaults   `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	Inputs      []Input    `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	Steps       []Step     `json:"steps" yaml:"steps"`
	Acceptance  Acceptance `json:"acceptance,omitempty" yaml:"acceptance,omitempty"`
}

type Study struct {
	Protocol          string `json:"protocol,omitempty" yaml:"protocol,omitempty"`
	SAPVersion        string `json:"sapVersion,omitempty" yaml:"sapVersion,omitempty"`
	TFLVersion        string `json:"tflVersion,omitempty" yaml:"tflVersion,omitempty"`
	DenominatorSource string `json:"denominatorSource,omitempty" yaml:"denominatorSource,omitempty"`
}

type Defaults struct {
	QC      string `json:"qc,omitempty" yaml:"qc,omitempty"`
	Session string `json:"session,omitempty" yaml:"session,omitempty"`
}

type Input struct {
	Name     string `json:"name" yaml:"name"`
	Path     string `json:"path,omitempty" yaml:"path,omitempty"`
	Snapshot string `json:"snapshot,omitempty" yaml:"snapshot,omitempty"`
	Format   string `json:"format,omitempty" yaml:"format,omitempty"`
}

type Step struct {
	ID        string            `json:"id" yaml:"id"`
	Name      string            `json:"name,omitempty" yaml:"name,omitempty"`
	Program   Program           `json:"program" yaml:"program"`
	Depends   []string          `json:"depends,omitempty" yaml:"depends,omitempty"`
	Inputs    []StepInput       `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	Variables map[string]string `json:"variables,omitempty" yaml:"variables,omitempty"`
	Outputs   []Output          `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	QC        string            `json:"qc,omitempty" yaml:"qc,omitempty"`
	Session   string            `json:"session,omitempty" yaml:"session,omitempty"`
}

type Program struct {
	File    string `json:"file,omitempty" yaml:"file,omitempty"`
	SASPath string `json:"sasPath,omitempty" yaml:"sasPath,omitempty"`
}

func (p *Program) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		var value string
		if err := node.Decode(&value); err != nil {
			return err
		}
		p.File = strings.TrimSpace(value)
		return nil
	case yaml.MappingNode:
		for index := 0; index < len(node.Content); index += 2 {
			key := node.Content[index].Value
			valueNode := node.Content[index+1]
			var value string
			if err := valueNode.Decode(&value); err != nil {
				return fmt.Errorf("workflow program %s must be a string: %w", key, err)
			}
			switch key {
			case "file":
				p.File = strings.TrimSpace(value)
			case "sasPath":
				p.SASPath = strings.TrimSpace(value)
			default:
				return fmt.Errorf("field %s not found in workflow program (use file or sasPath)", key)
			}
		}
		return nil
	default:
		return fmt.Errorf("workflow program must be a local file string or an object with file or sasPath")
	}
}

type StepInput struct {
	Name string `json:"name" yaml:"name"`
	From string `json:"from,omitempty" yaml:"from,omitempty"`
	Path string `json:"path,omitempty" yaml:"path,omitempty"`
}

type Output struct {
	Name       string `json:"name" yaml:"name"`
	Path       string `json:"path" yaml:"path"`
	Role       string `json:"role,omitempty" yaml:"role,omitempty"`
	Verify     string `json:"verify,omitempty" yaml:"verify,omitempty"`
	Allocation string `json:"allocation,omitempty" yaml:"allocation,omitempty"`
	Deliver    string `json:"deliver,omitempty" yaml:"deliver,omitempty"`
}

type Acceptance struct {
	Required []string `json:"required,omitempty" yaml:"required,omitempty"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var sasNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func unsupportedKindError(kind string) string {
	return fmt.Sprintf("unsupported workflow kind %q; workflow check/run accept only kind %q version %d", kind, Kind, Version)
}

// Load reads a workflow document from disk.
func Load(file string) (plan.Plan, *project.Manifest, Document, []plan.Issue, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return plan.Plan{}, nil, Document{}, nil, fmt.Errorf("read workflow %s: %w", file, err)
	}
	return Parse(file, content)
}

// Parse parses and normalizes one workflow file. Unknown fields, duplicate
// keys, non-string scalar values, and mismatched formats are rejected before
// any remote submission.
func Parse(file string, content []byte) (plan.Plan, *project.Manifest, Document, []plan.Issue, error) {
	var header struct {
		Kind    string `yaml:"kind"`
		Version int    `yaml:"version"`
	}
	if err := yaml.Unmarshal(content, &header); err == nil && strings.TrimSpace(header.Kind) != "" && header.Kind != Kind {
		return plan.Plan{}, nil, Document{}, nil, fmt.Errorf("%s", unsupportedKindError(header.Kind))
	}
	if err := validateWorkflowSource(content); err != nil {
		return plan.Plan{}, nil, Document{}, nil, fmt.Errorf("parse workflow %s: %w; expected kind: %s, version: %d", file, err, Kind, Version)
	}
	var doc Document
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&doc); err != nil {
		return plan.Plan{}, nil, Document{}, nil, fmt.Errorf("parse workflow %s: %w; expected kind: %s, version: %d", file, err, Kind, Version)
	}
	absolute, err := filepath.Abs(file)
	if err != nil {
		return plan.Plan{}, nil, Document{}, nil, fmt.Errorf("resolve workflow path %s: %w", file, err)
	}
	var issues []plan.Issue
	add := func(severity, task, field, format string, args ...any) {
		issues = append(issues, plan.Issue{Severity: severity, Task: task, Field: field, Message: fmt.Sprintf(format, args...)})
	}
	if doc.Kind != Kind {
		add("error", "", "kind", "%s", unsupportedKindError(doc.Kind))
	}
	if doc.Version != Version {
		add("error", "", "version", "unsupported workflow version %d; this CLI supports version %d", doc.Version, Version)
	}
	if strings.TrimSpace(doc.Name) == "" {
		add("error", "", "name", "name is required")
	}
	if doc.MaxParallel < 0 {
		add("error", "", "maxParallel", "maxParallel must be at least 1")
	}
	if err := plan.ValidateQC(doc.Defaults.QC); err != nil {
		add("error", "", "defaults.qc", "%v", err)
	}
	root := strings.TrimSpace(doc.Root)
	if root != "" {
		if err := validateRoot(root); err != nil {
			add("error", "", "root", "%v", err)
		}
	}
	if len(doc.Steps) == 0 {
		add("error", "", "steps", "at least one step is required")
	}

	topInputs := map[string]Input{}
	var manifest *project.Manifest
	if root != "" {
		manifest = &project.Manifest{
			Kind:    project.Kind,
			Version: project.Version,
			Name:    strings.TrimSpace(doc.Name),
			Storage: []project.Storage{{Name: StorageName, ServerRoot: root}},
		}
		if doc.Study != nil {
			manifest.Study.Protocol = doc.Study.Protocol
			manifest.Study.TFLVersion = doc.Study.TFLVersion
			manifest.Study.SAP.Version = doc.Study.SAPVersion
		}
	}
	var workflowInputs []plan.Input
	seenTopInputs := map[string]struct{}{}
	seenTopInputsLower := map[string]string{}
	for index, input := range doc.Inputs {
		field := fmt.Sprintf("inputs[%d]", index)
		name := strings.TrimSpace(input.Name)
		if !idPattern.MatchString(name) {
			add("error", "", field+".name", "input name %q must be a SAS-safe identifier matching %s", input.Name, idPattern)
			continue
		}
		if _, exists := seenTopInputs[name]; exists {
			add("error", "", field+".name", "duplicate input name %q", name)
			continue
		}
		if previous, exists := seenTopInputsLower[strings.ToLower(name)]; exists {
			add("error", "", field+".name", "input name %q conflicts with %q: both generate SAS macro variable VIYA_INPUT_%s", name, previous, strings.ToUpper(name))
			continue
		}
		if binding := "VIYA_INPUT_" + strings.ToUpper(name); len(binding) > 32 {
			add("error", "", field+".name", "input name %q produces SAS macro variable %q longer than 32 characters", name, binding)
		}
		seenTopInputs[name] = struct{}{}
		seenTopInputsLower[strings.ToLower(name)] = name
		topInputs[name] = input
		if strings.TrimSpace(input.Path) == "" {
			add("error", "", field+".path", "input path is required")
			continue
		}
		if root == "" {
			add("error", "", field+".path", "input path requires root because workflow paths are relative to the SAS-side root")
			continue
		}
		cleaned, cleanErr := project.CleanRel(input.Path)
		if cleanErr != nil {
			add("error", "", field+".path", "%v", cleanErr)
			continue
		}
		workflowInputs = append(workflowInputs, plan.Input{Name: name, Storage: StorageName, Path: cleaned})
		if manifest != nil {
			manifest.Raw = append(manifest.Raw, project.Raw{Name: name, Storage: StorageName, Path: cleaned, Snapshot: input.Snapshot, Format: input.Format})
		}
	}

	taskByID := map[string]Step{}
	seenStepIDsLower := map[string]string{}
	outputsByTask := map[string]map[string]struct{}{}
	for index, step := range doc.Steps {
		label := step.ID
		if label == "" {
			label = fmt.Sprintf("steps[%d]", index)
		}
		if step.ID == "" {
			add("error", label, "id", "step id is required")
		} else if !idPattern.MatchString(step.ID) {
			add("error", label, "id", "step id %q must match %s (no dots or separators; this keeps task.output references and status bindings unambiguous)", step.ID, idPattern)
		} else if _, exists := taskByID[step.ID]; exists {
			add("error", label, "id", "duplicate step id %q", step.ID)
		} else if previous, exists := seenStepIDsLower[strings.ToLower(step.ID)]; exists {
			add("error", label, "id", "step id %q conflicts with %q: SAS macro variable names are case-insensitive (for example VIYA_STEP_%s_EXECUTION)", step.ID, previous, strings.ToUpper(step.ID))
		} else {
			taskByID[step.ID] = step
			seenStepIDsLower[strings.ToLower(step.ID)] = step.ID
			for _, suffix := range []string{"_EXECUTION", "_GATE", "_ARTIFACTS"} {
				binding := "VIYA_STEP_" + strings.ToUpper(step.ID) + suffix
				if !sasNamePattern.MatchString(binding) || len(binding) > 32 {
					add("error", label, "id", "step id %q produces SAS macro variable %q that is not a valid SAS name (maximum 32 characters)", step.ID, binding)
				}
			}
		}
		if err := plan.ValidateQC(step.QC); err != nil {
			add("error", label, "qc", "%v", err)
		}
		if strings.TrimSpace(step.Program.File) != "" && strings.TrimSpace(step.Program.SASPath) != "" {
			add("error", label, "program", "program must define exactly one of file or sasPath")
		} else if strings.TrimSpace(step.Program.File) == "" && strings.TrimSpace(step.Program.SASPath) == "" {
			add("error", label, "program", "program needs file (local SAS file) or sasPath (relative to root)")
		}
		if strings.TrimSpace(step.Program.SASPath) != "" {
			if root == "" {
				add("error", label, "program.sasPath", "program.sasPath requires root")
			} else if _, cleanErr := project.CleanRel(step.Program.SASPath); cleanErr != nil {
				add("error", label, "program.sasPath", "%v", cleanErr)
			}
		}
		seenOutputNames := map[string]struct{}{}
		for outputIndex, output := range step.Outputs {
			field := fmt.Sprintf("outputs[%d]", outputIndex)
			name := strings.TrimSpace(output.Name)
			if name == "" {
				add("error", label, field+".name", "output name is required")
			} else if _, exists := seenOutputNames[name]; exists {
				add("error", label, field+".name", "duplicate output name %q", name)
				continue
			} else {
				seenOutputNames[name] = struct{}{}
			}
			if strings.TrimSpace(output.Path) == "" {
				add("error", label, field+".path", "output path is required")
				continue
			}
			if root == "" {
				add("error", label, field+".path", "output path requires root because workflow paths are relative to the SAS-side root")
				continue
			}
			if _, cleanErr := project.CleanRel(output.Path); cleanErr != nil {
				add("error", label, field+".path", "%v", cleanErr)
			}
			key := outputBindingKey(name)
			for _, prefix := range []string{"VIYA_OUTPUT_DIR_", "VIYA_OUTPUT_PATH_", "VIYA_OUTPUT_FILE_"} {
				binding := prefix + key
				if !sasNamePattern.MatchString(binding) || len(binding) > 32 {
					add("error", label, field+".name", "output name %q produces SAS macro variable %q that is not a valid SAS name (maximum 32 characters)", output.Name, binding)
				}
			}
		}
		outputsByTask[step.ID] = seenOutputNames
		seenInputs := map[string]struct{}{}
		seenInputsLower := map[string]string{}
		for inputIndex, input := range step.Inputs {
			field := fmt.Sprintf("inputs[%d]", inputIndex)
			trimmedName := strings.TrimSpace(input.Name)
			if !idPattern.MatchString(trimmedName) {
				add("error", label, field+".name", "input name %q must be a SAS-safe identifier", input.Name)
			} else if _, exists := seenInputs[trimmedName]; exists {
				add("error", label, field+".name", "duplicate input name %q", input.Name)
			} else if previous, exists := seenInputsLower[strings.ToLower(trimmedName)]; exists {
				add("error", label, field+".name", "input name %q conflicts with %q: SAS macro variable names are case-insensitive", input.Name, previous)
			} else if topName, exists := seenTopInputsLower[strings.ToLower(trimmedName)]; exists {
				add("error", label, field+".name", "input name %q conflicts with top-level input %q: both generate SAS macro variable VIYA_INPUT_%s", input.Name, topName, strings.ToUpper(trimmedName))
			} else {
				seenInputs[trimmedName] = struct{}{}
				seenInputsLower[strings.ToLower(trimmedName)] = trimmedName
				if binding := "VIYA_INPUT_" + strings.ToUpper(trimmedName); len(binding) > 32 {
					add("error", label, field+".name", "input name %q produces SAS macro variable %q longer than 32 characters", input.Name, binding)
				}
			}
			from := strings.TrimSpace(input.From)
			inputPath := strings.TrimSpace(input.Path)
			hasPath := inputPath != ""
			hasFrom := from != ""
			switch {
			case hasFrom && hasPath:
				add("error", label, field, "input must use either from or path, not both")
			case !hasFrom && !hasPath:
				add("error", label, field, "input needs from: task.output or path")
			case hasFrom:
				parts := strings.Split(from, ".")
				if len(parts) != 2 || !idPattern.MatchString(parts[0]) || parts[0] == "" || parts[1] == "" {
					add("error", label, field+".from", "input reference %q must be task.output (step IDs cannot contain dots)", from)
				}
			case hasPath:
				if root == "" {
					add("error", label, field+".path", "input path requires root")
				} else if _, cleanErr := project.CleanRel(inputPath); cleanErr != nil {
					add("error", label, field+".path", "%v", cleanErr)
				}
			}
		}
		// depends syntax and references
		seenDepends := map[string]struct{}{}
		for depIndex, raw := range step.Depends {
			field := fmt.Sprintf("depends[%d]", depIndex)
			condition, parseErr := parseDepends(raw)
			if parseErr != nil {
				add("error", label, field, "%v", parseErr)
				continue
			}
			if condition.Task == step.ID {
				add("error", label, field, "a step cannot depend on itself")
				continue
			}
			key := condition.Task + "." + condition.On
			if _, exists := seenDepends[key]; exists {
				add("error", label, field, "duplicate dependency condition %q", raw)
				continue
			}
			seenDepends[key] = struct{}{}
		}
	}

	normalizedTasks := make([]plan.Task, 0, len(doc.Steps))
	for _, step := range doc.Steps {
		if step.ID == "" {
			continue
		}
		task := plan.Task{
			ID:        step.ID,
			Name:      step.Name,
			Variables: step.Variables,
			QC:        step.QC,
			Session:   strings.TrimSpace(step.Session),
		}
		if strings.TrimSpace(step.Program.File) != "" {
			task.Program.File = strings.TrimSpace(step.Program.File)
		} else if strings.TrimSpace(step.Program.SASPath) != "" && root != "" {
			if cleaned, cleanErr := project.CleanRel(step.Program.SASPath); cleanErr == nil {
				task.Program.Storage = StorageName
				task.Program.Path = cleaned
			}
		}
		conditionSeen := map[string]int{}
		addCondition := func(condition plan.Condition) {
			key := condition.Task + "\x00" + condition.On
			if existing, ok := conditionSeen[key]; ok {
				// An explicit condition is preferred over an implicit edge.
				if task.Conditions[existing].Implicit && !condition.Implicit {
					task.Conditions[existing] = condition
				}
				return
			}
			conditionSeen[key] = len(task.Conditions)
			task.Conditions = append(task.Conditions, condition)
		}
		for _, raw := range step.Depends {
			condition, parseErr := parseDepends(raw)
			if parseErr != nil || condition.Task == step.ID {
				continue
			}
			if _, exists := taskByID[condition.Task]; !exists {
				add("error", step.ID, "depends", "unknown step %q", condition.Task)
				continue
			}
			addCondition(condition)
		}
		for inputIndex, input := range step.Inputs {
			field := fmt.Sprintf("inputs[%d]", inputIndex)
			name := strings.TrimSpace(input.Name)
			from := strings.TrimSpace(input.From)
			inputPath := strings.TrimSpace(input.Path)
			if from != "" {
				parts := strings.Split(from, ".")
				if len(parts) != 2 || !idPattern.MatchString(parts[0]) || parts[1] == "" {
					continue
				}
				producer, exists := taskByID[parts[0]]
				if !exists {
					add("error", step.ID, field+".from", "unknown step %q", parts[0])
					continue
				}
				if parts[0] == step.ID {
					add("error", step.ID, field+".from", "a step cannot consume its own output")
					continue
				}
				if _, exists := outputsByTask[parts[0]][parts[1]]; !exists && producer.ID != "" {
					add("error", step.ID, field+".from", "step %q has no output %q", parts[0], parts[1])
					continue
				}
				task.Inputs = append(task.Inputs, plan.Input{Name: name, From: from})
				addCondition(plan.Condition{Task: parts[0], On: plan.ConditionSucceeded, Implicit: true})
				continue
			}
			if inputPath != "" && root != "" {
				if cleaned, cleanErr := project.CleanRel(inputPath); cleanErr == nil {
					task.Inputs = append(task.Inputs, plan.Input{Name: name, Storage: StorageName, Path: cleaned})
				}
			}
		}
		for _, output := range step.Outputs {
			if root == "" {
				continue
			}
			cleaned, cleanErr := project.CleanRel(output.Path)
			if cleanErr != nil {
				continue
			}
			task.Outputs = append(task.Outputs, plan.Output{
				Name:       strings.TrimSpace(output.Name),
				Storage:    StorageName,
				Path:       cleaned,
				Role:       output.Role,
				Verify:     output.Verify,
				Allocation: output.Allocation,
				Deliver:    output.Deliver,
			})
		}
		// Needs is the union of all condition tasks in deterministic order.
		seenNeeds := map[string]struct{}{}
		for _, condition := range task.Conditions {
			if _, exists := seenNeeds[condition.Task]; exists {
				continue
			}
			seenNeeds[condition.Task] = struct{}{}
			task.Needs = append(task.Needs, condition.Task)
		}
		normalizedTasks = append(normalizedTasks, task)
	}
	if doc.Acceptance.Required != nil {
		for index, ref := range doc.Acceptance.Required {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				add("error", "", fmt.Sprintf("acceptance.required[%d]", index), "acceptance reference is empty")
			}
		}
	}

	normalized := plan.Plan{
		Kind:               Kind,
		Version:            Version,
		Name:               strings.TrimSpace(doc.Name),
		MaxParallel:        doc.MaxParallel,
		Defaults:           plan.Defaults{QC: doc.Defaults.QC, Session: strings.TrimSpace(doc.Defaults.Session)},
		Tasks:              normalizedTasks,
		WorkflowRoot:       root,
		WorkflowInputs:     workflowInputs,
		Acceptance:         append([]string(nil), doc.Acceptance.Required...),
		AcceptanceExplicit: doc.Acceptance.Required != nil,
		Path:               absolute,
		Dir:                filepath.Dir(absolute),
		Raw:                append([]byte(nil), content...),
	}
	// Reuse the shared plan validator for IDs, programs, inputs, outputs,
	// paths, graph cycles, bindings, conditions, acceptance, and shared-session
	// ordering. Deduplicate issues already reported with the same meaning.
	seenIssues := map[string]struct{}{}
	for _, issue := range issues {
		seenIssues[issueTaskKey(issue)] = struct{}{}
	}
	for _, issue := range plan.Validate(normalized) {
		if _, exists := seenIssues[issueTaskKey(issue)]; exists {
			continue
		}
		issues = append(issues, issue)
	}
	return normalized, manifest, doc, issues, nil
}

func issueTaskKey(issue plan.Issue) string {
	return issue.Severity + "\x00" + issue.Task + "\x00" + issue.Field + "\x00" + issue.Message
}

func parseDepends(raw string) (plan.Condition, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return plan.Condition{}, fmt.Errorf("dependency condition is empty; use step, step.Succeeded, or step.Failed")
	}
	parts := strings.Split(value, ".")
	if len(parts) == 1 {
		if !idPattern.MatchString(parts[0]) {
			return plan.Condition{}, fmt.Errorf("dependency %q must name a SAS-safe step id", raw)
		}
		return plan.Condition{Task: parts[0], On: plan.ConditionSucceeded}, nil
	}
	if len(parts) != 2 || !idPattern.MatchString(parts[0]) {
		return plan.Condition{}, fmt.Errorf("dependency %q must be step, step.Succeeded, or step.Failed", raw)
	}
	switch parts[1] {
	case "Succeeded":
		return plan.Condition{Task: parts[0], On: plan.ConditionSucceeded}, nil
	case "Failed":
		return plan.Condition{Task: parts[0], On: plan.ConditionFailed}, nil
	default:
		return plan.Condition{}, fmt.Errorf("dependency %q has unsupported condition %q; use step, step.Succeeded, or step.Failed (no arbitrary expressions)", raw, parts[1])
	}
}

func validateRoot(root string) error {
	if strings.ContainsAny(root, "\x00\r\n\\") {
		return fmt.Errorf("root %q must be an absolute forward-slash SAS-side path", root)
	}
	if !strings.HasPrefix(root, "/") {
		return fmt.Errorf("root %q must be an absolute SAS-side path", root)
	}
	if path.Clean(root) != root {
		return fmt.Errorf("root %q must be a clean absolute path", root)
	}
	for _, segment := range strings.Split(root, "/") {
		if segment == "." || segment == ".." {
			return fmt.Errorf("root %q must not contain dot segments", root)
		}
	}
	return nil
}

func outputBindingKey(name string) string {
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

// validateWorkflowSource enforces the YAML/JSON shape before decoding: one
// document only, string scalar values everywhere except version/maxParallel
// integers, and no duplicate mapping keys (including inside program objects,
// which use a custom unmarshaler).
func validateWorkflowSource(content []byte) error {
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if err == io.EOF {
			return fmt.Errorf("workflow file is empty")
		}
		return err
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != nil && err != io.EOF {
		return err
	} else if err == nil && len(extra.Content) > 0 {
		return fmt.Errorf("workflow file must contain exactly one YAML or JSON document")
	}
	return validateWorkflowNode(&document, "", "", true)
}

func validateWorkflowNode(node *yaml.Node, path, key string, root bool) error {
	if node == nil {
		return nil
	}
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			if err := validateWorkflowNode(child, path, key, root); err != nil {
				return err
			}
		}
		return nil
	case yaml.MappingNode:
		seen := map[string]int{}
		for index := 0; index+1 < len(node.Content); index += 2 {
			keyNode := node.Content[index]
			valueNode := node.Content[index+1]
			if keyNode.Kind != yaml.ScalarNode || keyNode.Tag != "!!str" {
				return fmt.Errorf("mapping key at line %d must be a string", keyNode.Line)
			}
			name := keyNode.Value
			if previous, exists := seen[name]; exists {
				where := path
				if where == "" {
					where = "workflow"
				}
				return fmt.Errorf("duplicate mapping key %q in %s (lines %d and %d)", name, where, previous, keyNode.Line)
			}
			seen[name] = keyNode.Line
			childPath := name
			if path != "" {
				childPath = path + "." + name
			}
			if err := validateWorkflowNode(valueNode, childPath, name, root && path == ""); err != nil {
				return err
			}
		}
		return nil
	case yaml.SequenceNode:
		for index, child := range node.Content {
			childPath := fmt.Sprintf("%s[%d]", path, index)
			if err := validateWorkflowNode(child, childPath, "", false); err != nil {
				return err
			}
		}
		return nil
	case yaml.ScalarNode:
		if root && path == "" && node.Tag == "!!int" {
			return nil
		}
		if (key == "version" || key == "maxParallel") && strings.Count(path, ".") == 0 && node.Tag == "!!int" {
			return nil
		}
		if node.Tag != "!!str" {
			where := path
			if where == "" {
				where = "value"
			}
			return fmt.Errorf("workflow field %s must be a string, not %s (line %d)", where, node.Tag, node.Line)
		}
		return nil
	case yaml.AliasNode:
		return fmt.Errorf("YAML aliases are not supported in workflow files (line %d)", node.Line)
	default:
		return nil
	}
}
