package project

import (
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ServerPathKey returns the canonical comparison key for a SAS-side path.
// Paths are compared case-insensitively because Windows SMB mounts and many
// server filesystems treat case variants as the same file.
func ServerPathKey(serverPath string) string {
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(serverPath), `\`, "/"))
	return strings.ToLower(cleaned)
}

// LocalPathKey returns a conservative comparison key for a client-side path.
// It canonicalizes an existing symlink prefix so two mount aliases that resolve
// to the same directory are recognized as the same local target, and normalizes
// POSIX, Windows drive, and UNC path styles by path segment so synthetic
// cross-platform mounts compare consistently.
func LocalPathKey(localPath string) string {
	if parts, err := parseClientPath(localPath); err == nil && parts.absolute() {
		osPath := parts.style == clientPathPOSIX || (runtime.GOOS == "windows" && parts.windows())
		if osPath {
			if absolute, absErr := filepath.Abs(filepath.FromSlash(strings.ReplaceAll(strings.TrimSpace(localPath), `\`, "/"))); absErr == nil {
				if resolved, evalErr := resolveExistingPrefix(absolute); evalErr == nil {
					if resolvedParts, parseErr := parseClientPath(resolved); parseErr == nil && resolvedParts.absolute() {
						parts = resolvedParts
					}
				}
			}
		}
		return clientPathKey(parts)
	}
	absolute, err := filepath.Abs(localPath)
	if err != nil {
		absolute = filepath.Clean(localPath)
	}
	if resolved, evalErr := resolveExistingPrefix(absolute); evalErr == nil {
		absolute = resolved
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(absolute)))
}

func resolveExistingPrefix(target string) (string, error) {
	target = filepath.Clean(target)
	if evaluated, err := filepath.EvalSymlinks(target); err == nil {
		return evaluated, nil
	}
	parent := filepath.Dir(target)
	if parent == target {
		return target, nil
	}
	resolvedParent, err := resolveExistingPrefix(parent)
	if err != nil {
		return target, err
	}
	return filepath.Join(resolvedParent, filepath.Base(target)), nil
}

// PathEntry is one resolved file path in the shared storage namespace.
// Writer marks a CLI-managed output that will write (or overwrite) the path.
type PathEntry struct {
	Owner       string `json:"owner"`
	Kind        string `json:"kind"` // program, macro, raw, shell, input, output
	Storage     string `json:"storage"`
	Path        string `json:"path,omitempty"`
	ServerPath  string `json:"serverPath,omitempty"`
	LocalPath   string `json:"localPath,omitempty"`
	LocalMapped bool   `json:"localMapped,omitempty"`
	Writer      bool   `json:"writer,omitempty"`
	Protected   bool   `json:"protected,omitempty"`
}

// PathConflict is a resolved collision between two path entries.
type PathConflict struct {
	Kind    string `json:"kind"` // duplicate-writer, overwrite, prefix, local-alias, duplicate-path
	Message string `json:"message"`
}

func entryLabel(entry PathEntry) string {
	location := entry.ServerPath
	if location == "" && entry.Storage != "" {
		location = entry.Storage + ":" + entry.Path
	}
	if entry.Owner != "" {
		return fmt.Sprintf("%s %s (%s)", entry.Kind, entry.Owner, location)
	}
	if location != "" {
		return fmt.Sprintf("%s %s", entry.Kind, location)
	}
	return entry.Kind
}

// FindPathConflicts detects collisions after resolving every declared path to
// the actual SAS-side path and, when mapped, the client path. Rules:
//   - multiple readers of one path are allowed;
//   - two writers of one server path or one local mapping alias are rejected;
//   - a writer over a protected reference (program, macro, raw, shell, input)
//     is rejected;
//   - a file path that is a directory prefix of another path is rejected.
func FindPathConflicts(entries []PathEntry) []PathConflict {
	var conflicts []PathConflict
	seen := map[string]struct{}{}
	add := func(kind, message string) {
		key := kind + "\x00" + message
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		conflicts = append(conflicts, PathConflict{Kind: kind, Message: message})
	}

	type keyed struct {
		entry PathEntry
		key   string
	}
	var serverEntries, localEntries []keyed
	for _, entry := range entries {
		if strings.TrimSpace(entry.ServerPath) != "" {
			serverEntries = append(serverEntries, keyed{entry: entry, key: ServerPathKey(entry.ServerPath)})
		}
		if entry.LocalMapped && strings.TrimSpace(entry.LocalPath) != "" {
			localEntries = append(localEntries, keyed{entry: entry, key: LocalPathKey(entry.LocalPath)})
		}
	}

	checkGroup := func(items []keyed, label string) {
		byKey := map[string][]PathEntry{}
		var keys []string
		for _, item := range items {
			if _, ok := byKey[item.key]; !ok {
				keys = append(keys, item.key)
			}
			byKey[item.key] = append(byKey[item.key], item.entry)
		}
		sort.Strings(keys)
		for _, key := range keys {
			group := byKey[key]
			if len(group) < 2 {
				continue
			}
			writers := 0
			for _, entry := range group {
				if entry.Writer {
					writers++
				}
			}
			if writers == 0 {
				continue
			}
			if writers > 1 {
				for i := 0; i < len(group); i++ {
					if !group[i].Writer {
						continue
					}
					for j := i + 1; j < len(group); j++ {
						if !group[j].Writer {
							continue
						}
						kind := "duplicate-writer"
						if label == "local" {
							kind = "local-alias"
						}
						add(kind, fmt.Sprintf("%s and %s resolve to the same %s path %s", entryLabel(group[i]), entryLabel(group[j]), label, sharedLocation(group[i], group[j], label)))
					}
				}
			}
			for i := 0; i < len(group); i++ {
				if !group[i].Writer {
					continue
				}
				for j := 0; j < len(group); j++ {
					if i == j || group[j].Writer {
						continue
					}
					kind := "overwrite"
					if label == "local" {
						kind = "local-alias"
					}
					add(kind, fmt.Sprintf("%s conflicts with %s at the same %s path %s", entryLabel(group[i]), entryLabel(group[j]), label, sharedLocation(group[i], group[j], label)))
				}
			}
		}
	}
	checkGroup(serverEntries, "server")
	checkGroup(localEntries, "local")

	// Detect file/directory prefix collisions on both server and local paths.
	checkPrefixes := func(items []keyed, label string) {
		for i := 0; i < len(items); i++ {
			for j := i + 1; j < len(items); j++ {
				a, b := items[i], items[j]
				if a.key == b.key {
					continue
				}
				short, long := a, b
				if len(a.key) > len(b.key) {
					short, long = b, a
				}
				if !strings.HasPrefix(long.key, short.key+"/") {
					continue
				}
				// A prefix collision only matters when one of the two entries is
				// a writer or a protected reference; two arbitrary directories
				// are not declared as paths in this model.
				if !short.entry.Writer && !long.entry.Writer && !short.entry.Protected && !long.entry.Protected {
					continue
				}
				add("prefix", fmt.Sprintf("%s conflicts with %s: one %s path is a directory prefix of the other", entryLabel(short.entry), entryLabel(long.entry), label))
			}
		}
	}
	checkPrefixes(serverEntries, "server")
	checkPrefixes(localEntries, "local")
	return conflicts
}

func sharedLocation(a, b PathEntry, label string) string {
	if label == "local" {
		if a.LocalPath != "" {
			return a.LocalPath
		}
		return b.LocalPath
	}
	if a.ServerPath != "" {
		return a.ServerPath
	}
	return b.ServerPath
}
