package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dingdayu/go-viya"
	"github.com/dingdayu/viya-cli/internal/project"
)

// batchLogDiscovery records how the independent SAS log was selected from
// server metadata, found in the Batch file set, mapped from a Pod path, or left
// as an explicit reference. It never treats a reference as verified bytes.
type batchLogDiscovery struct {
	Status       string   `json:"status,omitempty"` // selected, reference_only, missing, ambiguous, invalid, not_requested
	Source       string   `json:"source,omitempty"`
	Path         string   `json:"path,omitempty"`
	Candidates   []string `json:"candidates,omitempty"`
	Channel      string   `json:"channel,omitempty"` // batch-file-set, mapped-local, reference-only
	ByteVerified bool     `json:"byteVerified,omitempty"`
	Error        string   `json:"error,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

func isPodAbsolutePath(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), "/")
}

func sameBatchLogReference(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return a == b
	}
	if a == b {
		return true
	}
	if isPodAbsolutePath(a) != isPodAbsolutePath(b) {
		absolute, bare := a, b
		if !isPodAbsolutePath(a) {
			absolute, bare = b, a
		}
		if !strings.ContainsAny(bare, `/\`) && path.Base(absolute) == bare {
			return true
		}
	}
	if isPodAbsolutePath(a) && isPodAbsolutePath(b) {
		return path.Clean(a) == path.Clean(b)
	}
	return false
}

func listBatchFileSetFiles(ctx context.Context, client *viya.Client, fileSetID string) ([]viya.BatchFile, error) {
	var all []viya.BatchFile
	start := 0
	for page := 0; page < 20; page++ {
		resp, err := client.GetBatchFiles(ctx, fileSetID, viya.ListOptions{Start: start, Limit: 1000})
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Items...)
		if len(resp.Items) == 0 {
			break
		}
		start += len(resp.Items)
		if resp.Count > 0 && len(all) >= resp.Count {
			break
		}
		if resp.Count == 0 && len(resp.Items) < 1000 {
			break
		}
	}
	return all, nil
}

func batchLogFileCandidates(files []viya.BatchFile, programName string) []string {
	var names []string
	for _, file := range files {
		name := strings.TrimSpace(file.Name)
		if name == "" {
			continue
		}
		if strings.EqualFold(path.Ext(name), ".log") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) <= 1 || strings.TrimSpace(programName) == "" {
		return names
	}
	base := strings.TrimSuffix(programName, path.Ext(programName)) + ".log"
	var exact []string
	for _, name := range names {
		if name == base || path.Base(name) == base {
			exact = append(exact, name)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return names
}

// discoverBatchLog selects the independent SAS log from the verified job
// record or Batch file-set metadata. When --rem-log-path is given, that native
// v2 path is authoritative: an absolute Pod path stays a Pod path (collected
// only with a mapped/verified channel), while a bare filename is resolved
// relative to the remote output directory and is not promised to appear in the
// file set.
func discoverBatchLog(ctx context.Context, client *viya.Client, fileSetID string, jobInfo viya.BatchJob, programName, remLogPath, outputDir string) batchLogDiscovery {
	remLogPath = strings.TrimSpace(remLogPath)
	jobLog := strings.TrimSpace(jobInfo.LogFile)
	outputDir = strings.TrimSpace(outputDir)
	plan := batchLogDiscovery{Status: "not_requested"}

	if remLogPath != "" && jobLog != "" && !sameBatchLogReference(remLogPath, jobLog) {
		plan.Status = "ambiguous"
		plan.Source = "conflict"
		plan.Candidates = []string{remLogPath, jobLog}
		plan.Error = fmt.Sprintf("job record reports logFile %q but --rem-log-path requested %q; refusing to guess which independent SAS log to collect", jobLog, remLogPath)
		return plan
	}

	if remLogPath != "" {
		if isPodAbsolutePath(remLogPath) {
			target := remLogPath
			if jobLog != "" && isPodAbsolutePath(jobLog) {
				target = jobLog
				plan.Source = "job-logFile"
			} else {
				plan.Source = "rem-log-path"
			}
			plan.Status = "selected"
			plan.Path = target
			return plan
		}
		// Bare filename: look for the same file in the verified file set first.
		if jobLog != "" && isPodAbsolutePath(jobLog) {
			plan.Status = "selected"
			plan.Source = "job-logFile"
			plan.Path = jobLog
			return plan
		}
		files, err := listBatchFileSetFiles(ctx, client, fileSetID)
		if err != nil {
			plan.Warnings = append(plan.Warnings, "could not list Batch file set files: "+err.Error())
		}
		var candidates []string
		for _, file := range files {
			name := strings.TrimSpace(file.Name)
			if name == remLogPath || (jobLog != "" && name == jobLog) || path.Base(name) == remLogPath {
				candidates = append(candidates, name)
			}
		}
		sort.Strings(candidates)
		switch len(candidates) {
		case 1:
			plan.Status = "selected"
			plan.Source = "file-set"
			plan.Path = candidates[0]
			return plan
		case 0:
		default:
			plan.Status = "ambiguous"
			plan.Source = "file-set"
			plan.Candidates = candidates
			plan.Error = fmt.Sprintf("multiple Batch file-set files match --rem-log-path %q: %s", remLogPath, strings.Join(candidates, ", "))
			return plan
		}
		if jobLog != "" && !isPodAbsolutePath(jobLog) {
			plan.Status = "selected"
			plan.Source = "job-logFile"
			plan.Path = jobLog
			return plan
		}
		if isPodAbsolutePath(outputDir) {
			plan.Status = "selected"
			plan.Source = "rem-log-path-output-dir"
			plan.Path = path.Join(outputDir, remLogPath)
			return plan
		}
		plan.Status = "reference_only"
		plan.Source = "rem-log-path"
		plan.Path = remLogPath
		plan.Channel = "reference-only"
		plan.Error = fmt.Sprintf("bare --rem-log-path %q is relative to the remote Batch output directory and no remote output directory or file-set entry was available to map a byte collection channel", remLogPath)
		return plan
	}

	// Default behavior: use the job record's logFile metadata when present,
	// otherwise discover one unambiguous .log member in the file set.
	if jobLog != "" {
		plan.Status = "selected"
		plan.Source = "job-logFile"
		plan.Path = jobLog
		return plan
	}
	files, err := listBatchFileSetFiles(ctx, client, fileSetID)
	if err != nil {
		plan.Status = "missing"
		plan.Source = "file-set"
		plan.Error = fmt.Sprintf("the Batch job record has no logFile and the file set could not be listed to discover the SAS log: %v", err)
		return plan
	}
	candidates := batchLogFileCandidates(files, programName)
	switch len(candidates) {
	case 1:
		plan.Status = "selected"
		plan.Source = "file-set"
		plan.Path = candidates[0]
		return plan
	case 0:
		plan.Status = "missing"
		plan.Source = "file-set"
		plan.Error = "the Batch job record has no logFile and no independent .log file was found in the Batch file set; pass --rem-log-path only if the program writes one at that native path"
		return plan
	default:
		plan.Status = "ambiguous"
		plan.Source = "file-set"
		plan.Candidates = candidates
		plan.Error = fmt.Sprintf("multiple independent .log files were found in the Batch file set: %s; pass batch collect --log-file <name> to select one", strings.Join(candidates, ", "))
		return plan
	}
}

func collectDiscoveredBatchLog(ctx context.Context, client *viya.Client, fileSetID, jobID string, plan batchLogDiscovery, manifest *project.Manifest, mounts project.MountSet, artifactDir string) (evidencePart, *deliverableFile, batchLogDiscovery) {
	discovery := plan
	switch plan.Status {
	case "selected":
		if !isPodAbsolutePath(plan.Path) {
			part, entry := collectBatchLog(ctx, client, fileSetID, jobID, plan.Path, artifactDir)
			discovery.Channel = "batch-file-set"
			discovery.ByteVerified = part.Status == evidenceComplete
			if part.Error != "" {
				discovery.Error = part.Error
			}
			return part, entry, discovery
		}
		part, entry := collectMappedPodLog(plan.Path, manifest, mounts, artifactDir, jobID)
		if part.Status == evidenceReference {
			discovery.Status = "reference_only"
			discovery.Channel = "reference-only"
			discovery.ByteVerified = false
			discovery.Error = part.Error
			return part, entry, discovery
		}
		discovery.Channel = "mapped-local"
		discovery.ByteVerified = part.Status == evidenceComplete
		if part.Error != "" {
			discovery.Error = part.Error
		}
		return part, entry, discovery
	case "reference_only":
		part := newEvidencePart(evidenceReference)
		part.Source = "batch-pod-reference"
		part.Error = plan.Error
		entry := &deliverableFile{
			Name: firstNonEmpty(plan.Path, "sas-log"), Required: true, Status: deliverableReference,
			Source: "batch-pod-reference", ServerPath: plan.Path, SourceJob: jobID,
			Verification: "reference-only", Error: plan.Error,
		}
		discovery.Channel = "reference-only"
		discovery.ByteVerified = false
		return part, entry, discovery
	case "ambiguous":
		part := newEvidencePart(evidenceAmbiguous)
		part.Source = "batch-log-discovery"
		part.Error = plan.Error
		entry := &deliverableFile{
			Name: "sas-log", Required: true, Status: deliverableUnreadable,
			Source: "batch-log-discovery", SourceJob: jobID, Verification: "ambiguous", Error: plan.Error,
		}
		return part, entry, discovery
	case "missing":
		part := newEvidencePart(evidenceMissing)
		part.Source = "batch-log-discovery"
		part.Error = plan.Error
		entry := &deliverableFile{
			Name: "sas-log", Required: true, Status: deliverableMissing,
			Source: "batch-log-discovery", SourceJob: jobID, Verification: "not-found", Error: plan.Error,
		}
		return part, entry, discovery
	default:
		part := newEvidencePart(evidenceMissing)
		part.Source = "batch-log-discovery"
		part.Error = firstNonEmpty(plan.Error, "no independent SAS log was selected")
		entry := &deliverableFile{
			Name: "sas-log", Required: true, Status: deliverableMissing,
			Source: "batch-log-discovery", SourceJob: jobID, Verification: "not-found", Error: part.Error,
		}
		return part, entry, discovery
	}
}

// collectMappedPodLog collects an absolute Pod log path only through a mapped
// project storage and verified local bytes. Without such a channel it records
// an explicit reference instead of pretending the bytes were collected.
func collectMappedPodLog(podPath string, manifest *project.Manifest, mounts project.MountSet, artifactDir, jobID string) (evidencePart, *deliverableFile) {
	entry := &deliverableFile{
		Name: podPath, Required: true, Source: "batch-pod-log", ServerPath: podPath, SourceJob: jobID,
	}
	referenceOnly := func(reason string) (evidencePart, *deliverableFile) {
		part := newEvidencePart(evidenceReference)
		part.Source = "batch-pod-reference"
		part.Error = reason
		entry.Status = deliverableReference
		entry.Verification = "reference-only"
		entry.Error = reason
		return part, entry
	}
	if manifest == nil {
		return referenceOnly("Pod log path " + podPath + " has no mapped/verified collection channel because no project manifest was provided; recorded as a reference only")
	}
	resolution := manifest.ResolvePodPath(podPath, mounts)
	if resolution.Status != "mapped" || !resolution.Mapped {
		reason := "Pod log path " + podPath + " has no mapped/verified collection channel"
		if resolution.Error != "" {
			reason += ": " + resolution.Error
		} else {
			reason += "; the matching project storage is not mapped on this machine"
		}
		return referenceOnly(reason + "; recorded as a reference only")
	}
	if strings.TrimSpace(artifactDir) == "" {
		part := newEvidencePart(evidenceNotRequested)
		part.Source = "batch-pod-log"
		part.Error = "no --artifact-dir was provided; the mapped Pod SAS log cannot be preserved"
		entry.Status = deliverableUnsupported
		entry.Verification = "mapped-local-no-artifact-dir"
		entry.Error = part.Error
		return part, entry
	}
	location, err := manifest.Resolve(resolution.Storage, resolution.RelativePath, mounts)
	if err != nil || location.LocalError != "" {
		reason := location.LocalError
		if err != nil {
			reason = err.Error()
		}
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = reason
		entry.Status = deliverableUnreadable
		entry.Verification = "mapped-local-unresolved"
		entry.Error = part.Error
		return part, entry
	}
	if !location.LocalMapped || location.LocalPath == "" {
		return referenceOnly("Pod log path " + podPath + " resolved to storage " + resolution.Storage + " but no local mount path is available; recorded as a reference only")
	}
	entry.Path = resolution.RelativePath
	entry.ServerPath = location.ServerPath
	entry.LocalPath = location.LocalPath
	entry.Source = "batch-pod-mapped"
	root, _ := mounts.Lookup(resolution.Storage)
	if location.LocalMapped {
		if _, statErr := os.Stat(location.LocalPath); statErr != nil {
			if os.IsNotExist(statErr) {
				part := newEvidencePart(evidenceMissing)
				part.Source = "batch-pod-log"
				part.Error = "Pod SAS log is not present at " + podPath
				entry.Status = deliverableMissing
				entry.Verification = "not-found"
				entry.Error = part.Error
				return part, entry
			}
			part := newEvidencePart(evidencePartial)
			part.Source = "batch-pod-log"
			part.Error = statErr.Error()
			entry.Status = deliverableUnreadable
			entry.Verification = "local-stat-failed"
			entry.Error = part.Error
			return part, entry
		}
	}
	digest, err := project.VerifyLocal(location, root)
	if err != nil {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = err.Error()
		entry.Status = deliverableUnreadable
		entry.Verification = "local-read-failed"
		entry.Error = part.Error
		return part, entry
	}
	if digest.Bytes > maxBatchDeliverableBytes {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = fmt.Sprintf("mapped Pod SAS log exceeds the %d byte local limit", maxBatchDeliverableBytes)
		entry.Status = deliverableUnreadable
		entry.Verification = "local-read-failed"
		entry.Error = part.Error
		return part, entry
	}
	content, err := os.ReadFile(location.LocalPath)
	if err != nil {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = err.Error()
		entry.Status = deliverableUnreadable
		entry.Verification = "local-read-failed"
		entry.Error = part.Error
		return part, entry
	}
	if int64(len(content)) != digest.Bytes {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = "mapped Pod SAS log changed while it was being read"
		entry.Status = deliverableUnreadable
		entry.Verification = "local-read-failed"
		entry.Error = part.Error
		return part, entry
	}
	lower := strings.ToLower(string(bytes.TrimSpace(content)))
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = "mapped Pod SAS log is an HTML page, not a SAS log"
		entry.Status = deliverableInvalid
		entry.Verification = "local-format-invalid"
		entry.Error = part.Error
		return part, entry
	}
	if len(bytes.TrimSpace(content)) == 0 {
		part := newEvidencePart(evidenceEmpty)
		part.Source = "batch-pod-log"
		part.Error = "mapped Pod SAS log is empty"
		entry.Status = deliverableInvalid
		entry.Verification = "local-format-invalid"
		entry.Error = part.Error
		return part, entry
	}
	target, err := resolveWithinRoot(artifactDir, "log.txt")
	if err != nil {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
		part.Error = err.Error()
		entry.Status = deliverableUnreadable
		entry.Error = err.Error()
		return part, entry
	}
	if err := writeFileExclusive(target, content, 0o600); err != nil {
		part := newEvidencePart(evidencePartial)
		part.Source = "batch-pod-log"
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
	entry.Verification = "sha256-and-format"
	part := newEvidencePart(evidenceComplete)
	part.Source = "batch-pod-mapped"
	part.Bytes = len(content)
	part.SHA256 = entry.SHA256
	return part, entry
}
