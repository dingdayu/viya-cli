package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// artifactSession owns a run directory and its advisory lock. A run directory
// must be new or empty; reusing a populated directory would mix evidence from
// two executions and could silently reuse stale logs.
type artifactSession struct {
	Dir      string
	RunID    string
	lockPath string
}

func prepareArtifactDir(dir string) (*artifactSession, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve artifact directory %q: %w", dir, err)
	}
	absolute = filepath.Clean(absolute)

	info, statErr := os.Stat(absolute)
	switch {
	case statErr == nil && !info.IsDir():
		return nil, fmt.Errorf("artifact path %s exists and is not a directory; choose a new directory", absolute)
	case statErr == nil:
		entries, readErr := os.ReadDir(absolute)
		if readErr != nil {
			return nil, fmt.Errorf("inspect artifact directory %s: %w", absolute, readErr)
		}
		if len(entries) > 0 {
			if len(entries) == 1 && entries[0].Name() == ".viya-cli-run.lock" {
				return nil, fmt.Errorf("artifact directory %s is in use by another run (lock file is present); choose a different --artifact-dir", absolute)
			}
			return nil, fmt.Errorf("artifact directory %s is not empty; choose a new run directory so earlier evidence is never overwritten", absolute)
		}
	case os.IsNotExist(statErr):
		if err := os.MkdirAll(absolute, 0o700); err != nil {
			return nil, fmt.Errorf("create artifact directory %s: %w", absolute, err)
		}
	default:
		return nil, fmt.Errorf("inspect artifact directory %s: %w", absolute, statErr)
	}

	runID := newRunID()
	lockPath := filepath.Join(absolute, ".viya-cli-run.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("artifact directory %s is in use by another run (lock file %s exists); choose a different --artifact-dir", absolute, lockPath)
		}
		return nil, fmt.Errorf("lock artifact directory %s: %w", absolute, err)
	}
	_, _ = fmt.Fprintf(lock, "runId=%s\nstartedAt=%s\npid=%d\n", runID, time.Now().UTC().Format(time.RFC3339), os.Getpid())
	_ = lock.Close()

	return &artifactSession{Dir: absolute, RunID: runID, lockPath: lockPath}, nil
}

func (s *artifactSession) Close() {
	if s == nil || s.lockPath == "" {
		return
	}
	_ = os.Remove(s.lockPath)
}

func newRunID() string {
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Sprintf("run-%d", time.Now().UTC().UnixNano())
	}
	return time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(suffix[:])
}

// writeFileExclusive creates a file and fails if it already exists. It is used
// for outputs that must never overwrite earlier evidence or another process's
// result.
func writeFileExclusive(path string, content []byte, perm os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// writeRunCheckpoint persists a small record as soon as a remote ID is known.
// It is intentionally separate from the final manifest so a crash or timeout
// cannot lose the only copy of a submitted job ID.
func writeRunCheckpoint(dir, name string, value any) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	checkpointDir := filepath.Join(dir, "checkpoints")
	if err := os.MkdirAll(checkpointDir, 0o700); err != nil {
		return err
	}
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(checkpointDir, sanitizeCheckpointName(name)+".json"), content, 0o600)
}

func sanitizeCheckpointName(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		default:
			return '-'
		}
	}, name)
	if cleaned == "" {
		return "checkpoint"
	}
	return cleaned
}

// writeFileAtomic replaces a file by writing a temporary file in the same
// directory and renaming it. A failed write leaves the previous file intact.
func writeFileAtomic(path string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() {
		_ = os.Remove(tempName)
	}()
	if err := temp.Chmod(perm); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

// resolveWithinRoot resolves path relative to root and rejects any result that
// escapes the root. It is used for plan outputs and log/list destinations; CLI
// flags must not write outside the plan or artifact boundary.
func resolveWithinRoot(root, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("output path is empty")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if evaluated, evalErr := filepath.EvalSymlinks(rootAbs); evalErr == nil {
		rootAbs = evaluated
	}
	target := path
	if !filepath.IsAbs(target) {
		target = filepath.Join(rootAbs, target)
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	// Resolve symlinks in the existing parent so a link inside the root cannot
	// redirect a write outside it. The final component may not exist yet.
	if evaluatedParent, evalErr := filepath.EvalSymlinks(filepath.Dir(targetAbs)); evalErr == nil {
		targetAbs = filepath.Join(evaluatedParent, filepath.Base(targetAbs))
	}
	relative, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("output path %q escapes the allowed directory %s", path, rootAbs)
	}
	return targetAbs, nil
}

// relativeWithinRoot returns target's slash-separated path relative to root.
// Both paths are canonicalized first so Windows short paths or a symlinked
// root do not produce a bogus traversal-style relative path.
func relativeWithinRoot(root, target string) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if evaluated, evalErr := filepath.EvalSymlinks(rootAbs); evalErr == nil {
		rootAbs = evaluated
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if evaluatedParent, parentErr := filepath.EvalSymlinks(filepath.Dir(targetAbs)); parentErr == nil {
		targetAbs = filepath.Join(evaluatedParent, filepath.Base(targetAbs))
	}
	relative, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the allowed directory %s", target, root)
	}
	return filepath.ToSlash(relative), nil
}

// artifactRunID returns the run identity of an artifact session, or an empty
// string when no artifact directory was requested. It is shared by run, Batch,
// Job Execution, and workflow results.
func artifactRunID(artifact *artifactSession) string {
	if artifact == nil {
		return ""
	}
	return artifact.RunID
}
