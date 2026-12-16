package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dingdayu/go-viya"
)

const (
	deliverableCollected    = "collected"
	deliverableMissing      = "missing"
	deliverableUnreadable   = "unreadable"
	deliverableInvalid      = "invalid"
	deliverableChanged      = "changed"
	deliverableObserved     = "observed"
	deliverableIncomplete   = "incomplete"
	deliverableUnsupported  = "unsupported"
	deliverableNotRequested = "not_requested"
	deliverableReference    = "reference"
)

// deliverableFile records one expected SAS output file. File collection is
// distinct from SAS execution: a completed job with a missing TLF is not a
// deliverable success.
type deliverableFile struct {
	Name            string `json:"name"`
	Status          string `json:"status"`
	Required        bool   `json:"required"`
	Path            string `json:"path,omitempty"`
	ServerPath      string `json:"serverPath,omitempty"`
	LocalPath       string `json:"localPath,omitempty"`
	Size            int    `json:"size,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	SourceJob       string `json:"sourceJob,omitempty"`
	SourceSessionID string `json:"sourceSessionId,omitempty"`
	Source          string `json:"source,omitempty"`
	Verification    string `json:"verification,omitempty"`
	DeliveryStatus  string `json:"deliveryStatus,omitempty"`
	DeliveryPath    string `json:"deliveryPath,omitempty"`
	OriginalSHA256  string `json:"originalSha256,omitempty"`
	ObservedSHA256  string `json:"observedSha256,omitempty"`
	HashCheck       string `json:"hashCheck,omitempty"`
	Error           string `json:"error,omitempty"`
}

type deliverableBundle struct {
	Status    string            `json:"status"`
	Expected  int               `json:"expected"`
	Collected int               `json:"collected"`
	Missing   int               `json:"missing"`
	Files     []deliverableFile `json:"files,omitempty"`
	Reason    string            `json:"reason,omitempty"`
}

func newDeliverableBundle() deliverableBundle {
	return deliverableBundle{Status: deliverableNotRequested}
}

// collectBatchDeliverables downloads declared files from a Batch file set into
// the run directory and verifies their bytes. It never treats a missing file as
// an empty successful output.
func collectBatchDeliverables(ctx context.Context, client *viya.Client, fileSetID, jobID, artifactDir string, expected []string) deliverableBundle {
	bundle := deliverableBundle{Status: deliverableCollected, Expected: len(expected)}
	if len(expected) == 0 {
		return newDeliverableBundle()
	}
	if artifactDir == "" {
		bundle.Status = deliverableUnsupported
		bundle.Reason = "expected files were declared but no --artifact-dir was provided; refusing to report collection without a destination"
		for _, name := range expected {
			bundle.Files = append(bundle.Files, deliverableFile{Name: name, Required: true, Status: deliverableUnsupported, SourceJob: jobID})
		}
		bundle.Missing = len(expected)
		return bundle
	}

	for _, name := range expected {
		entry := deliverableFile{Name: name, Required: true, SourceJob: jobID, Source: "batch-file-set"}
		if err := validateDeliverableName(name); err != nil {
			entry.Status = deliverableUnreadable
			entry.Error = err.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		}
		target, err := resolveWithinRoot(artifactDir, filepath.Join("files", name))
		if err != nil {
			entry.Status = deliverableUnreadable
			entry.Error = err.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		}
		if info, statErr := os.Stat(target); statErr == nil {
			entry.Status = deliverableUnreadable
			entry.Error = fmt.Sprintf("refusing to overwrite existing file %s", target)
			_ = info
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		} else if !os.IsNotExist(statErr) {
			entry.Status = deliverableUnreadable
			entry.Error = statErr.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			entry.Status = deliverableUnreadable
			entry.Error = err.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		}
		temp, err := os.CreateTemp(filepath.Dir(target), ".download-*")
		if err != nil {
			entry.Status = deliverableUnreadable
			entry.Error = err.Error()
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		}
		sink := &deliverableSink{file: temp, hasher: sha256.New()}
		download, downloadErr := client.DownloadBatchFileToLimited(ctx, fileSetID, name, sink, maxBatchDeliverableBytes)
		closeErr := temp.Close()
		if downloadErr == nil {
			downloadErr = closeErr
		}
		if downloadErr == nil {
			downloadErr = validateBatchDeliverable(name, download.ContentType, sink.prefix, sink.tail, sink.size)
		}
		if downloadErr == nil {
			downloadErr = os.Rename(temp.Name(), target)
		}
		if downloadErr != nil {
			_ = os.Remove(temp.Name())
			if viya.IsNotFound(downloadErr) {
				entry.Status = deliverableMissing
				entry.Error = "file is not present in the Batch file set"
			} else {
				entry.Status = deliverableUnreadable
				entry.Error = downloadErr.Error()
			}
			bundle.Files = append(bundle.Files, entry)
			bundle.Missing++
			bundle.Status = deliverableIncomplete
			continue
		}
		relative, _ := filepath.Rel(artifactDir, target)
		entry.Status = deliverableCollected
		entry.Path = filepath.ToSlash(relative)
		entry.Size = int(sink.size)
		entry.SHA256 = hex.EncodeToString(sink.hasher.Sum(nil))
		bundle.Files = append(bundle.Files, entry)
		bundle.Collected++
	}

	if bundle.Collected != bundle.Expected {
		bundle.Status = deliverableIncomplete
	}
	return bundle
}

const maxBatchDeliverableBytes = 128 << 20

// deliverableSink writes a downloaded file while retaining a bounded prefix
// and tail for format validation and a SHA-256 of the complete content.
type deliverableSink struct {
	file   *os.File
	hasher hash.Hash
	size   int64
	prefix []byte
	tail   []byte
}

func (s *deliverableSink) Write(p []byte) (int, error) {
	if s.size+int64(len(p)) > maxBatchDeliverableBytes {
		return 0, fmt.Errorf("downloaded file exceeds the %d byte local limit", maxBatchDeliverableBytes)
	}
	if len(s.prefix) < 1024 {
		need := 1024 - len(s.prefix)
		if need > len(p) {
			need = len(p)
		}
		s.prefix = append(s.prefix, p[:need]...)
	}
	s.tail = append(s.tail, p...)
	if len(s.tail) > 4096 {
		s.tail = s.tail[len(s.tail)-4096:]
	}
	n, err := s.file.Write(p)
	if n > 0 {
		_, _ = s.hasher.Write(p[:n])
		s.size += int64(n)
	}
	return n, err
}

func validateBatchDeliverable(name, contentType string, prefix, tail []byte, size int64) error {
	lowerType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	trimmedPrefix := bytes.TrimSpace(prefix)
	lowerPrefix := strings.ToLower(string(trimmedPrefix))
	if lowerType == "text/html" || strings.HasPrefix(lowerPrefix, "<!doctype html") || strings.HasPrefix(lowerPrefix, "<html") {
		return fmt.Errorf("downloaded content is an HTML page, not the expected file")
	}
	if size <= 0 {
		return fmt.Errorf("downloaded file is empty")
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".rtf":
		if !bytes.HasPrefix(trimmedPrefix, []byte("{")) || !bytes.Contains(prefix[:minInt(len(prefix), 1024)], []byte("\\rtf")) {
			return fmt.Errorf("downloaded file is not a complete RTF document")
		}
		if !bytes.HasSuffix(bytes.TrimSpace(tail), []byte("}")) {
			return fmt.Errorf("downloaded RTF document is truncated")
		}
	case ".pdf":
		if !bytes.HasPrefix(trimmedPrefix, []byte("%PDF-")) || !bytes.Contains(tail, []byte("startxref")) || !bytes.Contains(tail, []byte("%%EOF")) {
			return fmt.Errorf("downloaded file is not a complete PDF document")
		}
	}
	return nil
}

// validateLocalContent reads a local deliverable's bounded prefix and tail and
// validates emptiness and obvious PDF/RTF corruption. It does not prove a
// statistical TFL is correct; it only rejects files that cannot be used as the
// declared artifact.
func validateLocalContent(localPath, name string, size int64) error {
	if size <= 0 {
		return fmt.Errorf("file %s is empty", localPath)
	}
	file, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer file.Close()
	prefix := make([]byte, 1024)
	n, err := file.Read(prefix)
	if err != nil && n == 0 {
		return err
	}
	prefix = prefix[:n]
	var tail []byte
	if size > 4096 {
		if _, err := file.Seek(-4096, io.SeekEnd); err != nil {
			return err
		}
		tail = make([]byte, 4096)
		n, err = file.Read(tail)
		if err != nil && n == 0 {
			return err
		}
		tail = tail[:n]
	} else {
		if size > int64(len(prefix)) {
			rest := make([]byte, size-int64(len(prefix)))
			n, err = file.Read(rest)
			if err != nil && n == 0 {
				return err
			}
			tail = append(append([]byte(nil), prefix...), rest[:n]...)
		} else {
			tail = prefix
		}
	}
	return validateBatchDeliverable(name, "", prefix, tail, size)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func validateDeliverableName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("expected file name is empty")
	}
	if filepath.IsAbs(name) {
		return fmt.Errorf("expected file %q must be a relative name inside the Batch file set", name)
	}
	cleaned := filepath.Clean(name)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("expected file %q must be a relative name inside the Batch file set", name)
	}
	return nil
}

// validateExpectedFiles rejects a collection request that has no destination or
// contains duplicate/invalid names before any remote job is submitted.
func validateExpectedFiles(names []string, artifactDir string) error {
	if len(names) == 0 {
		return nil
	}
	if strings.TrimSpace(artifactDir) == "" {
		return usageErrorf("--expect-file requires --artifact-dir so collected files have a new, verified destination")
	}
	seen := map[string]struct{}{}
	for _, name := range names {
		if err := validateDeliverableName(name); err != nil {
			return usageError{err: err}
		}
		cleaned := filepath.ToSlash(filepath.Clean(name))
		if _, ok := seen[cleaned]; ok {
			return usageErrorf("expected file %q is declared more than once", name)
		}
		seen[cleaned] = struct{}{}
	}
	return nil
}

func (b deliverableBundle) complete() bool {
	return b.Status == deliverableCollected && b.Expected > 0 && b.Collected == b.Expected
}
