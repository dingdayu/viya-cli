package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validManifest = `kind: clinical-project
version: 1
name: cmxxx-xxxxx
study:
  protocol: synthetic-001
  sap:
    document: docs/sap.pdf
    version: "3.0"
    sections: ["5.1"]
  tflVersion: "1.2"
storage:
  - name: shared
    serverRoot: /pubdata/project/cmxxx/xxxxx
  - name: tfl
    serverRoot: /pubdata/project/cmxxx/xxxxx/tfl
programs:
  - name: t-14-1-1
    storage: shared
    path: programs/t_14_1_1.sas
macros:
  - name: setup
    storage: shared
    path: macros/setup.sas
raw:
  - name: ae
    storage: shared
    path: raw/ae.sas7bdat
    snapshot: "2026-01-01"
    format: sas7bdat
tfl:
  - number: "14.1.1"
    title: Demographics
    shell: shells/t-14-1-1.pdf
    program: t-14-1-1
outputs:
  - name: t-14-1-1
    storage: tfl
    path: out/t-14-1-1.pdf
    format: pdf
runs:
  compute:
    contextName: SAS Job Execution compute context
    qc: errors
review:
  required: true
  independent: true
  denominatorSource: raw/ae.sas7bdat
`

func TestParseAndValidate(t *testing.T) {
	manifest, issues, err := Parse("project.yaml", []byte(validManifest))
	if err != nil {
		t.Fatal(err)
	}
	if HasErrors(issues) {
		t.Fatalf("valid manifest rejected: %v", issues)
	}
	if manifest.Study.SAP.Version != "3.0" || manifest.Storage[0].ServerRoot != "/pubdata/project/cmxxx/xxxxx" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
}

func TestUnknownMachineConfigRejected(t *testing.T) {
	for _, extra := range []string{
		"mount: K:/project\n",
		"storageMounts:\n  shared: /mnt/sas\n",
		"baseUrl: https://example.invalid\n",
		"accessToken: secret\n",
		"localRoot: /mnt/sas\n",
	} {
		content := validManifest + extra
		_, _, err := Parse("project.yaml", []byte(content))
		if err == nil {
			t.Fatalf("machine configuration %q must not be accepted in a project manifest", extra)
		}
	}
}

func TestValidateStorageAndReferences(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"kind", strings.Replace(validManifest, "kind: clinical-project", "kind: workflow", 1), "kind must be"},
		{"version", strings.Replace(validManifest, "version: 1", "version: 2", 1), "unsupported project version"},
		{"relative root", strings.Replace(validManifest, "serverRoot: /pubdata/project/cmxxx/xxxxx", "serverRoot: pubdata/project", 1), "absolute POSIX path"},
		{"backslash root", strings.Replace(validManifest, "serverRoot: /pubdata/project/cmxxx/xxxxx", `serverRoot: \pubdata\project`, 1), "forward slashes"},
		{"duplicate storage", strings.Replace(validManifest, "  - name: tfl\n    serverRoot: /pubdata/project/cmxxx/xxxxx/tfl\n", "  - name: tfl\n    serverRoot: /pubdata/project/cmxxx/xxxxx/tfl\n  - name: shared\n    serverRoot: /other\n", 1), "duplicate storage"},
		{"unknown storage", strings.Replace(validManifest, "storage: shared\n    path: programs", "storage: missing\n    path: programs", 1), `unknown storage "missing"`},
		{"absolute ref", strings.Replace(validManifest, "path: programs/t_14_1_1.sas", "path: /pubdata/x.sas", 1), "not absolute"},
		{"escape ref", strings.Replace(validManifest, "path: programs/t_14_1_1.sas", "path: ../x.sas", 1), "escapes"},
		{"unknown program", strings.Replace(validManifest, "program: t-14-1-1", "program: ghost", 1), `unknown program "ghost"`},
		{"invalid run qc", strings.Replace(validManifest, "qc: errors", "qc: sometimes", 1), "unsupported qc policy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, issues, err := Parse("project.yaml", []byte(tc.content))
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			found := false
			for _, issue := range issues {
				if strings.Contains(issue.Message, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("issues %v do not contain %q", issues, tc.want)
			}
		})
	}
}

func TestCleanRel(t *testing.T) {
	good := map[string]string{
		"programs/a.sas":  "programs/a.sas",
		`programs\a.sas`:  "programs/a.sas",
		"out/./table.pdf": "out/table.pdf",
		"out//table.pdf":  "out/table.pdf",
	}
	for input, want := range good {
		got, err := CleanRel(input)
		if err != nil || got != want {
			t.Fatalf("CleanRel(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	bad := []string{"", "/pubdata/a.sas", `C:\project\a.sas`, `\\server\share\a.sas`, "../a.sas", "a/../../b.sas", ".", "a/../b"}
	for _, input := range bad {
		if got, err := CleanRel(input); err == nil {
			t.Fatalf("CleanRel(%q) = %q, want error", input, got)
		}
	}
}

func TestResolveUnmappedNeverGuessesLocalPath(t *testing.T) {
	manifest, issues, err := Parse("project.yaml", []byte(validManifest))
	if err != nil || HasErrors(issues) {
		t.Fatalf("parse: %v %v", err, issues)
	}
	location, err := manifest.Resolve("shared", "programs/t_14_1_1.sas", NewMountSet(nil))
	if err != nil {
		t.Fatal(err)
	}
	if location.ServerPath != "/pubdata/project/cmxxx/xxxxx/programs/t_14_1_1.sas" {
		t.Fatalf("server path = %q", location.ServerPath)
	}
	if location.LocalMapped || location.LocalPath != "" || location.LocalExists {
		t.Fatalf("unmapped storage produced a local path: %+v", location)
	}
}

func TestResolveWithMountAndSymlinkBoundary(t *testing.T) {
	manifest, issues, err := Parse("project.yaml", []byte(validManifest))
	if err != nil || HasErrors(issues) {
		t.Fatalf("parse: %v %v", err, issues)
	}
	localRoot := t.TempDir()
	programDir := filepath.Join(localRoot, "programs")
	if err := os.MkdirAll(programDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(programDir, "t_14_1_1.sas"), []byte("data _null_; run;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mounts := NewMountSet([]Mount{{Storage: "shared", LocalRoot: localRoot}})
	if errs := mounts.Issues(); len(errs) > 0 {
		t.Fatalf("mount issues: %v", errs)
	}
	location, err := manifest.Resolve("shared", "programs/t_14_1_1.sas", mounts)
	if err != nil {
		t.Fatal(err)
	}
	if !location.LocalMapped || !location.LocalExists {
		t.Fatalf("expected a mapped, existing file: %+v", location)
	}
	if location.LocalPath != filepath.Join(programDir, "t_14_1_1.sas") {
		t.Fatalf("local path = %q", location.LocalPath)
	}
	digest, err := VerifyLocal(location, localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if digest.SHA256 == "" || digest.Bytes == 0 {
		t.Fatalf("digest = %+v", digest)
	}

	// A symlink inside the mount that points outside must not be treated as
	// project content.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.sas")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(programDir, "link.sas")
	if err := os.Symlink(outsideFile, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	linked, err := manifest.Resolve("shared", "programs/link.sas", mounts)
	if err != nil {
		t.Fatal(err)
	}
	if linked.LocalError == "" {
		t.Fatalf("escaping symlink was accepted: %+v", linked)
	}
	if _, err := VerifyLocal(linked, localRoot); err == nil {
		t.Fatal("VerifyLocal accepted an escaping symlink")
	}
}

func TestVerifyLocalRequiresMount(t *testing.T) {
	manifest, _, err := Parse("project.yaml", []byte(validManifest))
	if err != nil {
		t.Fatal(err)
	}
	location, err := manifest.Resolve("shared", "programs/t_14_1_1.sas", NewMountSet(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyLocal(location, t.TempDir()); err == nil {
		t.Fatal("VerifyLocal claimed bytes without a mount")
	}
}

func TestMountSetRejectsRelativeRootAndDuplicates(t *testing.T) {
	set := NewMountSet([]Mount{
		{Storage: "shared", LocalRoot: "relative/path"},
		{Storage: "tfl", LocalRoot: t.TempDir()},
		{Storage: "tfl", LocalRoot: t.TempDir()},
	})
	if len(set.Issues()) != 2 {
		t.Fatalf("issues = %v, want a relative-root and duplicate-root error", set.Issues())
	}
	if _, ok := set.Lookup("tfl"); ok {
		t.Fatal("conflicting mounts must not resolve")
	}
}

func TestCaseAliasStorageNameStaysDistinct(t *testing.T) {
	manifest, issues, err := Parse("project.yaml", []byte(validManifest))
	if err != nil || HasErrors(issues) {
		t.Fatalf("parse: %v %v", err, issues)
	}
	if _, err := manifest.Resolve("TFL", "out/a.pdf", NewMountSet(nil)); err == nil {
		t.Fatal("storage names are case-sensitive; uppercase alias must not resolve")
	}
	if location, err := manifest.Resolve("tfl", "out/a.pdf", NewMountSet(nil)); err != nil || location.ServerPath != "/pubdata/project/cmxxx/xxxxx/tfl/out/a.pdf" {
		t.Fatalf("resolve tfl = %+v, %v", location, err)
	}
}
