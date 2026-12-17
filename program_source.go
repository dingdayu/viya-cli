package main

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dingdayu/viya-cli/internal/project"
)

// programSourceInfo separates three different facts that are easy to confuse:
//   - the locally submitted bytes (local file, stdin, or inline --code);
//   - a SAS-side / Pod path derived by segment mapping from a client mount;
//   - the source the running SAS process actually reads (submitted job code,
//     a Batch file-set member, or a %include storage reference).
//
// DerivedPodPath is never proof that the Pod read that file or that its bytes
// match the submitted code. PodSourceVerified remains false unless a verified
// remote byte channel actually read the Pod source.
type programSourceInfo struct {
	Kind                string `json:"kind"`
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

// standardViyaBindingNames are the per-run bindings the CLI owns. Each
// preamble assigns every name (with an empty value when not applicable) so a
// reused Compute session cannot keep a stale value from an earlier run.
func standardViyaBindingNames() []string {
	return []string{
		"VIYA_PROGRAM_PATH",
		"VIYA_PROGRAM_DIR",
		"VIYA_PROGRAM_FILE",
		"VIYA_PROJECT_NAME",
		"VIYA_PROJECT_ROOT",
		"VIYA_RUN_ID",
		"VIYA_PLAN_NAME",
		"VIYA_PLAN_TASK",
		"VIYA_OUTPUT_DIR",
		"VIYA_BATCH_LOG_DIR",
		"VIYA_BATCH_LOG_PATH",
		"VIYA_BATCH_LOG_FILE",
	}
}

func programSourceKindForInput(code, file string) string {
	if strings.TrimSpace(code) != "" {
		return "inline-code"
	}
	if strings.TrimSpace(file) == "-" {
		return "stdin"
	}
	if strings.TrimSpace(file) != "" {
		return "local-file"
	}
	return "unknown"
}

// newProgramSource builds source metadata for a local file/stdin/inline program.
// rawContent is the content read from the client before any SAS preamble is
// prepended; submittedContent is the exact code uploaded or submitted.
func newProgramSource(code, file, rawContent, submittedContent string, manifest *project.Manifest, mounts project.MountSet) (programSourceInfo, error) {
	kind := programSourceKindForInput(code, file)
	info := programSourceInfo{
		Kind:                kind,
		SubmittedCodeSHA256: sha256Hex(submittedContent),
		DerivedPodStatus:    "not_applicable",
		HashSource:          "local-file",
	}
	switch kind {
	case "local-file":
		info.LocalFile = filepath.Clean(file)
		info.LocalFileSHA256 = sha256Hex(rawContent)
		// Derive a Pod path only through an explicit project storage mount.
		// Relative, unmapped, or Git-checkout paths stay unmapped; /pubdata is
		// never guessed.
		if manifest != nil {
			absolute := file
			if !filepath.IsAbs(absolute) {
				if resolved, err := filepath.Abs(absolute); err == nil {
					absolute = resolved
				}
			}
			resolution := manifest.ResolveClientPath(absolute, mounts)
			switch resolution.Status {
			case "mapped":
				info.DerivedPodStatus = "mapped"
				info.DerivedPodPath = resolution.ServerPath
				info.DerivedPodDir = path.Dir(resolution.ServerPath)
			case "conflict", "invalid":
				info.DerivedPodStatus = resolution.Status
				info.DerivedPodError = resolution.Error
				return info, fmt.Errorf("resolve program client path %s: %s", file, resolution.Error)
			default:
				info.DerivedPodStatus = "unmapped"
			}
		} else {
			info.DerivedPodStatus = "unmapped"
		}
	case "stdin", "inline-code":
		info.HashSource = "submitted-code"
	}
	return info, nil
}

func setProgramActualPodRead(info *programSourceInfo, source, pathValue string) {
	info.ActualPodReadSource = source
	info.ActualPodReadPath = pathValue
	// Reading submitted code/uploading a file does not verify the bytes that
	// the Pod later reads from a storage path or file set.
	info.PodSourceVerified = false
}

// buildSASBindingPreamble binds only macro variables. It never rewrites the
// SAS body, never emits _SASPROGRAMFILE, and never injects a client path.
func buildSASBindingPreamble(values map[string]string, resetNames []string) (string, error) {
	allNames := map[string]struct{}{}
	for name := range values {
		allNames[name] = struct{}{}
	}
	for _, name := range resetNames {
		allNames[name] = struct{}{}
	}
	names := make([]string, 0, len(allNames))
	for name := range allNames {
		names = append(names, name)
	}
	sort.Strings(names)
	var builder strings.Builder
	for _, name := range names {
		if name == "" {
			continue
		}
		for _, r := range name {
			if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_' {
				return "", fmt.Errorf("macro variable name %q is not SAS-safe; refusing to build a preamble", name)
			}
		}
		value, present := values[name]
		if !present {
			fmt.Fprintf(&builder, "%%let %s=;\n", name)
			continue
		}
		if strings.ContainsAny(value, ";\r\n") {
			return "", fmt.Errorf("macro variable %s contains a semicolon or newline; refusing to build an unsafe %%let preamble", name)
		}
		fmt.Fprintf(&builder, "%%let %s=%%nrstr(%s);\n", name, value)
	}
	return builder.String(), nil
}

// projectInputBindings returns VIYA_INPUT_<KEY> SAS-side paths for all declared
// raw references. Local paths and mounts never enter the SAS body.
func projectInputBindings(manifest *project.Manifest, mounts project.MountSet) (map[string]string, error) {
	values := map[string]string{}
	if manifest == nil {
		return values, nil
	}
	for _, raw := range manifest.Raw {
		location, err := manifest.Resolve(raw.Storage, raw.Path, mounts)
		if err != nil {
			return nil, fmt.Errorf("resolve raw input %s: %w", raw.Name, err)
		}
		values["VIYA_INPUT_"+strings.ToUpper(planOutputKey(raw.Name))] = location.ServerPath
	}
	return values, nil
}

// batchProgramBindingValues builds the SAS-side bindings shared by run and
// Batch. Program path variables come only from a verified storage reference or
// a segment-derived Pod path; they are empty for Git/stdin/unmapped programs.
func programBindingValues(manifest *project.Manifest, mounts project.MountSet, runID string, info programSourceInfo) (map[string]string, error) {
	values := map[string]string{}
	if manifest != nil {
		values["VIYA_PROJECT_NAME"] = manifest.Name
		if len(manifest.Storage) > 0 {
			values["VIYA_PROJECT_ROOT"] = manifest.Storage[0].ServerRoot
		}
		inputs, err := projectInputBindings(manifest, mounts)
		if err != nil {
			return nil, err
		}
		for key, value := range inputs {
			values[key] = value
		}
	}
	if runID != "" {
		values["VIYA_RUN_ID"] = runID
	}
	if info.DerivedPodPath != "" {
		values["VIYA_PROGRAM_PATH"] = info.DerivedPodPath
		values["VIYA_PROGRAM_DIR"] = info.DerivedPodDir
		values["VIYA_PROGRAM_FILE"] = path.Base(info.DerivedPodPath)
	} else if info.ActualPodReadSource == "storage-reference" && info.ActualPodReadPath != "" {
		values["VIYA_PROGRAM_PATH"] = info.ActualPodReadPath
		values["VIYA_PROGRAM_DIR"] = path.Dir(info.ActualPodReadPath)
		values["VIYA_PROGRAM_FILE"] = path.Base(info.ActualPodReadPath)
	}
	return values, nil
}

func programSourceRecordFields(info programSourceInfo) runSourceProgram {
	return runSourceProgram{
		Kind:                info.Kind,
		LocalFile:           info.LocalFile,
		LocalFileSHA256:     info.LocalFileSHA256,
		SubmittedCodeSHA256: info.SubmittedCodeSHA256,
		DerivedPodPath:      info.DerivedPodPath,
		DerivedPodDir:       info.DerivedPodDir,
		DerivedPodStatus:    info.DerivedPodStatus,
		DerivedPodError:     info.DerivedPodError,
		ActualPodReadSource: info.ActualPodReadSource,
		ActualPodReadPath:   info.ActualPodReadPath,
		HashSource:          info.HashSource,
		PodSourceVerified:   info.PodSourceVerified,
	}
}
