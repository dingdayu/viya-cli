// Package project models the machine-independent part of a clinical SAS
// project: which SAS programs, TFL shells, raw-data references, and expected
// outputs exist, and where they live inside a shared storage namespace.
//
// The manifest never contains machine configuration, credentials, or study
// data. A client machine maps a logical storage name to a local SMB/NFS mount
// separately (CLI flags or environment). When no mapping exists the project
// path stays a server path; /pubdata is never probed as a local path.
package project

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	Kind    = "clinical-project"
	Version = 1
)

// Manifest is a versioned project descriptor. Field names are stable; new
// fields may be added in a compatible release.
type Manifest struct {
	Kind     string    `json:"kind" yaml:"kind"`
	Version  int       `json:"version" yaml:"version"`
	Name     string    `json:"name" yaml:"name"`
	Study    Study     `json:"study,omitempty" yaml:"study,omitempty"`
	Storage  []Storage `json:"storage" yaml:"storage"`
	TFL      []TFL     `json:"tfl,omitempty" yaml:"tfl,omitempty"`
	Programs []Ref     `json:"programs,omitempty" yaml:"programs,omitempty"`
	Macros   []Ref     `json:"macros,omitempty" yaml:"macros,omitempty"`
	Raw      []Raw     `json:"raw,omitempty" yaml:"raw,omitempty"`
	Runs     Runs      `json:"runs,omitempty" yaml:"runs,omitempty"`
	Outputs  []Output  `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	Review   Review    `json:"review,omitempty" yaml:"review,omitempty"`

	Path    string `json:"-" yaml:"-"`
	Content []byte `json:"-" yaml:"-"`
}

// Study records the controlled documents a deliverable is tied to. It holds
// references and versions, not document bodies.
type Study struct {
	Protocol   string `json:"protocol,omitempty" yaml:"protocol,omitempty"`
	SAP        SAP    `json:"sap,omitempty" yaml:"sap,omitempty"`
	TFLVersion string `json:"tflVersion,omitempty" yaml:"tflVersion,omitempty"`
}

type SAP struct {
	Document string   `json:"document,omitempty" yaml:"document,omitempty"`
	Version  string   `json:"version,omitempty" yaml:"version,omitempty"`
	Sections []string `json:"sections,omitempty" yaml:"sections,omitempty"`
}

// Storage is a named server-side root. ServerRoot is always a POSIX path as
// seen by SAS Compute or Batch, never a client path.
type Storage struct {
	Name        string `json:"name" yaml:"name"`
	ServerRoot  string `json:"serverRoot" yaml:"serverRoot"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// TFL links one table/figure/listing number to its shell and program.
type TFL struct {
	Number  string `json:"number" yaml:"number"`
	Title   string `json:"title,omitempty" yaml:"title,omitempty"`
	Shell   string `json:"shell,omitempty" yaml:"shell,omitempty"`
	Program string `json:"program,omitempty" yaml:"program,omitempty"`
}

type Ref struct {
	Name    string `json:"name" yaml:"name"`
	Storage string `json:"storage" yaml:"storage"`
	Path    string `json:"path" yaml:"path"`
}

// Raw is a snapshot reference. It never embeds rows or study data.
type Raw struct {
	Name     string `json:"name" yaml:"name"`
	Storage  string `json:"storage" yaml:"storage"`
	Path     string `json:"path" yaml:"path"`
	Snapshot string `json:"snapshot,omitempty" yaml:"snapshot,omitempty"`
	Format   string `json:"format,omitempty" yaml:"format,omitempty"`
}

type Output struct {
	Name    string `json:"name" yaml:"name"`
	Storage string `json:"storage" yaml:"storage"`
	Path    string `json:"path" yaml:"path"`
	Format  string `json:"format,omitempty" yaml:"format,omitempty"`
}

type Runs struct {
	Compute RunConfig `json:"compute,omitempty" yaml:"compute,omitempty"`
	Batch   RunConfig `json:"batch,omitempty" yaml:"batch,omitempty"`
}

type RunConfig struct {
	ContextName string `json:"contextName,omitempty" yaml:"contextName,omitempty"`
	ContextID   string `json:"contextId,omitempty" yaml:"contextId,omitempty"`
	QC          string `json:"qc,omitempty" yaml:"qc,omitempty"`
	Session     string `json:"session,omitempty" yaml:"session,omitempty"`
	FileSet     string `json:"fileSet,omitempty" yaml:"fileSet,omitempty"`
}

type Review struct {
	Required          bool   `json:"required,omitempty" yaml:"required,omitempty"`
	Independent       bool   `json:"independent,omitempty" yaml:"independent,omitempty"`
	DenominatorSource string `json:"denominatorSource,omitempty" yaml:"denominatorSource,omitempty"`
}

// Issue is one manifest problem. Severity is "error" or "warning".
type Issue struct {
	Severity string `json:"severity"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
}

// Load parses a YAML or JSON manifest. Unknown fields are rejected so machine
// configuration, credentials, or accidental study data cannot hide in the
// project file.
func Load(file string) (Manifest, []Issue, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("read project manifest %s: %w", file, err)
	}
	return Parse(file, content)
}

func Parse(file string, content []byte) (Manifest, []Issue, error) {
	var manifest Manifest
	decoder := yaml.NewDecoder(strings.NewReader(string(content)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, nil, fmt.Errorf("parse project manifest %s: %w", file, err)
	}
	manifest.Path = file
	manifest.Content = append([]byte(nil), content...)
	return manifest, Validate(manifest), nil
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Validate checks the machine-independent invariants. It does not touch the
// filesystem except for nothing; local mappings are a separate concern.
func Validate(manifest Manifest) []Issue {
	var issues []Issue
	add := func(severity, field, format string, args ...any) {
		issues = append(issues, Issue{Severity: severity, Field: field, Message: fmt.Sprintf(format, args...)})
	}

	if manifest.Kind != Kind {
		add("error", "kind", "kind must be %q", Kind)
	}
	if manifest.Version != Version {
		add("error", "version", "unsupported project version %d; this CLI supports version %d", manifest.Version, Version)
	}
	if strings.TrimSpace(manifest.Name) == "" {
		add("error", "name", "name is required")
	}

	storages := map[string]Storage{}
	for index, storage := range manifest.Storage {
		field := fmt.Sprintf("storage[%d]", index)
		if storage.Name == "" {
			add("error", field+".name", "storage name is required")
			continue
		}
		if !namePattern.MatchString(storage.Name) {
			add("error", field+".name", "storage name %q must match %s", storage.Name, namePattern)
		}
		if _, exists := storages[storage.Name]; exists {
			add("error", field+".name", "duplicate storage name %q", storage.Name)
		}
		storages[storage.Name] = storage
		root := strings.TrimSpace(storage.ServerRoot)
		switch {
		case root == "":
			add("error", field+".serverRoot", "serverRoot is required")
		case strings.Contains(root, `\`):
			add("error", field+".serverRoot", "serverRoot %q must use forward slashes", root)
		case !strings.HasPrefix(root, "/"):
			add("error", field+".serverRoot", "serverRoot %q must be an absolute POSIX path as seen by SAS Compute or Batch", root)
		case path.Clean(root) != root:
			add("error", field+".serverRoot", "serverRoot %q must be a clean absolute path", root)
		}
	}

	checkRef := func(field, storage, rel string) {
		if storage == "" {
			add("error", field+".storage", "storage is required")
		} else if _, ok := storages[storage]; !ok {
			add("error", field+".storage", "unknown storage %q", storage)
		}
		if _, err := CleanRel(rel); err != nil {
			add("error", field+".path", "%v", err)
		}
	}

	programs := map[string]struct{}{}
	for index, ref := range manifest.Programs {
		field := fmt.Sprintf("programs[%d]", index)
		if ref.Name == "" {
			add("error", field+".name", "program name is required")
		} else if _, exists := programs[ref.Name]; exists {
			add("error", field+".name", "duplicate program name %q", ref.Name)
		}
		programs[ref.Name] = struct{}{}
		checkRef(field, ref.Storage, ref.Path)
	}
	macros := map[string]struct{}{}
	for index, ref := range manifest.Macros {
		field := fmt.Sprintf("macros[%d]", index)
		if ref.Name == "" {
			add("error", field+".name", "macro name is required")
		} else if _, exists := macros[ref.Name]; exists {
			add("error", field+".name", "duplicate macro name %q", ref.Name)
		}
		macros[ref.Name] = struct{}{}
		checkRef(field, ref.Storage, ref.Path)
	}
	rawNames := map[string]struct{}{}
	for index, raw := range manifest.Raw {
		field := fmt.Sprintf("raw[%d]", index)
		if raw.Name == "" {
			add("error", field+".name", "raw snapshot name is required")
		} else if _, exists := rawNames[raw.Name]; exists {
			add("error", field+".name", "duplicate raw snapshot name %q", raw.Name)
		}
		rawNames[raw.Name] = struct{}{}
		checkRef(field, raw.Storage, raw.Path)
	}
	tflNumbers := map[string]struct{}{}
	for index, tfl := range manifest.TFL {
		field := fmt.Sprintf("tfl[%d]", index)
		if strings.TrimSpace(tfl.Number) == "" {
			add("error", field+".number", "TFL number is required")
		} else if _, exists := tflNumbers[tfl.Number]; exists {
			add("error", field+".number", "duplicate TFL number %q", tfl.Number)
		}
		tflNumbers[tfl.Number] = struct{}{}
		if tfl.Program == "" && tfl.Shell == "" {
			add("warning", field, "TFL %s has neither a shell nor a program reference", tfl.Number)
		}
		if tfl.Program != "" {
			if _, ok := programs[tfl.Program]; !ok {
				add("error", field+".program", "unknown program %q", tfl.Program)
			}
		}
		if tfl.Shell != "" {
			if _, err := CleanRel(tfl.Shell); err != nil {
				add("error", field+".shell", "%v", err)
			}
		}
	}
	for _, entry := range []struct {
		field     string
		runConfig RunConfig
	}{
		{"runs.compute", manifest.Runs.Compute},
		{"runs.batch", manifest.Runs.Batch},
	} {
		switch strings.ToLower(strings.TrimSpace(entry.runConfig.QC)) {
		case "", "off", "errors", "warnings", "strict":
		default:
			add("error", entry.field+".qc", "unsupported qc policy %q; use off, errors, warnings, or strict", entry.runConfig.QC)
		}
	}
	outputs := map[string]string{}
	outputNames := map[string]struct{}{}
	for index, output := range manifest.Outputs {
		field := fmt.Sprintf("outputs[%d]", index)
		if output.Name == "" {
			add("error", field+".name", "output name is required")
		} else if _, exists := outputNames[output.Name]; exists {
			add("error", field+".name", "duplicate output name %q", output.Name)
		}
		outputNames[output.Name] = struct{}{}
		checkRef(field, output.Storage, output.Path)
		if cleaned, err := CleanRel(output.Path); err == nil && output.Storage != "" {
			// Paths are the SAS server view; case variants collide on Windows
			// SMB mounts and case-insensitive server filesystems.
			key := strings.ToLower(output.Storage) + "\x00" + strings.ToLower(cleaned)
			if other, exists := outputs[key]; exists {
				add("error", field+".path", "output %s conflicts with output %s", output.Path, other)
			}
			outputs[key] = output.Name
		}
	}

	// Resolve paths to the actual SAS-side location so nested storage roots and
	// case/separator aliases cannot hide two outputs targeting the same file or
	// an output overwriting a declared program, macro, raw snapshot, or shell.
	if !HasErrors(issues) {
		mounts := NewMountSet(nil)
		var entries []PathEntry
		addEntry := func(kind, owner, storage, rel string, writer, protected bool) {
			if storage == "" || rel == "" {
				return
			}
			location, err := manifest.Resolve(storage, rel, mounts)
			if err != nil {
				return
			}
			entries = append(entries, PathEntry{Owner: owner, Kind: kind, Storage: storage, Path: rel, ServerPath: location.ServerPath, Writer: writer, Protected: protected})
		}
		for _, ref := range manifest.Programs {
			addEntry("program", ref.Name, ref.Storage, ref.Path, false, true)
		}
		for _, ref := range manifest.Macros {
			addEntry("macro", ref.Name, ref.Storage, ref.Path, false, true)
		}
		for _, raw := range manifest.Raw {
			addEntry("raw", raw.Name, raw.Storage, raw.Path, false, true)
		}
		primaryStorage := ""
		if len(manifest.Storage) > 0 {
			primaryStorage = manifest.Storage[0].Name
		}
		for _, tfl := range manifest.TFL {
			if tfl.Shell != "" {
				addEntry("shell", tfl.Number, primaryStorage, tfl.Shell, false, true)
			}
		}
		for _, output := range manifest.Outputs {
			addEntry("output", output.Name, output.Storage, output.Path, true, false)
		}
		for _, conflict := range FindPathConflicts(entries) {
			if conflict.Kind == "duplicate-writer" || conflict.Kind == "overwrite" || conflict.Kind == "prefix" {
				add("error", "paths", "%s", conflict.Message)
			}
		}
	}

	return issues
}

// HasErrors reports whether any issue blocks use of the manifest.
func HasErrors(issues []Issue) bool {
	for _, issue := range issues {
		if issue.Severity == "error" {
			return true
		}
	}
	return false
}

// CleanRel validates a machine-independent relative path and returns it in
// slash form. Absolute paths, drive letters, UNC prefixes, empty segments,
// and escaping .. segments are rejected.
func CleanRel(value string) (string, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return "", fmt.Errorf("path is empty")
	}
	if strings.Contains(raw, "\x00") {
		return "", fmt.Errorf("path contains a NUL byte")
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(normalized, "//") {
		return "", fmt.Errorf("path %q is a UNC-style path; project paths are storage-relative", value)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("path %q contains a Windows drive letter; project paths are storage-relative", value)
	}
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("path %q must be relative to a project storage root, not absolute", value)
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

// Mount maps one logical storage name to this machine's local root. Mounts are
// machine configuration and are never written to the project manifest.
type Mount struct {
	Storage   string `json:"storage"`
	LocalRoot string `json:"localRoot"`
}

// MountSet is a parsed set of machine mounts.
type MountSet struct {
	mounts     map[string]Mount
	conflicted map[string]struct{}
	issues     []Issue
}

func NewMountSet(mounts []Mount) MountSet {
	set := MountSet{mounts: map[string]Mount{}, conflicted: map[string]struct{}{}}
	for _, mount := range mounts {
		name := strings.TrimSpace(mount.Storage)
		root := strings.TrimSpace(mount.LocalRoot)
		if name == "" || root == "" {
			set.issues = append(set.issues, Issue{Severity: "warning", Field: "mount", Message: "ignoring mount with an empty storage name or local root"})
			continue
		}
		cleanedRoot, rootErr := cleanClientPathString(root)
		if rootErr != nil {
			set.issues = append(set.issues, Issue{Severity: "error", Field: "mount." + name, Message: fmt.Sprintf("local root %q must be an absolute path", root)})
			continue
		}
		if existing, exists := set.mounts[name]; exists && !sameLocalPath(existing.LocalRoot, cleanedRoot) {
			set.issues = append(set.issues, Issue{Severity: "error", Field: "mount." + name, Message: fmt.Sprintf("storage %q is mapped to both %s and %s", name, existing.LocalRoot, root)})
			delete(set.mounts, name)
			set.conflicted[name] = struct{}{}
			continue
		}
		if _, conflicted := set.conflicted[name]; conflicted {
			continue
		}
		set.mounts[name] = Mount{Storage: name, LocalRoot: cleanedRoot}
	}
	return set
}

func (s MountSet) Issues() []Issue { return append([]Issue(nil), s.issues...) }

func (s MountSet) Lookup(storage string) (string, bool) {
	if s.mounts == nil {
		return "", false
	}
	mount, ok := s.mounts[storage]
	return mount.LocalRoot, ok
}

func sameLocalPath(a, b string) bool {
	if clientPathsEqual(a, b) {
		return true
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// Location is the resolved form of one project path for one machine.
type Location struct {
	Storage     string `json:"storage"`
	Path        string `json:"path"`
	ServerPath  string `json:"serverPath"`
	LocalPath   string `json:"localPath,omitempty"`
	LocalMapped bool   `json:"localMapped"`
	LocalExists bool   `json:"localExists,omitempty"`
	LocalError  string `json:"localError,omitempty"`
}

// Resolve maps a storage-relative path to the SAS server path and, when the
// caller supplied a mount, to this machine's path. It never guesses a local
// location from the server path.
func (m Manifest) Resolve(storageName, rel string, mounts MountSet) (Location, error) {
	storages := map[string]Storage{}
	for _, storage := range m.Storage {
		storages[storage.Name] = storage
	}
	storage, ok := storages[storageName]
	if !ok {
		return Location{}, fmt.Errorf("unknown storage %q", storageName)
	}
	cleaned, err := CleanRel(rel)
	if err != nil {
		return Location{}, err
	}
	serverPath := path.Join(storage.ServerRoot, cleaned)
	if !strings.HasPrefix(serverPath, storage.ServerRoot+"/") {
		return Location{}, fmt.Errorf("path %q escapes storage root %s", rel, storage.ServerRoot)
	}
	location := Location{Storage: storageName, Path: cleaned, ServerPath: serverPath}
	root, mapped := mounts.Lookup(storageName)
	if !mapped {
		return location, nil
	}
	local, err := localPathWithin(root, cleaned)
	if err != nil {
		location.LocalError = err.Error()
		return location, nil
	}
	location.LocalMapped = true
	location.LocalPath = local
	if info, statErr := os.Lstat(local); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if err := verifySymlinkWithin(root, local); err != nil {
				location.LocalError = err.Error()
				return location, nil
			}
		}
		location.LocalExists = true
	} else if !os.IsNotExist(statErr) {
		location.LocalError = statErr.Error()
	}
	return location, nil
}

// ResolveServerPath maps an already-resolved SAS server path back through its
// logical storage root and, when the caller supplied a mount, to this machine's
// path. Recovery uses it with the recorded server path and a possibly changed
// local NAS mapping so a new client can read the original run's files without
// changing the SAS-side location or resubmitting work.
func (m Manifest) ResolveServerPath(storageName, serverPath string, mounts MountSet) (Location, error) {
	var storage *Storage
	for index := range m.Storage {
		if m.Storage[index].Name == storageName {
			storage = &m.Storage[index]
			break
		}
	}
	if storage == nil {
		return Location{}, fmt.Errorf("unknown storage %q", storageName)
	}
	cleanedServer := path.Clean(strings.ReplaceAll(strings.TrimSpace(serverPath), `\`, "/"))
	root := path.Clean(storage.ServerRoot)
	if cleanedServer != root && !strings.HasPrefix(cleanedServer, root+"/") {
		return Location{}, fmt.Errorf("server path %q is outside storage %q root %s", serverPath, storageName, root)
	}
	rel := strings.TrimPrefix(cleanedServer, root)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return Location{}, fmt.Errorf("server path %q names the storage root, not a file", serverPath)
	}
	return m.Resolve(storageName, rel, mounts)
}

// localPathWithin joins a validated relative slash path to a local root and
// rejects results outside that root. Client path style is preserved for POSIX,
// Windows drive, and UNC roots independent of the runtime OS.
func localPathWithin(root, rel string) (string, error) {
	rootClean, err := cleanClientPathString(root)
	if err != nil {
		return "", fmt.Errorf("resolve mount root %s: %w", root, err)
	}
	target, err := JoinClientPath(rootClean, rel)
	if err != nil {
		return "", err
	}
	if _, ok, withinErr := ClientPathWithin(rootClean, target); withinErr != nil || !ok {
		if withinErr != nil {
			return "", withinErr
		}
		return "", fmt.Errorf("path %q escapes mounted root %s", rel, rootClean)
	}
	return target, nil
}

// verifySymlinkWithin resolves a symlink and rejects a target outside the
// mounted root. A link inside the root that points outside could otherwise
// make a mount look larger than it is.
func verifySymlinkWithin(root, local string) error {
	evaluated, err := filepath.EvalSymlinks(local)
	if err != nil {
		return fmt.Errorf("resolve symlink %s: %w", local, err)
	}
	// Resolve the root too so a symlinked root (or a Windows short path) does
	// not make an in-root file appear to escape its own mount.
	evaluatedRoot := root
	if resolvedRoot, rootErr := filepath.EvalSymlinks(root); rootErr == nil {
		evaluatedRoot = resolvedRoot
	}
	_, ok, withinErr := ClientPathWithin(evaluatedRoot, evaluated)
	if withinErr != nil {
		return withinErr
	}
	if !ok {
		return fmt.Errorf("symlink %s resolves outside the mounted root %s", local, root)
	}
	return nil
}

// FileDigest describes a verified local file. Verification always reads the
// bytes; a remote-only reference is never represented as a digest.
type FileDigest struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// VerifyLocal re-checks that a local path exists, stays inside its mount, is a
// regular file, and hashes its bytes. Mount links that escape the root fail.
func VerifyLocal(location Location, root string) (FileDigest, error) {
	if !location.LocalMapped || location.LocalPath == "" {
		return FileDigest{}, fmt.Errorf("storage %q is not mapped on this machine; bytes cannot be verified locally", location.Storage)
	}
	if err := verifySymlinkWithin(root, location.LocalPath); err != nil {
		return FileDigest{}, err
	}
	file, err := os.Open(location.LocalPath)
	if err != nil {
		return FileDigest{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return FileDigest{}, err
	}
	if !info.Mode().IsRegular() {
		return FileDigest{}, fmt.Errorf("%s is not a regular file", location.LocalPath)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return FileDigest{}, err
	}
	return FileDigest{Path: location.LocalPath, Bytes: info.Size(), SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

// DescribeFields is the default, row-free view of a referenced dataset. It is
// deliberately empty until a deployment-specific discovery call fills it;
// row preview remains opt-in in the CLI.
type DescribeFields struct {
	Name     string      `json:"name"`
	Storage  string      `json:"storage"`
	Path     string      `json:"path"`
	Snapshot string      `json:"snapshot,omitempty"`
	Format   string      `json:"format,omitempty"`
	Columns  []FieldInfo `json:"columns,omitempty"`
	Rows     int64       `json:"rows,omitempty"`
}

type FieldInfo struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	Type  string `json:"type,omitempty"`
}

// SortedNames returns storage names in a stable order for text output.
func (m Manifest) SortedStorageNames() []string {
	names := make([]string, 0, len(m.Storage))
	for _, storage := range m.Storage {
		names = append(names, storage.Name)
	}
	sort.Strings(names)
	return names
}
