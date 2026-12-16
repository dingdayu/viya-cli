package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/dingdayu/viya-cli/internal/project"
	"github.com/spf13/cobra"
)

type projectStorageSummary struct {
	Name       string `json:"name"`
	ServerRoot string `json:"serverRoot"`
	LocalRoot  string `json:"localRoot,omitempty"`
	Mapped     bool   `json:"mapped"`
}

type projectRefSummary struct {
	Name        string `json:"name"`
	Storage     string `json:"storage"`
	Path        string `json:"path"`
	ServerPath  string `json:"serverPath,omitempty"`
	LocalPath   string `json:"localPath,omitempty"`
	LocalMapped bool   `json:"localMapped,omitempty"`
	LocalExists bool   `json:"localExists,omitempty"`
	LocalError  string `json:"localError,omitempty"`
	Snapshot    string `json:"snapshot,omitempty"`
	Format      string `json:"format,omitempty"`
	// Discovery is row-free field metadata (names, types, labels, missing
	// counts) observed from a local snapshot. It is separate from path
	// resolution and declaration in the manifest.
	Discovery *project.Discovery `json:"discovery,omitempty"`
}

type projectTFLSummary struct {
	Number  string `json:"number"`
	Title   string `json:"title,omitempty"`
	Shell   string `json:"shell,omitempty"`
	Program string `json:"program,omitempty"`
}

type projectCheckResult struct {
	SchemaVersion int                     `json:"schemaVersion"`
	OK            bool                    `json:"ok"`
	Kind          string                  `json:"kind"`
	Version       int                     `json:"version"`
	Name          string                  `json:"name,omitempty"`
	File          string                  `json:"file"`
	SHA256        string                  `json:"sha256,omitempty"`
	Study         project.Study           `json:"study,omitempty"`
	Storage       []projectStorageSummary `json:"storage"`
	Programs      []projectRefSummary     `json:"programs,omitempty"`
	Macros        []projectRefSummary     `json:"macros,omitempty"`
	Raw           []projectRefSummary     `json:"raw,omitempty"`
	TFL           []projectTFLSummary     `json:"tfl,omitempty"`
	Outputs       []projectRefSummary     `json:"outputs,omitempty"`
	Review        project.Review          `json:"review,omitempty"`
	Capabilities  []string                `json:"capabilities"`
	Issues        []planIssue             `json:"issues,omitempty"`
	Error         string                  `json:"error,omitempty"`
}

func newProjectCommand(ioStreams cliIO) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Inspect a machine-independent clinical project manifest",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError{err: fmt.Errorf("unknown project command %q; use `viya-cli workflow check|run` for multi-step SAS workflows", strings.Join(args, " "))}
			}
			return cmd.Help()
		},
	}
	cmd.AddCommand(newProjectCheckCommand(ioStreams))
	return cmd
}

func newProjectCheckCommand(ioStreams cliIO) *cobra.Command {
	var file string
	var mountValues []string
	var output string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Validate a project manifest and resolve storage on this machine",
		Long: `Validate the versioned project manifest offline.

The manifest stores logical storage names and server roots, plus references to
programs, macros, raw snapshots, TFL shells, outputs, and review rules. It must
not store credentials, a tenant URL, client mounts, or study data. Machine
mounts are supplied with --mount (repeatable) or VIYA_CLI_STORAGE_MOUNTS and are
never written back. When a storage is unmapped, only the SAS server path is
reported; /pubdata is not probed as a local path.

Data discovery is row-free by default: this command reports references and
metadata only. It does not read, preview, or upload study data.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("file", file); err != nil {
				return writeCommandFailure(ioStreams.stdout, output, err)
			}
			mounts, err := parseStorageMounts(mountValues)
			if err != nil {
				return writeCommandFailure(ioStreams.stdout, output, usageError{err: err})
			}
			manifest, issues, err := project.Load(file)
			result := projectCheckResult{
				SchemaVersion: cliResultSchemaVersion,
				File:          file,
				Kind:          manifest.Kind,
				Version:       manifest.Version,
				Name:          manifest.Name,
				Study:         manifest.Study,
				Review:        manifest.Review,
				Storage:       []projectStorageSummary{},
				Capabilities: []string{
					"storage mapping is machine configuration supplied at check/run time",
					"unmapped storage is reported as a server path only; offline check makes no network or SAS calls and writes nothing",
					"raw data is referenced, never embedded or uploaded implicitly",
					"data discovery is row-free (field names, types, labels when present, missing counts); record values are never returned",
					"manifest declaration, local observation, and uncheckable remote data are reported separately",
					"Batch execution is separate from workflow execution",
				},
			}
			result.OK = err == nil
			if err != nil {
				result.Error = err.Error()
				return writeProjectCheck(ioStreams.stdout, output, result, 2)
			}
			sum := sha256.Sum256(manifest.Content)
			result.SHA256 = hex.EncodeToString(sum[:])
			mountSet := project.NewMountSet(mounts)
			for _, mountIssue := range mountSet.Issues() {
				issues = append(issues, project.Issue{Severity: mountIssue.Severity, Field: mountIssue.Field, Message: mountIssue.Message})
			}
			for _, conflict := range project.FindPathConflicts(projectPathEntries(manifest, mountSet)) {
				issues = append(issues, project.Issue{Severity: "error", Field: "paths", Message: conflict.Message})
			}
			for _, storage := range manifest.Storage {
				root, mapped := mountSet.Lookup(storage.Name)
				result.Storage = append(result.Storage, projectStorageSummary{Name: storage.Name, ServerRoot: storage.ServerRoot, LocalRoot: root, Mapped: mapped})
			}
			appendRefs := func(refs []project.Ref) []projectRefSummary {
				out := make([]projectRefSummary, 0, len(refs))
				for _, ref := range refs {
					location, resolveErr := manifest.Resolve(ref.Storage, ref.Path, mountSet)
					entry := projectRefSummary{Name: ref.Name, Storage: ref.Storage, Path: ref.Path}
					if resolveErr == nil {
						entry.ServerPath = location.ServerPath
						entry.LocalPath = location.LocalPath
						entry.LocalMapped = location.LocalMapped
						entry.LocalExists = location.LocalExists
						entry.LocalError = location.LocalError
					}
					out = append(out, entry)
				}
				return out
			}
			result.Programs = appendRefs(manifest.Programs)
			result.Macros = appendRefs(manifest.Macros)
			for _, raw := range manifest.Raw {
				location, resolveErr := manifest.Resolve(raw.Storage, raw.Path, mountSet)
				entry := projectRefSummary{
					Name: raw.Name, Storage: raw.Storage, Path: raw.Path,
					ServerPath: location.ServerPath, LocalPath: location.LocalPath,
					LocalMapped: location.LocalMapped, LocalExists: location.LocalExists,
					LocalError: location.LocalError, Snapshot: raw.Snapshot, Format: raw.Format,
				}
				switch {
				case resolveErr != nil:
					entry.Discovery = &project.Discovery{Declaration: "manifest", Status: "uncheckable", Format: raw.Format, Reason: resolveErr.Error()}
				case location.LocalError != "":
					entry.Discovery = &project.Discovery{Declaration: "manifest", Status: "unreadable", Format: raw.Format, Reason: location.LocalError}
				case !location.LocalMapped:
					entry.Discovery = &project.Discovery{Declaration: "manifest", Status: "uncheckable", Format: raw.Format, Reason: "storage is not mapped on this client; offline check does not probe the SAS server path"}
				case !location.LocalExists:
					entry.Discovery = &project.Discovery{Declaration: "manifest", Status: "missing", Format: raw.Format, Reason: "declared snapshot is not present at the mapped local path"}
				default:
					discovery := project.DiscoverLocal(raw.Format, location.LocalPath)
					entry.Discovery = &discovery
				}
				result.Raw = append(result.Raw, entry)
			}
			for _, output := range manifest.Outputs {
				location, _ := manifest.Resolve(output.Storage, output.Path, mountSet)
				result.Outputs = append(result.Outputs, projectRefSummary{Name: output.Name, Storage: output.Storage, Path: output.Path, ServerPath: location.ServerPath, Format: output.Format})
			}
			for _, tfl := range manifest.TFL {
				result.TFL = append(result.TFL, projectTFLSummary{Number: tfl.Number, Title: tfl.Title, Shell: tfl.Shell, Program: tfl.Program})
			}
			for _, issue := range issues {
				severity := issue.Severity
				if severity == "" {
					severity = "error"
				}
				result.Issues = append(result.Issues, planIssue{Severity: severity, Field: issue.Field, Message: issue.Message})
				if severity == "error" {
					result.OK = false
				}
			}
			if !result.OK {
				return writeProjectCheck(ioStreams.stdout, output, result, 2)
			}
			return writeProjectCheck(ioStreams.stdout, output, result, 0)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Project manifest in YAML or JSON")
	cmd.Flags().StringArrayVar(&mountValues, "mount", nil, "Map a logical storage to a local path (repeatable)")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format: text or json")
	return cmd
}

func projectPathEntries(manifest project.Manifest, mounts project.MountSet) []project.PathEntry {
	var entries []project.PathEntry
	add := func(kind, owner, storage, rel string, writer, protected bool) {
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
		add("program", ref.Name, ref.Storage, ref.Path, false, true)
	}
	for _, ref := range manifest.Macros {
		add("macro", ref.Name, ref.Storage, ref.Path, false, true)
	}
	for _, raw := range manifest.Raw {
		add("raw", raw.Name, raw.Storage, raw.Path, false, true)
	}
	primary := ""
	if len(manifest.Storage) > 0 {
		primary = manifest.Storage[0].Name
	}
	for _, tfl := range manifest.TFL {
		if tfl.Shell != "" {
			add("shell", tfl.Number, primary, tfl.Shell, false, true)
		}
	}
	for _, output := range manifest.Outputs {
		add("output", output.Name, output.Storage, output.Path, true, false)
	}
	return entries
}

func writeProjectCheck(w io.Writer, output string, result projectCheckResult, code int) error {
	normalized, err := normalizeOutput(output)
	if err != nil {
		return err
	}
	if normalized == "json" {
		if err := writeJSON(w, result); err != nil {
			return err
		}
	} else if err := writeProjectCheckText(w, result); err != nil {
		return err
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
}

func writeProjectCheckText(w io.Writer, result projectCheckResult) error {
	if result.Error != "" {
		if _, err := fmt.Fprintf(w, "error: %s\n", result.Error); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "project: %s (%s)\n", result.Name, result.File); err != nil {
		return err
	}
	if result.Study.Protocol != "" {
		if _, err := fmt.Fprintf(w, "protocol: %s, SAP %s, TFL %s\n", result.Study.Protocol, result.Study.SAP.Version, result.Study.TFLVersion); err != nil {
			return err
		}
	}
	for _, storage := range result.Storage {
		mapping := "server only"
		if storage.Mapped {
			mapping = storage.LocalRoot
		}
		if _, err := fmt.Fprintf(w, "storage %s: %s (%s)\n", storage.Name, storage.ServerRoot, mapping); err != nil {
			return err
		}
	}
	for _, issue := range result.Issues {
		if _, err := fmt.Fprintf(w, "%s %s: %s\n", issue.Severity, issue.Field, issue.Message); err != nil {
			return err
		}
	}
	if result.OK {
		_, err := fmt.Fprintln(w, "project check passed")
		return err
	}
	_, err := fmt.Fprintln(w, "project check failed")
	return err
}
