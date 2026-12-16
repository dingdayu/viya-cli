package main

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dingdayu/viya-cli/internal/plan"
)

// serverPathWithinRoot checks that serverPath is the root itself or lies below
// it on a whole path-segment boundary. Both paths are clean absolute POSIX
// SAS-side paths; dot segments and backslashes are rejected.
func serverPathWithinRoot(serverPath, root string) (string, bool) {
	serverPath = strings.TrimSpace(serverPath)
	root = strings.TrimSpace(root)
	if serverPath == "" || root == "" || !strings.HasPrefix(serverPath, "/") || !strings.HasPrefix(root, "/") {
		return "", false
	}
	if strings.ContainsAny(serverPath, "\\\x00\r\n") || strings.ContainsAny(root, "\\\x00\r\n") {
		return "", false
	}
	for _, value := range []string{serverPath, root} {
		for _, segment := range strings.Split(value, "/") {
			if segment == "." || segment == ".." {
				return "", false
			}
		}
		if path.Clean(value) != value {
			return "", false
		}
	}
	if serverPath == root {
		return ".", true
	}
	if root == "/" {
		return strings.TrimPrefix(serverPath, "/"), true
	}
	if !strings.HasPrefix(serverPath, root+"/") {
		return "", false
	}
	return strings.TrimPrefix(serverPath, root+"/"), true
}

func sasSingleQuotedLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// buildRunDirectoryPrepareSAS returns SAS-side directory preparation code for
// CLI-managed (allocation: run) outputs. Only directories needed below the
// declared storage root are created, parents top-down, with SAS DLCREATEDIR;
// each is then verified with FILEEXIST and the job aborts with an explicit
// error marker if it is missing. Fixed/external paths are never touched.
func buildRunDirectoryPrepareSAS(taskID string, resolved map[string]planResolvedOutput) (string, error) {
	dirSet := map[string]struct{}{}
	names := make([]string, 0, len(resolved))
	for name := range resolved {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		output := resolved[name]
		if output.Allocation != plan.AllocationRun {
			continue
		}
		if strings.TrimSpace(output.ServerPath) == "" || strings.TrimSpace(output.StorageRoot) == "" {
			return "", fmt.Errorf("task %s output %s has no resolved storage root for CLI-managed directory preparation", taskID, name)
		}
		dir := posixDir(output.ServerPath)
		rel, ok := serverPathWithinRoot(dir, output.StorageRoot)
		if !ok {
			return "", fmt.Errorf("task %s output %s directory %q is not inside the authorized storage root %q", taskID, name, dir, output.StorageRoot)
		}
		if rel == "." {
			continue
		}
		segments := strings.Split(rel, "/")
		root := strings.TrimSuffix(output.StorageRoot, "/")
		if output.StorageRoot == "/" {
			root = ""
		}
		for index := 1; index <= len(segments); index++ {
			candidate := root + "/" + strings.Join(segments[:index], "/")
			if strings.ContainsAny(candidate, "\x00\r\n") {
				return "", fmt.Errorf("task %s output %s directory %q contains unsafe control characters", taskID, name, candidate)
			}
			dirSet[candidate] = struct{}{}
		}
	}
	if len(dirSet) == 0 {
		return "", nil
	}
	dirs := make([]string, 0, len(dirSet))
	for dir := range dirSet {
		dirs = append(dirs, dir)
	}
	sort.Slice(dirs, func(i, j int) bool {
		depthI := strings.Count(dirs[i], "/")
		depthJ := strings.Count(dirs[j], "/")
		if depthI != depthJ {
			return depthI < depthJ
		}
		return dirs[i] < dirs[j]
	})
	var builder strings.Builder
	builder.WriteString("options dlcreatedir;\n")
	for _, dir := range dirs {
		literal := sasSingleQuotedLiteral(dir)
		fmt.Fprintf(&builder, "libname _vcli %s;\nlibname _vcli clear;\n", literal)
	}
	builder.WriteString("data _null_;\n")
	for _, dir := range dirs {
		literal := sasSingleQuotedLiteral(dir)
		fmt.Fprintf(&builder, "  if fileexist(%s) then put %s;\n", literal, sasSingleQuotedLiteral("NOTE: VIYA_CLI_DIR_READY "+dir))
		builder.WriteString("  else do;\n")
		fmt.Fprintf(&builder, "    put %s;\n", sasSingleQuotedLiteral("ERROR: VIYA_CLI_DIR_PREPARE_FAILED path="+dir))
		builder.WriteString("    abort;\n")
		builder.WriteString("  end;\n")
	}
	builder.WriteString("run;\n")
	return builder.String(), nil
}

func directoryPrepareFailure(logText string) (string, bool) {
	for _, line := range strings.Split(logText, "\n") {
		trimmed := strings.TrimSpace(line)
		for _, prefix := range []string{
			"ERROR: VIYA_CLI_DIR_PREPARE_FAILED path=",
			"VIYA_CLI_DIR_PREPARE_FAILED path=",
		} {
			if strings.HasPrefix(trimmed, prefix) {
				value := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
				if value == "" {
					value = "declared run directory"
				}
				return value, true
			}
		}
	}
	return "", false
}

func planDeliveryRelativePath(taskID, outputName, serverPath string, outputIndex int) string {
	name := path.Base(serverPath)
	if strings.TrimSpace(name) == "" || name == "." || name == "/" {
		name = outputName
	}
	return filepath.ToSlash(filepath.Join("deliverables", sanitizeArtifactName(taskID),
		fmt.Sprintf("%02d-%s", outputIndex+1, sanitizeArtifactName(name))))
}

func saveLocalDelivery(artifactDir, relPath string, content []byte) (string, error) {
	if strings.TrimSpace(artifactDir) == "" {
		return "", fmt.Errorf("local delivery requires a run artifact directory")
	}
	target, err := resolveWithinRoot(artifactDir, filepath.FromSlash(relPath))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", fmt.Errorf("create local delivery directory: %w", err)
	}
	if err := writeFileExclusive(target, content, 0o600); err != nil {
		return "", fmt.Errorf("write local delivery %s: %w", relPath, err)
	}
	return filepath.ToSlash(relPath), nil
}

func readLocalOutputBytes(localPath string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = maxBatchDeliverableBytes
	}
	file, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", localPath)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file %s size %d exceeds the %d byte local limit", localPath, info.Size(), maxBytes)
	}
	content, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds the %d byte local limit", localPath, maxBytes)
	}
	return content, nil
}

func validateDeliverableBytes(name string, content []byte) error {
	if len(content) == 0 {
		return fmt.Errorf("file %s is empty", name)
	}
	prefix := content
	if len(prefix) > 1024 {
		prefix = prefix[:1024]
	}
	tail := content
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	return validateBatchDeliverable(name, "", prefix, tail, int64(len(content)))
}
