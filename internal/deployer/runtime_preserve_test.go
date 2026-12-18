package deployer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

// fakeRemoteTarget wraps LocalClient with IsLocal()=false so unit tests exercise the exact remote
// SSH/sudo POSIX shell pipelines (preserveRuntimeFilesRemote and syncSharedDirs shell script).
type fakeRemoteTarget struct {
	*sshkit.LocalClient
}

func (f *fakeRemoteTarget) IsLocal() bool { return false }

func TestPreserveRuntimeFilesZeroConfigLocalAndRemote(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remote bool
	}{
		{name: "local_fast_path", remote: false},
		{name: "remote_posix_shell_path", remote: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			depDir := filepath.Join(root, "app")
			srcV1 := filepath.Join(root, "src-v1")
			srcV2 := filepath.Join(root, "src-v2")
			artDir := filepath.Join(root, "artifacts")
			for _, d := range []string{depDir, srcV1, srcV2, artDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			var target sshkit.Target = sshkit.NewLocalClient(&store.Host{ID: store.LocalHostID, Username: "root"})
			if tc.remote {
				target = &fakeRemoteTarget{LocalClient: sshkit.NewLocalClient(&store.Host{ID: "host-1", Username: "root"})}
			}

			eng := &Engine{ArtifactsDir: artDir}
			dep := &store.Deployment{
				ID:          "dep-1",
				HostID:      store.LocalHostID,
				RemoteDir:   depDir,
				ProcessMode: "process",
			}
			if tc.remote {
				dep.HostID = "host-1"
				dep.ProcessMode = "systemd"
			}
			proj := &store.Project{ID: "proj-1", Slug: "demo", KeepReleases: 2}

			// Build v1 archive: server + static/old.js + seed data/app.db
			mustWriteFile(t, filepath.Join(srcV1, "server"), "binary-v1")
			mustWriteFile(t, filepath.Join(srcV1, "static", "old.js"), "console.log('old')")
			mustWriteFile(t, filepath.Join(srcV1, "data", "app.db"), "seed-db-v1")

			art1Path := filepath.Join(artDir, "v1.tar.gz")
			manifest1, _, err := PackMappingsToTarGz(srcV1, []store.ArtifactMapping{{Source: ".", Target: "."}}, nil, art1Path)
			if err != nil {
				t.Fatalf("PackMappingsToTarGz v1: %v", err)
			}
			st1, _ := os.Stat(art1Path)
			art1 := &store.Artifact{ID: "a1", Version: "v1", FilePath: art1Path, SizeBytes: st1.Size(), Manifest: manifest1}

			ctx := context.Background()
			if err := eng.transferAndExtract(ctx, target, dep, proj, art1, "rel-v1", false, nil); err != nil {
				t.Fatalf("transferAndExtract v1: %v", err)
			}
			if err := os.Symlink(filepath.Join(depDir, "releases", "rel-v1"), filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			// Simulate files generated & mutated at runtime while v1 is serving requests:
			mustWriteFile(t, filepath.Join(depDir, "current", "uploads", "2026", "avatar.png"), "user-uploaded-image-1")
			mustWriteFile(t, filepath.Join(depDir, "current", "public", "uploads", "photo with space.jpg"), "photo-bytes-2")
			mustWriteFile(t, filepath.Join(depDir, "current", "data", "app.db"), "live-production-rows")

			// Build v2 archive:
			// - server updated to binary-v2
			// - static/old.js deleted, static/new.js added
			// - data/app.db still has untouched repo seed "seed-db-v1"
			// - developer even has a local test file at uploads/2026/avatar.png ("local-dev-dummy")
			mustWriteFile(t, filepath.Join(srcV2, "server"), "binary-v2")
			mustWriteFile(t, filepath.Join(srcV2, "static", "new.js"), "console.log('new')")
			mustWriteFile(t, filepath.Join(srcV2, "data", "app.db"), "seed-db-v1")
			mustWriteFile(t, filepath.Join(srcV2, "uploads", "2026", "avatar.png"), "local-dev-dummy")

			art2Path := filepath.Join(artDir, "v2.tar.gz")
			manifest2, _, err := PackMappingsToTarGz(srcV2, []store.ArtifactMapping{{Source: ".", Target: "."}}, nil, art2Path)
			if err != nil {
				t.Fatalf("PackMappingsToTarGz v2: %v", err)
			}
			st2, _ := os.Stat(art2Path)
			art2 := &store.Artifact{ID: "a2", Version: "v2", FilePath: art2Path, SizeBytes: st2.Size(), Manifest: manifest2}

			if err := eng.transferAndExtract(ctx, target, dep, proj, art2, "rel-v2", false, nil); err != nil {
				t.Fatalf("transferAndExtract v2: %v", err)
			}
			_ = os.Remove(filepath.Join(depDir, "current"))
			if err := os.Symlink(filepath.Join(depDir, "releases", "rel-v2"), filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			// Verify code updated & deleted asset removed:
			assertFileContent(t, filepath.Join(depDir, "current", "server"), "binary-v2")
			assertFileContent(t, filepath.Join(depDir, "current", "static", "new.js"), "console.log('new')")
			if _, err := os.Stat(filepath.Join(depDir, "current", "static", "old.js")); !os.IsNotExist(err) {
				t.Fatalf("removed build asset static/old.js should not be kept across releases")
			}

			// Verify runtime-created uploads and runtime-modified DB were neither deleted nor overwritten:
			assertFileContent(t, filepath.Join(depDir, "current", "uploads", "2026", "avatar.png"), "user-uploaded-image-1")
			assertFileContent(t, filepath.Join(depDir, "current", "public", "uploads", "photo with space.jpg"), "photo-bytes-2")
			assertFileContent(t, filepath.Join(depDir, "current", "data", "app.db"), "live-production-rows")

			// Simulate new upload during v2, then test Rollback preservation back to rel-v1:
			mustWriteFile(t, filepath.Join(depDir, "current", "uploads", "2026", "uploaded-in-v2.png"), "image-from-v2")
			curManifest := readTargetManifest(target, depDir, filepath.ToSlash(filepath.Join(depDir, "current", ".manifest.json")))
			v1TargetDir := filepath.ToSlash(filepath.Join(depDir, "releases", "rel-v1"))
			v1Manifest := readTargetManifest(target, depDir, v1TargetDir+"/.manifest.json")
			if err := eng.preserveRuntimeFiles(ctx, target, dep, curManifest, v1Manifest, v1TargetDir, nil); err != nil {
				t.Fatalf("preserveRuntimeFiles on rollback: %v", err)
			}
			_ = os.Remove(filepath.Join(depDir, "current"))
			if err := os.Symlink(filepath.Join(depDir, "releases", "rel-v1"), filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}
			assertFileContent(t, filepath.Join(depDir, "current", "server"), "binary-v1")
			assertFileContent(t, filepath.Join(depDir, "current", "uploads", "2026", "uploaded-in-v2.png"), "image-from-v2")
			assertFileContent(t, filepath.Join(depDir, "current", "uploads", "2026", "avatar.png"), "user-uploaded-image-1")
		})
	}
}

func TestSyncSharedDirsMigrationAndNoClobberLocalAndRemote(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remote bool
	}{
		{name: "local_fast_path", remote: false},
		{name: "remote_posix_shell_path", remote: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			depDir := filepath.Join(root, "app")

			// Simulate an existing deployment where `current/uploads` was a plain directory with user images:
			relV1 := filepath.Join(depDir, "releases", "rel-v1")
			mustWriteFile(t, filepath.Join(relV1, "uploads", "existing.png"), "precious-user-upload")
			if err := os.Symlink(relV1, filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			// Simulate a newly extracted release `rel-v2` whose build archive contained a conflicting
			// `uploads/existing.png` AND a new initial seed `uploads/default.png`:
			relV2 := filepath.Join(depDir, "releases", "rel-v2")
			mustWriteFile(t, filepath.Join(relV2, "uploads", "existing.png"), "repo-placeholder-do-not-overwrite")
			mustWriteFile(t, filepath.Join(relV2, "uploads", "default.png"), "initial-default-avatar")

			var target sshkit.Target = sshkit.NewLocalClient(&store.Host{ID: store.LocalHostID, Username: "root"})
			dep := &store.Deployment{
				ID:          "dep-shared",
				HostID:      store.LocalHostID,
				RemoteDir:   depDir,
				ProcessMode: "process",
				SharedDirs:  []string{"./uploads/", "public/files", "uploads"},
			}
			if tc.remote {
				target = &fakeRemoteTarget{LocalClient: sshkit.NewLocalClient(&store.Host{ID: "host-1", Username: "root"})}
				dep.HostID = "host-1"
				dep.ProcessMode = "systemd"
			}

			eng := &Engine{}
			if err := eng.syncSharedDirs(target, dep, "rel-v2", true, nil); err != nil {
				t.Fatalf("syncSharedDirs: %v", err)
			}

			// Verify rel-v2/uploads is now a symlink to shared/uploads:
			lstat, err := os.Lstat(filepath.Join(relV2, "uploads"))
			if err != nil {
				t.Fatalf("Lstat rel-v2/uploads: %v", err)
			}
			if lstat.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("expected rel-v2/uploads to be a symlink, got mode %v", lstat.Mode())
			}

			// Existing runtime upload must NOT be overwritten, and missing default seed must be present:
			assertFileContent(t, filepath.Join(depDir, "shared", "uploads", "existing.png"), "precious-user-upload")
			assertFileContent(t, filepath.Join(relV2, "uploads", "existing.png"), "precious-user-upload")
			assertFileContent(t, filepath.Join(relV2, "uploads", "default.png"), "initial-default-avatar")
		})
	}
}

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertFileContent(t *testing.T, p, want string) {
	t.Helper()
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	if string(got) != want {
		t.Fatalf("%s content = %q, want %q", p, string(got), want)
	}
}

func TestNormalizeSharedDirs(t *testing.T) {
	in := []string{
		" ./uploads/ ",
		"uploads",
		"storage/uploads",
		"storage",
		"../outside",
		".",
		".env",
		".manifest.json",
		`public\avatars\`,
	}
	got := store.NormalizeSharedDirs(in)
	want := []string{"uploads", "storage", "public/avatars"}
	if len(got) != len(want) {
		t.Fatalf("NormalizeSharedDirs(%v) = %v, want %v", in, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("NormalizeSharedDirs[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
