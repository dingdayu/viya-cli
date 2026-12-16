package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testClientPathManifest(t *testing.T) Manifest {
	t.Helper()
	manifest, issues, err := Parse("project.yaml", []byte(`kind: clinical-project
version: 1
name: path-probe
storage:
  - name: shared
    serverRoot: /pubdata/project/cm 000/study+α
  - name: tfl
    serverRoot: /pubdata/project/cm 000/study+α/tfl
`))
	if err != nil || HasErrors(issues) {
		t.Fatalf("parse manifest: %v %v", err, issues)
	}
	return manifest
}

func TestResolveClientPathCrossPlatformSegments(t *testing.T) {
	manifest := testClientPathManifest(t)
	cases := []struct {
		name       string
		mounts     []Mount
		localPath  string
		wantStatus string
		wantServer string
		wantRel    string
	}{
		{
			name:       "windows-drive-spaces-plus-unicode",
			mounts:     []Mount{{Storage: "shared", LocalRoot: `K:\Project\cm 000`}, {Storage: "tfl", LocalRoot: `K:\Project\cm 000\tfl`}},
			localPath:  `k:\project\CM 000\sas\a b+é.sas`,
			wantStatus: "mapped",
			wantServer: "/pubdata/project/cm 000/study+α/sas/a b+é.sas",
			wantRel:    "sas/a b+é.sas",
		},
		{
			name:       "nested-storage-root-longest-match",
			mounts:     []Mount{{Storage: "shared", LocalRoot: "K:/Project/cm 000"}, {Storage: "tfl", LocalRoot: "K:/Project/cm 000/tfl"}},
			localPath:  "K:/Project/cm 000/TFL/out/a b.pdf",
			wantStatus: "mapped",
			wantServer: "/pubdata/project/cm 000/study+α/tfl/out/a b.pdf",
			wantRel:    "out/a b.pdf",
		},
		{
			name:       "unc-share",
			mounts:     []Mount{{Storage: "shared", LocalRoot: `\\fileserver\share\project`}},
			localPath:  `\\FILESERVER\Share\project\sas\a+b.sas`,
			wantStatus: "mapped",
			wantServer: "/pubdata/project/cm 000/study+α/sas/a+b.sas",
			wantRel:    "sas/a+b.sas",
		},
		{
			name:       "linux-nfs",
			mounts:     []Mount{{Storage: "shared", LocalRoot: "/mnt/sas/cm 000"}},
			localPath:  "/mnt/sas/cm 000/sas/a+é b.sas",
			wantStatus: "mapped",
			wantServer: "/pubdata/project/cm 000/study+α/sas/a+é b.sas",
			wantRel:    "sas/a+é b.sas",
		},
		{
			name:       "boundary-sibling-is-not-inside",
			mounts:     []Mount{{Storage: "shared", LocalRoot: "/mnt/sas/cm 000"}},
			localPath:  "/mnt/sas/cm 0002/sas/a.sas",
			wantStatus: "unmapped",
		},
		{
			name:       "no-mount-never-guesses-pubdata",
			mounts:     nil,
			localPath:  "/pubdata/project/cm 000/study+α/sas/a.sas",
			wantStatus: "unmapped",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mounts := NewMountSet(tc.mounts)
			if errs := mounts.Issues(); len(errs) > 0 {
				t.Fatalf("mount issues: %v", errs)
			}
			resolution := manifest.ResolveClientPath(tc.localPath, mounts)
			if resolution.Status != tc.wantStatus {
				t.Fatalf("resolution = %+v, want status %s", resolution, tc.wantStatus)
			}
			if tc.wantStatus == "mapped" {
				if resolution.ServerPath != tc.wantServer || resolution.RelativePath != tc.wantRel || !resolution.Mapped {
					t.Fatalf("resolution = %+v, want server %q rel %q", resolution, tc.wantServer, tc.wantRel)
				}
				if strings.Contains(resolution.Error, "/pubdata/project") && resolution.Storage == "" {
					t.Fatalf("unexpected guess: %+v", resolution)
				}
			} else if resolution.LocalPath != "" || resolution.ServerPath != "" {
				t.Fatalf("unmapped path produced server/local mapping: %+v", resolution)
			}
		})
	}
}

func TestResolveClientPathConflictAndBoundary(t *testing.T) {
	manifest := testClientPathManifest(t)
	conflictMounts := NewMountSet([]Mount{
		{Storage: "shared", LocalRoot: "/mnt/alias"},
		{Storage: "tfl", LocalRoot: "/mnt/alias"},
	})
	resolution := manifest.ResolveClientPath("/mnt/alias/out/a.pdf", conflictMounts)
	if resolution.Status != "conflict" || !strings.Contains(resolution.Error, "ambiguously") {
		t.Fatalf("conflict resolution = %+v", resolution)
	}
	if rel, ok, err := ClientPathWithin("/mnt/root", "/mnt/root2/a"); err != nil || ok || rel != "" {
		t.Fatalf("boundary ClientPathWithin = %q, %t, %v; want not within", rel, ok, err)
	}
	if rel, ok, err := ClientPathWithin(`K:\Root`, `k:\root\dir\a.sas`); err != nil || !ok || rel != "dir/a.sas" {
		t.Fatalf("windows ClientPathWithin = %q, %t, %v", rel, ok, err)
	}
	if _, err := JoinClientPath(`K:\Root`, "../escape.sas"); err == nil {
		t.Fatal("JoinClientPath accepted an escaping relative path")
	}
}

func TestResolvePodPathLongestRootAndMount(t *testing.T) {
	manifest := testClientPathManifest(t)
	mounts := NewMountSet([]Mount{
		{Storage: "shared", LocalRoot: "/mnt/project"},
		{Storage: "tfl", LocalRoot: "/mnt/project/tfl"},
	})
	resolution := manifest.ResolvePodPath("/pubdata/project/cm 000/study+α/tfl/out/a b+é.pdf", mounts)
	if resolution.Status != "mapped" || resolution.Storage != "tfl" ||
		resolution.RelativePath != "out/a b+é.pdf" ||
		resolution.LocalPath != "/mnt/project/tfl/out/a b+é.pdf" {
		t.Fatalf("pod resolution = %+v", resolution)
	}
	outside := manifest.ResolvePodPath("/pubdata/other/a.pdf", mounts)
	if outside.Status != "unmapped" || outside.Mapped || outside.LocalPath != "" {
		t.Fatalf("outside pod path = %+v", outside)
	}
	unmapped := manifest.ResolvePodPath("/pubdata/project/cm 000/study+α/sas/a.sas", NewMountSet(nil))
	if unmapped.Status != "unmapped" || unmapped.Mapped || unmapped.LocalPath != "" || unmapped.ServerPath == "" {
		t.Fatalf("unmapped pod path = %+v", unmapped)
	}
}

func TestClientPathSymlinkBoundaryStillEnforced(t *testing.T) {
	manifest := testClientPathManifest(t)
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "outside.sas")
	if err := os.WriteFile(target, []byte("data _null_; run;"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.sas")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	mounts := NewMountSet([]Mount{{Storage: "shared", LocalRoot: root}})
	location, err := manifest.Resolve("shared", "link.sas", mounts)
	if err != nil {
		t.Fatal(err)
	}
	if location.LocalError == "" {
		t.Fatalf("escaping symlink accepted: %+v", location)
	}
	if _, err := VerifyLocal(location, root); err == nil {
		t.Fatal("VerifyLocal accepted escaping symlink")
	}
}
