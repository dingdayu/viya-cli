package project

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Client path styles supported by the segment-based client<->Pod resolver.
// Windows drive and UNC paths are parsed independently of runtime.GOOS so the
// same resolution logic and tests cover Windows SMB, UNC, and Linux NFS clients.
type clientPathStyle int

const (
	clientPathRelative clientPathStyle = iota
	clientPathPOSIX
	clientPathDrive
	clientPathUNC
)

type clientPathParts struct {
	style         clientPathStyle
	volumeKey     string // drive letter or lower-case UNC server/share
	displayPrefix string // original drive/UNC prefix without trailing separator
	segments      []string
	sep           byte
}

func (p clientPathParts) windows() bool {
	return p.style == clientPathDrive || p.style == clientPathUNC
}

func (p clientPathParts) absolute() bool {
	return p.style != clientPathRelative
}

func parseClientPath(value string) (clientPathParts, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return clientPathParts{}, fmt.Errorf("path is empty")
	}
	if strings.Contains(raw, "\x00") {
		return clientPathParts{}, fmt.Errorf("path contains a NUL byte")
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//") {
		sep := byte('/')
		prefix := "//"
		if strings.HasPrefix(raw, `\\`) {
			sep = '\\'
			prefix = `\\`
		}
		rest := raw[2:]
		pieces := splitClientSegments(rest, true)
		if len(pieces) < 2 || pieces[0] == "" || pieces[1] == "" {
			return clientPathParts{}, fmt.Errorf("UNC path %q must include a server and share", value)
		}
		server, share := pieces[0], pieces[1]
		segments, err := cleanClientSegments(pieces[2:], value)
		if err != nil {
			return clientPathParts{}, err
		}
		return clientPathParts{
			style:         clientPathUNC,
			volumeKey:     strings.ToLower(server + "/" + share),
			displayPrefix: prefix + server + string(sep) + share,
			segments:      segments,
			sep:           sep,
		}, nil
	}
	if len(raw) >= 3 && isASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '/' || raw[2] == '\\') {
		sep := raw[2]
		pieces := splitClientSegments(raw[3:], true)
		segments, err := cleanClientSegments(pieces, value)
		if err != nil {
			return clientPathParts{}, err
		}
		prefix := raw[:2]
		return clientPathParts{
			style:         clientPathDrive,
			volumeKey:     strings.ToUpper(raw[:2]),
			displayPrefix: prefix,
			segments:      segments,
			sep:           sep,
		}, nil
	}
	if strings.HasPrefix(raw, "/") {
		pieces := splitClientSegments(raw[1:], false)
		segments, err := cleanClientSegments(pieces, value)
		if err != nil {
			return clientPathParts{}, err
		}
		return clientPathParts{
			style:         clientPathPOSIX,
			displayPrefix: "/",
			segments:      segments,
			sep:           '/',
		}, nil
	}
	pieces := splitClientSegments(raw, true)
	segments, err := cleanClientSegments(pieces, value)
	if err != nil {
		return clientPathParts{}, err
	}
	return clientPathParts{style: clientPathRelative, segments: segments, sep: '/'}, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func splitClientSegments(value string, windows bool) []string {
	if windows {
		return strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' })
	}
	return strings.FieldsFunc(value, func(r rune) bool { return r == '/' })
}

// cleanClientSegments normalizes dot segments lexically. It never resolves
// symlinks or contacts the network; a path that escapes above its absolute
// root is rejected instead of being guessed.
func cleanClientSegments(pieces []string, original string) ([]string, error) {
	segments := make([]string, 0, len(pieces))
	for _, piece := range pieces {
		switch piece {
		case "", ".":
			continue
		case "..":
			if len(segments) == 0 {
				return nil, fmt.Errorf("path %q escapes its root", original)
			}
			segments = segments[:len(segments)-1]
		default:
			segments = append(segments, piece)
		}
	}
	return segments, nil
}

func clientSegmentEqual(a, b string, windows bool) bool {
	if windows {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func clientSegmentsPrefix(root, candidate clientPathParts) bool {
	if root.style != candidate.style || root.volumeKey != candidate.volumeKey {
		return false
	}
	if root.style == clientPathRelative {
		return false
	}
	if len(root.segments) > len(candidate.segments) {
		return false
	}
	windows := root.windows()
	for index := range root.segments {
		if !clientSegmentEqual(root.segments[index], candidate.segments[index], windows) {
			return false
		}
	}
	return true
}

func joinClientSegments(parts clientPathParts, rel []string) string {
	segments := append(append([]string(nil), parts.segments...), rel...)
	switch parts.style {
	case clientPathPOSIX:
		return "/" + strings.Join(segments, "/")
	case clientPathDrive, clientPathUNC:
		sep := string(parts.sep)
		if len(segments) == 0 {
			return parts.displayPrefix
		}
		return parts.displayPrefix + sep + strings.Join(segments, sep)
	default:
		return strings.Join(segments, "/")
	}
}

// IsAbsClientPath reports whether value is an absolute POSIX, Windows drive,
// or UNC path. It is runtime-independent so Windows SMB mappings can be parsed
// on Linux and POSIX mappings can be validated on Windows.
func IsAbsClientPath(value string) bool {
	parts, err := parseClientPath(value)
	return err == nil && parts.absolute()
}

// ClientPathWithin reports whether candidate lies under root by whole path
// segments and returns the relative slash path. Boundary prefixes such as
// /mnt/root2 vs /mnt/root are rejected. Windows drive/UNC comparisons are
// case-insensitive; POSIX comparisons are case-sensitive. Spaces, '+', and
// non-ASCII characters are preserved verbatim.
func ClientPathWithin(root, candidate string) (string, bool, error) {
	rootParts, err := parseClientPath(root)
	if err != nil {
		return "", false, err
	}
	if !rootParts.absolute() {
		return "", false, fmt.Errorf("root %q is not an absolute client path", root)
	}
	candidateParts, err := parseClientPath(candidate)
	if err != nil {
		return "", false, err
	}
	if !candidateParts.absolute() || !clientSegmentsPrefix(rootParts, candidateParts) {
		return "", false, nil
	}
	rel := candidateParts.segments[len(rootParts.segments):]
	return strings.Join(rel, "/"), true, nil
}

// JoinClientPath joins a validated storage-relative slash path to a client
// root while preserving the root's path style and separator convention.
func JoinClientPath(root, rel string) (string, error) {
	rootParts, err := parseClientPath(root)
	if err != nil {
		return "", err
	}
	if !rootParts.absolute() {
		return "", fmt.Errorf("local root %q must be an absolute path", root)
	}
	cleaned, err := CleanRel(rel)
	if err != nil {
		return "", err
	}
	segments := strings.Split(cleaned, "/")
	return joinClientSegments(rootParts, segments), nil
}

// ClientPathResolution is the result of mapping one client path to the
// project/SAS-side namespace, or one SAS-side path back to a client mount.
type ClientPathResolution struct {
	InputPath    string `json:"inputPath,omitempty"`
	Storage      string `json:"storage,omitempty"`
	RelativePath string `json:"relativePath,omitempty"`
	ServerPath   string `json:"serverPath,omitempty"`
	LocalPath    string `json:"localPath,omitempty"`
	Mapped       bool   `json:"mapped"`
	Status       string `json:"status"` // mapped, unmapped, conflict, invalid
	Error        string `json:"error,omitempty"`
}

func cleanClientPathString(value string) (string, error) {
	parts, err := parseClientPath(value)
	if err != nil {
		return "", err
	}
	if !parts.absolute() {
		return "", fmt.Errorf("path %q must be an absolute path", value)
	}
	return joinClientSegments(parts, nil), nil
}

func clientPathKey(parts clientPathParts) string {
	segments := make([]string, 0, len(parts.segments)+1)
	if parts.volumeKey != "" {
		segments = append(segments, parts.volumeKey)
	}
	segments = append(segments, parts.segments...)
	return strings.ToLower(strings.Join(segments, "/"))
}

func clientPathsEqual(a, b string) bool {
	partsA, errA := parseClientPath(a)
	partsB, errB := parseClientPath(b)
	if errA != nil || errB != nil || !partsA.absolute() || !partsB.absolute() {
		return false
	}
	if partsA.style != partsB.style || partsA.volumeKey != partsB.volumeKey || len(partsA.segments) != len(partsB.segments) {
		return false
	}
	windows := partsA.windows()
	for index := range partsA.segments {
		if !clientSegmentEqual(partsA.segments[index], partsB.segments[index], windows) {
			return false
		}
	}
	return true
}

// MountList returns a stable copy of the configured mounts.
func (s MountSet) MountList() []Mount {
	if len(s.mounts) == 0 {
		return nil
	}
	names := make([]string, 0, len(s.mounts))
	for name := range s.mounts {
		names = append(names, name)
	}
	sort.Strings(names)
	list := make([]Mount, 0, len(names))
	for _, name := range names {
		list = append(list, s.mounts[name])
	}
	return list
}

// ResolveClientPath maps a local file path under a configured mount back to
// the project storage and SAS-side server path by whole path segments. It
// never probes /pubdata or infers a storage from path spelling. Overlapping
// mounts are accepted only when they resolve to the same server path; a real
// conflict is reported instead of picking one silently.
func (m Manifest) ResolveClientPath(localPath string, mounts MountSet) ClientPathResolution {
	resolution := ClientPathResolution{InputPath: localPath}
	candidateParts, err := parseClientPath(localPath)
	if err != nil {
		resolution.Status = "invalid"
		resolution.Error = err.Error()
		return resolution
	}
	if !candidateParts.absolute() {
		resolution.Status = "unmapped"
		resolution.Error = "client path is not absolute; it is not mapped through a project storage mount"
		return resolution
	}
	storages := map[string]Storage{}
	for _, storage := range m.Storage {
		storages[storage.Name] = storage
	}
	type match struct {
		root      clientPathParts
		rel       string
		server    string
		storage   string
		rootValue string
	}
	var matches []match
	for _, mount := range mounts.MountList() {
		rootParts, parseErr := parseClientPath(mount.LocalRoot)
		if parseErr != nil || !rootParts.absolute() {
			continue
		}
		if !clientSegmentsPrefix(rootParts, candidateParts) {
			continue
		}
		storage, ok := storages[mount.Storage]
		if !ok {
			resolution.Status = "invalid"
			resolution.Error = fmt.Sprintf("mount storage %q is not declared in the project manifest", mount.Storage)
			return resolution
		}
		relSegments := candidateParts.segments[len(rootParts.segments):]
		if len(relSegments) == 0 {
			resolution.Status = "unmapped"
			resolution.Error = fmt.Sprintf("client path %q names the local mount root, not a file", localPath)
			return resolution
		}
		rel := strings.Join(relSegments, "/")
		if _, cleanErr := CleanRel(rel); cleanErr != nil {
			resolution.Status = "invalid"
			resolution.Error = cleanErr.Error()
			return resolution
		}
		serverPath := path.Join(storage.ServerRoot, rel)
		if !strings.HasPrefix(serverPath, storage.ServerRoot+"/") {
			resolution.Status = "invalid"
			resolution.Error = fmt.Sprintf("path %q escapes storage root %s", rel, storage.ServerRoot)
			return resolution
		}
		matches = append(matches, match{
			root: rootParts, rel: rel, server: serverPath, storage: mount.Storage,
			rootValue: joinClientSegments(rootParts, nil),
		})
	}
	if len(matches) == 0 {
		resolution.Status = "unmapped"
		return resolution
	}
	// All matching mounts that contain the path must describe the same server
	// location. Equal local roots for different storages, and inconsistent
	// nested mappings, are conflicts rather than arbitrary precedence.
	first := matches[0]
	firstServerKey := ServerPathKey(first.server)
	for _, other := range matches[1:] {
		if ServerPathKey(other.server) != firstServerKey {
			resolution.Status = "conflict"
			resolution.Error = fmt.Sprintf("client path %q maps ambiguously to %s (%s) and %s (%s)", localPath, first.storage, first.server, other.storage, other.server)
			return resolution
		}
	}
	// Choose the most specific root, but only after proving consistency above.
	chosen := first
	for _, candidate := range matches[1:] {
		if len(candidate.root.segments) > len(chosen.root.segments) ||
			(len(candidate.root.segments) == len(chosen.root.segments) && len(candidate.rootValue) > len(chosen.rootValue)) {
			chosen = candidate
		}
	}
	resolution.Storage = chosen.storage
	resolution.RelativePath = chosen.rel
	resolution.ServerPath = chosen.server
	resolution.LocalPath = joinClientSegments(chosen.root, strings.Split(chosen.rel, "/"))
	resolution.Mapped = true
	resolution.Status = "mapped"
	return resolution
}

// ResolvePodPath maps an absolute SAS-side / Pod path back to the matching
// project storage root (longest segment prefix) and, when configured, to the
// client mount path. It never guesses /pubdata or maps a path outside all
// declared storage roots.
func (m Manifest) ResolvePodPath(serverPath string, mounts MountSet) ClientPathResolution {
	resolution := ClientPathResolution{InputPath: serverPath}
	trimmed := strings.TrimSpace(serverPath)
	if trimmed == "" {
		resolution.Status = "invalid"
		resolution.Error = "Pod path is empty"
		return resolution
	}
	if strings.Contains(trimmed, "\x00") || !strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, `\`) {
		resolution.Status = "invalid"
		resolution.Error = fmt.Sprintf("Pod path %q must be an absolute forward-slash path", serverPath)
		return resolution
	}
	cleanedServer := path.Clean(trimmed)
	serverParts := splitClientSegments(strings.TrimPrefix(cleanedServer, "/"), false)
	bestIndex := -1
	bestSegments := -1
	var bestStorage Storage
	for _, storage := range m.Storage {
		root := path.Clean(strings.TrimSpace(storage.ServerRoot))
		if root == "." || !strings.HasPrefix(root, "/") {
			continue
		}
		rootParts := splitClientSegments(strings.TrimPrefix(root, "/"), false)
		if len(rootParts) > len(serverParts) {
			continue
		}
		match := true
		for index := range rootParts {
			if rootParts[index] != serverParts[index] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		switch {
		case len(rootParts) > bestSegments:
			bestStorage = storage
			bestSegments = len(rootParts)
			bestIndex = len(rootParts)
		case len(rootParts) == bestSegments && storage.Name != bestStorage.Name:
			resolution.Status = "conflict"
			resolution.Error = fmt.Sprintf("Pod path %q matches multiple storage roots (%s and %s)", serverPath, bestStorage.Name, storage.Name)
			return resolution
		}
	}
	if bestIndex < 0 {
		resolution.Status = "unmapped"
		resolution.Error = fmt.Sprintf("Pod path %q is outside every declared project storage root", serverPath)
		return resolution
	}
	if bestIndex >= len(serverParts) {
		resolution.Status = "unmapped"
		resolution.Error = fmt.Sprintf("Pod path %q names the storage root, not a file", serverPath)
		return resolution
	}
	relSegments := serverParts[bestIndex:]
	rel := strings.Join(relSegments, "/")
	cleanedRel, err := CleanRel(rel)
	if err != nil {
		resolution.Status = "invalid"
		resolution.Error = err.Error()
		return resolution
	}
	resolution.Storage = bestStorage.Name
	resolution.RelativePath = cleanedRel
	resolution.ServerPath = path.Join(bestStorage.ServerRoot, cleanedRel)
	if root, mapped := mounts.Lookup(bestStorage.Name); mapped {
		local, joinErr := JoinClientPath(root, cleanedRel)
		if joinErr != nil {
			resolution.Status = "invalid"
			resolution.Error = joinErr.Error()
			return resolution
		}
		resolution.LocalPath = local
		resolution.Mapped = true
		resolution.Status = "mapped"
		return resolution
	}
	resolution.Status = "unmapped"
	return resolution
}
