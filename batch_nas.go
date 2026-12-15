package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dingdayu/viya-cli/internal/project"
)

type batchNASOutput struct {
	Key          string
	Name         string
	Storage      string
	StorageRoot  string
	DeclaredPath string
	Path         string
	ServerPath   string
	LocalPath    string
	LocalMapped  bool
	Role         string
	Verify       string
	JobID        string
}

func projectIssueSummary(issues []project.Issue) string {
	var parts []string
	for _, issue := range issues {
		if issue.Severity == "error" {
			parts = append(parts, issue.Message)
		}
	}
	if len(parts) == 0 {
		return "validation failed"
	}
	return strings.Join(parts, "; ")
}

func parseStoragePath(value string) (string, string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", fmt.Errorf("storage path is empty")
	}
	index := strings.IndexAny(value, ":=")
	if index <= 0 || index == len(value)-1 {
		return "", "", fmt.Errorf("path %q must use storage:relativePath (for example tfl:out/table.pdf)", value)
	}
	storage := strings.TrimSpace(value[:index])
	rel := strings.TrimSpace(value[index+1:])
	if _, err := project.CleanRel(rel); err != nil {
		return "", "", err
	}
	return storage, rel, nil
}

func resolveBatchNASOutputs(manifest *project.Manifest, mounts project.MountSet, runID string, expectNAS []string, logNAS string) ([]batchNASOutput, *batchNASOutput, error) {
	if manifest == nil {
		return nil, nil, nil
	}
	var outputs []batchNASOutput
	resolveOne := func(raw, role string) (batchNASOutput, error) {
		storage, rel, err := parseStoragePath(raw)
		if err != nil {
			return batchNASOutput{}, err
		}
		cleaned, err := project.CleanRel(rel)
		if err != nil {
			return batchNASOutput{}, err
		}
		effective := cleaned
		if runID != "" {
			base := path.Base(cleaned)
			dir := path.Dir(cleaned)
			if dir == "." || dir == "" {
				effective = path.Join(runID, base)
			} else {
				effective = path.Join(dir, runID, base)
			}
		}
		location, err := manifest.Resolve(storage, effective, mounts)
		if err != nil {
			return batchNASOutput{}, err
		}
		if location.LocalError != "" {
			return batchNASOutput{}, fmt.Errorf("%s: %s", raw, location.LocalError)
		}
		return batchNASOutput{
			Key:          planOutputKey(cleaned),
			Name:         cleaned,
			Storage:      storage,
			StorageRoot:  manifestStorageRoot(*manifest, storage),
			DeclaredPath: cleaned,
			Path:         effective,
			ServerPath:   location.ServerPath,
			LocalPath:    location.LocalPath,
			LocalMapped:  location.LocalMapped,
			Role:         role,
			Verify:       "bytes",
		}, nil
	}
	seen := map[string]struct{}{}
	for _, raw := range expectNAS {
		item, err := resolveOne(raw, "deliverable")
		if err != nil {
			return nil, nil, err
		}
		key := project.ServerPathKey(item.ServerPath)
		if _, exists := seen[key]; exists {
			return nil, nil, fmt.Errorf("NAS output %q resolves to a duplicate path %s", raw, item.ServerPath)
		}
		seen[key] = struct{}{}
		outputs = append(outputs, item)
	}
	var logOutput *batchNASOutput
	if strings.TrimSpace(logNAS) != "" {
		item, err := resolveOne(logNAS, "log")
		if err != nil {
			return nil, nil, err
		}
		item.Key = "LOG"
		item.Name = "sas-log"
		logOutput = &item
	}
	return outputs, logOutput, nil
}

// validateBatchNASPathConflicts resolves Batch NAS outputs, the SAS log path,
// and protected project references (programs/macros/raw/shells) to actual SAS
// and local paths. Writers must not collide with each other or overwrite
// protected project files; local mount aliases and file/directory prefixes are
// rejected. Declared and run-ID-resolved paths are both checked.
func validateBatchNASPathConflicts(manifest *project.Manifest, mounts project.MountSet, outputs []batchNASOutput, logOutput *batchNASOutput) error {
	if manifest == nil {
		return nil
	}
	var entries []project.PathEntry
	addResolved := func(kind, owner, storage, rel string, writer bool) {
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
			LocalMapped: location.LocalMapped, Writer: writer, Protected: !writer,
		})
	}
	for _, ref := range manifest.Programs {
		addResolved("project program", ref.Name, ref.Storage, ref.Path, false)
	}
	for _, ref := range manifest.Macros {
		addResolved("project macro", ref.Name, ref.Storage, ref.Path, false)
	}
	for _, raw := range manifest.Raw {
		addResolved("project raw snapshot", raw.Name, raw.Storage, raw.Path, false)
	}
	primary := ""
	if len(manifest.Storage) > 0 {
		primary = manifest.Storage[0].Name
	}
	for _, tfl := range manifest.TFL {
		if tfl.Shell != "" {
			addResolved("project TFL shell", tfl.Number, primary, tfl.Shell, false)
		}
	}
	addOutput := func(kind string, item batchNASOutput) {
		entries = append(entries, project.PathEntry{
			Kind: kind, Owner: item.Name, Storage: item.Storage, Path: item.Path,
			ServerPath: item.ServerPath, LocalPath: item.LocalPath,
			LocalMapped: item.LocalMapped, Writer: true,
		})
		// Also check the declared template path (for example against project
		// raw/program references); the effective path is still run-ID isolated.
		if item.DeclaredPath != "" && item.DeclaredPath != item.Path {
			if location, err := manifest.Resolve(item.Storage, item.DeclaredPath, mounts); err == nil {
				entries = append(entries, project.PathEntry{
					Kind: kind + " declaration", Owner: item.Name, Storage: item.Storage,
					Path: item.DeclaredPath, ServerPath: location.ServerPath,
					LocalPath: location.LocalPath, LocalMapped: location.LocalMapped, Writer: true,
				})
			}
		}
	}
	for _, output := range outputs {
		addOutput("batch output", output)
	}
	if logOutput != nil {
		addOutput("batch SAS log", *logOutput)
	}
	conflicts := project.FindPathConflicts(entries)
	if len(conflicts) == 0 {
		return nil
	}
	messages := make([]string, 0, len(conflicts))
	for _, conflict := range conflicts {
		messages = append(messages, conflict.Message)
	}
	return fmt.Errorf("Batch NAS path conflict: %s", strings.Join(messages, "; "))
}

func buildBatchProgramPreamble(manifest *project.Manifest, mounts project.MountSet, runID string, outputs []batchNASOutput, logOutput *batchNASOutput) (string, error) {
	if manifest == nil {
		return "", nil
	}
	values := map[string]string{
		"VIYA_PROJECT_NAME": manifest.Name,
		"VIYA_RUN_ID":       runID,
	}
	for _, storage := range manifest.Storage {
		if len(manifest.Storage) > 0 {
			values["VIYA_PROJECT_ROOT"] = manifest.Storage[0].ServerRoot
			break
		}
		_ = storage
	}
	for _, raw := range manifest.Raw {
		location, err := manifest.Resolve(raw.Storage, raw.Path, mounts)
		if err != nil {
			return "", fmt.Errorf("resolve raw input %s: %w", raw.Name, err)
		}
		values["VIYA_INPUT_"+strings.ToUpper(planOutputKey(raw.Name))] = location.ServerPath
	}
	dirs := map[string]struct{}{}
	for _, output := range outputs {
		dir := posixDir(output.ServerPath)
		dirs[dir] = struct{}{}
		key := planOutputKey(output.Name)
		values["VIYA_OUTPUT_DIR_"+key] = dir
		values["VIYA_OUTPUT_PATH_"+key] = output.ServerPath
		values["VIYA_OUTPUT_FILE_"+key] = path.Base(output.ServerPath)
	}
	if len(dirs) == 1 {
		for dir := range dirs {
			values["VIYA_OUTPUT_DIR"] = dir
		}
	}
	if logOutput != nil {
		dir := posixDir(logOutput.ServerPath)
		values["VIYA_BATCH_LOG_DIR"] = dir
		values["VIYA_BATCH_LOG_PATH"] = logOutput.ServerPath
		values["VIYA_BATCH_LOG_FILE"] = path.Base(logOutput.ServerPath)
	}
	return buildPlanPreamble(values)
}

func collectBatchNASDeliverables(manifest *project.Manifest, mounts project.MountSet, outputs []batchNASOutput, jobID string) deliverableBundle {
	if len(outputs) == 0 {
		return newDeliverableBundle()
	}
	bundle := deliverableBundle{Status: deliverableIncomplete, Expected: len(outputs)}
	for _, output := range outputs {
		entry := deliverableFile{
			Name: output.DeclaredPath, Required: true, Source: "batch-nas",
			ServerPath: output.ServerPath, LocalPath: output.LocalPath, SourceJob: jobID,
		}
		if !output.LocalMapped {
			entry.Status = deliverableUnsupported
			entry.Verification = "reference-only"
			entry.Error = "storage " + output.Storage + " is not mapped on this machine; bytes cannot be verified"
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			continue
		}
		if _, err := os.Stat(output.LocalPath); err != nil {
			if os.IsNotExist(err) {
				entry.Status = deliverableMissing
				entry.Verification = "not-found"
			} else {
				entry.Status = deliverableUnreadable
				entry.Verification = "local-stat-failed"
			}
			entry.Error = err.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			continue
		}
		location := project.Location{
			Storage: output.Storage, Path: output.Path, ServerPath: output.ServerPath,
			LocalPath: output.LocalPath, LocalMapped: true, LocalExists: true,
		}
		digest, err := project.VerifyLocal(location, localRootForMount(mounts, output.Storage))
		if err != nil {
			entry.Status = deliverableUnreadable
			entry.Verification = "local-read-failed"
			entry.Error = err.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			continue
		}
		if err := validateLocalContent(output.LocalPath, output.Name, digest.Bytes); err != nil {
			entry.Status = deliverableInvalid
			entry.Verification = "local-format-invalid"
			entry.Error = err.Error()
			entry.Size = int(digest.Bytes)
			entry.SHA256 = digest.SHA256
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			continue
		}
		entry.Status = deliverableCollected
		entry.Path = output.LocalPath
		entry.Verification = "sha256-and-format"
		entry.Size = int(digest.Bytes)
		entry.SHA256 = digest.SHA256
		bundle.Files = append(bundle.Files, entry)
		bundle.Collected++
	}
	if bundle.Collected == bundle.Expected {
		bundle.Status = deliverableCollected
	}
	return bundle
}

func resolveBatchNASPath(manifest *project.Manifest, mounts project.MountSet, spec string) (batchNASOutput, error) {
	if manifest == nil {
		return batchNASOutput{}, fmt.Errorf("NAS path %q requires a project manifest", spec)
	}
	storage, rel, err := parseStoragePath(spec)
	if err != nil {
		return batchNASOutput{}, err
	}
	cleaned, err := project.CleanRel(rel)
	if err != nil {
		return batchNASOutput{}, err
	}
	location, err := manifest.Resolve(storage, cleaned, mounts)
	if err != nil {
		return batchNASOutput{}, err
	}
	if location.LocalError != "" {
		return batchNASOutput{}, fmt.Errorf("%s: %s", spec, location.LocalError)
	}
	return batchNASOutput{
		Key: planOutputKey(cleaned), Name: cleaned, Storage: storage,
		StorageRoot: manifestStorageRoot(*manifest, storage), DeclaredPath: cleaned,
		Path: cleaned, ServerPath: location.ServerPath, LocalPath: location.LocalPath,
		LocalMapped: location.LocalMapped,
	}, nil
}

func collectBatchNASLogFromOutput(output batchNASOutput, manifest *project.Manifest, mounts project.MountSet, artifactDir, jobID string) (evidencePart, *deliverableFile) {
	part := newEvidencePart(evidenceMissing)
	part.Source = "batch-nas"
	entry := &deliverableFile{
		Name: output.DeclaredPath, Required: true, Source: "batch-nas-log",
		ServerPath: output.ServerPath, LocalPath: output.LocalPath, SourceJob: jobID,
	}
	if !output.LocalMapped {
		part.Status = evidenceNotRequested
		part.Error = "storage is not mapped on this machine; the NAS SAS log cannot be read"
		entry.Status = deliverableUnsupported
		entry.Error = part.Error
		return part, entry
	}
	if strings.TrimSpace(artifactDir) == "" {
		part.Status = evidenceNotRequested
		part.Error = "no --artifact-dir was provided; the SAS log cannot be preserved"
		entry.Status = deliverableUnsupported
		entry.Error = part.Error
		return part, entry
	}
	content, err := os.ReadFile(output.LocalPath)
	if err != nil {
		if os.IsNotExist(err) {
			part.Status = evidenceMissing
			part.Error = "SAS log is not present at " + output.ServerPath
			entry.Status = deliverableMissing
		} else {
			part.Status = evidencePartial
			part.Error = err.Error()
			entry.Status = deliverableUnreadable
		}
		entry.Error = part.Error
		return part, entry
	}
	if len(content) > maxBatchDeliverableBytes {
		part.Status = evidencePartial
		part.Error = fmt.Sprintf("NAS SAS log exceeds the %d byte local limit", maxBatchDeliverableBytes)
		entry.Status = deliverableUnreadable
		entry.Error = part.Error
		return part, entry
	}
	if strings.TrimSpace(string(content)) == "" {
		part.Status = evidenceEmpty
		part.Error = "NAS SAS log is empty"
		entry.Status = deliverableInvalid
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
	if err := writeFileExclusive(target, content, 0o600); err != nil {
		part.Error = "write log.txt: " + err.Error()
		entry.Status = deliverableUnreadable
		entry.Error = part.Error
		return part, entry
	}
	relative, _ := filepath.Rel(artifactDir, target)
	entry.Status = deliverableCollected
	entry.Path = filepath.ToSlash(relative)
	entry.Size = len(content)
	entry.SHA256 = sha256HexBytes(content)
	entry.Verification = "sha256-from-nas"
	part.Status = evidenceComplete
	part.Bytes = len(content)
	part.SHA256 = entry.SHA256
	return part, entry
}

func collectBatchNASLog(manifest *project.Manifest, mounts project.MountSet, artifactDir, spec, jobID string) (evidencePart, *deliverableFile) {
	output, err := resolveBatchNASPath(manifest, mounts, spec)
	if err != nil {
		part := newEvidencePart(evidenceMissing)
		part.Source = "batch-nas"
		part.Error = err.Error()
		entry := &deliverableFile{Name: spec, Required: true, Status: deliverableUnreadable, Source: "batch-nas-log", Error: err.Error(), SourceJob: jobID}
		return part, entry
	}
	return collectBatchNASLogFromOutput(output, manifest, mounts, artifactDir, jobID)
}

func mergeDeliverableBundles(first, second deliverableBundle) deliverableBundle {
	if first.Expected == 0 {
		return second
	}
	if second.Expected == 0 {
		return first
	}
	merged := deliverableBundle{
		Status:    deliverableIncomplete,
		Expected:  first.Expected + second.Expected,
		Collected: first.Collected + second.Collected,
		Missing:   first.Missing + second.Missing,
		Files:     append(append([]deliverableFile(nil), first.Files...), second.Files...),
	}
	if merged.Collected == merged.Expected {
		merged.Status = deliverableCollected
	}
	return merged
}

func batchRecordOutputs(bundle deliverableBundle) []runRecordOutput {
	var outputs []runRecordOutput
	for _, file := range bundle.Files {
		outputs = append(outputs, runRecordOutput{
			Name: file.Name, Path: file.Path, ServerPath: file.ServerPath, LocalPath: file.LocalPath,
			Status: file.Status, Source: file.Source, Verification: file.Verification,
			Bytes: int64(file.Size), SHA256: file.SHA256, Error: file.Error,
		})
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Name < outputs[j].Name })
	return outputs
}

func batchRecordNASOutputs(outputs []batchNASOutput) []runRecordOutput {
	var records []runRecordOutput
	for _, output := range outputs {
		records = append(records, runRecordOutput{
			Name: output.Name, Storage: output.Storage, StorageRoot: output.StorageRoot,
			DeclaredPath: output.DeclaredPath, Path: output.Path, ServerPath: output.ServerPath,
			LocalPath: output.LocalPath, LocalMapped: output.LocalMapped, Role: output.Role,
			Verify: output.Verify, Source: "batch-nas", Verification: "declared",
		})
	}
	return records
}
