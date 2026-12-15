package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverCSVRowFree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "visits.csv")
	if err := os.WriteFile(path, []byte("subject_id,visit,value\nS001,V1,12.4\nS001,V2,\nS002,V1,9.8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := DiscoverLocal("csv", path)
	if result.Status != "observed" || result.RowCount != 3 || result.ColumnCount != 3 {
		t.Fatalf("discovery = %#v", result)
	}
	if result.Columns[0].Name != "subject_id" || result.Columns[0].Type != "string" {
		t.Fatalf("column 0 = %#v", result.Columns[0])
	}
	if result.Columns[2].Name != "value" || result.Columns[2].Type != "numeric" || result.Columns[2].Missing != 1 {
		t.Fatalf("column 2 = %#v", result.Columns[2])
	}
}

func TestDiscoverXLSXRowFree(t *testing.T) {
	result := DiscoverLocal("xlsx", filepath.Join("..", "..", "examples", "raw", "demographics_2026-01-01.xlsx"))
	if result.Status != "observed" || result.RowCount != 4 || result.ColumnCount != 3 {
		t.Fatalf("discovery = %#v", result)
	}
	if len(result.Columns) != 3 || result.Columns[0].Name != "subject_id" || result.Columns[2].Name != "age" || result.Columns[2].Type != "numeric" {
		t.Fatalf("columns = %#v", result.Columns)
	}
	if result.Columns[0].Missing != 0 || result.Columns[1].Missing != 0 {
		t.Fatalf("missing counts = %#v", result.Columns)
	}
}

func TestDiscoverUncheckableFormatsAndMissingFiles(t *testing.T) {
	dir := t.TempDir()
	sasFile := filepath.Join(dir, "raw.sas7bdat")
	if err := os.WriteFile(sasFile, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := DiscoverLocal("sas7bdat", sasFile); result.Status != "uncheckable" || !strings.Contains(result.Reason, "authorized SAS probe") {
		t.Fatalf("sas7bdat discovery = %#v", result)
	}
	if result := DiscoverLocal("csv", filepath.Join(dir, "missing.csv")); result.Status != "missing" {
		t.Fatalf("missing discovery = %#v", result)
	}
}

func TestFindPathConflictsNestedRootsAliasesAndPrefixes(t *testing.T) {
	manifest := Manifest{Storage: []Storage{
		{Name: "shared", ServerRoot: "/pubdata/project/demo"},
		{Name: "tfl", ServerRoot: "/pubdata/project/demo/tfl"},
	}}
	mounts := NewMountSet(nil)
	sharedOut := Location{Storage: "shared", Path: "tfl/out/x.pdf", ServerPath: "/pubdata/project/demo/tfl/out/x.pdf"}
	tflOut := Location{Storage: "tfl", Path: "out/x.pdf", ServerPath: "/pubdata/project/demo/tfl/out/x.pdf"}
	if sharedOut.ServerPath != tflOut.ServerPath {
		t.Fatal("test setup did not alias the server path")
	}
	conflicts := FindPathConflicts([]PathEntry{
		{Kind: "output", Owner: "a", Storage: "shared", Path: sharedOut.Path, ServerPath: sharedOut.ServerPath, Writer: true},
		{Kind: "output", Owner: "b", Storage: "tfl", Path: tflOut.Path, ServerPath: tflOut.ServerPath, Writer: true},
	})
	if len(conflicts) == 0 || conflicts[0].Kind != "duplicate-writer" {
		t.Fatalf("nested-root conflicts = %#v", conflicts)
	}

	prefix := FindPathConflicts([]PathEntry{
		{Kind: "output", Owner: "dir", ServerPath: "/pubdata/project/demo/out/file", Writer: true},
		{Kind: "output", Owner: "child", ServerPath: "/pubdata/project/demo/out/file/child.pdf", Writer: true},
	})
	if len(prefix) == 0 || prefix[0].Kind != "prefix" {
		t.Fatalf("prefix conflicts = %#v", prefix)
	}
	readers := FindPathConflicts([]PathEntry{
		{Kind: "input", Owner: "a", ServerPath: "/pubdata/project/demo/raw/a.csv"},
		{Kind: "input", Owner: "b", ServerPath: "/pubdata/project/demo/RAW/A.CSV"},
	})
	if len(readers) != 0 {
		t.Fatalf("multiple readers must be allowed, got %#v", readers)
	}

	aliasRoot := t.TempDir()
	aliasMounts := NewMountSet([]Mount{
		{Storage: "shared", LocalRoot: aliasRoot},
		{Storage: "tfl", LocalRoot: filepath.Join(aliasRoot, "tfl")},
	})
	m1, _ := manifest.Resolve("shared", "tfl/out/x.pdf", aliasMounts)
	m2, _ := manifest.Resolve("tfl", "out/x.pdf", aliasMounts)
	if m1.LocalPath == "" || m1.LocalPath != m2.LocalPath {
		t.Fatalf("local alias setup = %q vs %q", m1.LocalPath, m2.LocalPath)
	}
	// Distinct server paths that a client mapping aliases to one local file
	// must also be rejected when both are writers.
	localAlias := FindPathConflicts([]PathEntry{
		{Kind: "output", Owner: "a", Storage: "shared", ServerPath: "/pubdata/project/other/out/x.pdf", LocalPath: m1.LocalPath, LocalMapped: true, Writer: true},
		{Kind: "output", Owner: "b", Storage: "tfl", ServerPath: "/pubdata/project/demo/tfl/out/x.pdf", LocalPath: m2.LocalPath, LocalMapped: true, Writer: true},
	})
	if len(localAlias) == 0 {
		t.Fatalf("local alias collision was not detected")
	}
	if _, err := manifest.Resolve("shared", "x", mounts); err != nil {
		t.Fatalf("resolve: %v", err)
	}
}
