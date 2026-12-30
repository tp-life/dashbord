// 本机和模拟远端均在临时目录中核对运行数据迁移、共享文件备份以及关联的版本链接。
package deployer

import (
	"context"
	"dashbord/modules/deploy/records"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/deploy/model"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// fakeRemoteTarget wraps LocalClient with IsLocal()=false so unit tests exercise the exact remote
// SSH/sudo POSIX shell pipelines (preserveRuntimeFilesRemote, ProbeTargetSharedState, and syncSharedPathsRemote).
type fakeRemoteTarget struct {
	*sshkit.LocalClient
}

func (f *fakeRemoteTarget) IsLocal() bool { return false }

// RunSudo / RunSudoStream run the remote scripts as the current user: every path these tests touch
// lives under t.TempDir(), so escalation is unnecessary and real sudo would require a password.
func (f *fakeRemoteTarget) RunSudo(script string) (string, error) { return f.Run(script) }

func (f *fakeRemoteTarget) RunSudoStream(ctx context.Context, script string, onLine func(line string)) (string, error) {
	var out strings.Builder
	err := f.RunStream(ctx, script, func(line string) {
		out.WriteString(line)
		out.WriteByte('\n')
		if onLine != nil {
			onLine(line)
		}
	})
	return out.String(), err
}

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

			var target sshkit.Target = sshkit.NewLocalClient(&model.Host{ID: model.LocalHostID, Username: "root"})
			if tc.remote {
				target = &fakeRemoteTarget{LocalClient: sshkit.NewLocalClient(&model.Host{ID: "host-1", Username: "root"})}
			}

			eng := &Engine{ArtifactsDir: artDir}
			dep := &deploymodel.Deployment{
				ID:          "dep-1",
				HostID:      model.LocalHostID,
				RemoteDir:   depDir,
				ProcessMode: "process",
			}
			if tc.remote {
				dep.HostID = "host-1"
				dep.ProcessMode = "systemd"
			}
			proj := &records.Project{ID: "proj-1", Slug: "demo", KeepReleases: 2}

			// Build v1 archive: server + static/old.js + seed data/app.db
			mustWriteFile(t, filepath.Join(srcV1, "server"), "binary-v1")
			mustWriteFile(t, filepath.Join(srcV1, "static", "old.js"), "console.log('old')")
			mustWriteFile(t, filepath.Join(srcV1, "data", "app.db"), "seed-db-v1")

			art1Path := filepath.Join(artDir, "v1.tar.gz")
			manifest1, _, err := PackMappingsToTarGz(srcV1, []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}, nil, art1Path)
			if err != nil {
				t.Fatalf("PackMappingsToTarGz v1: %v", err)
			}
			st1, _ := os.Stat(art1Path)
			art1 := &deploymodel.Artifact{ID: "a1", Version: "v1", FilePath: art1Path, SizeBytes: st1.Size(), Manifest: manifest1}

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
			mustWriteFile(t, filepath.Join(srcV2, "server"), "binary-v2")
			mustWriteFile(t, filepath.Join(srcV2, "static", "new.js"), "console.log('new')")
			mustWriteFile(t, filepath.Join(srcV2, "data", "app.db"), "seed-db-v1")
			mustWriteFile(t, filepath.Join(srcV2, "uploads", "2026", "avatar.png"), "local-dev-dummy")

			art2Path := filepath.Join(artDir, "v2.tar.gz")
			manifest2, _, err := PackMappingsToTarGz(srcV2, []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}, nil, art2Path)
			if err != nil {
				t.Fatalf("PackMappingsToTarGz v2: %v", err)
			}
			st2, _ := os.Stat(art2Path)
			art2 := &deploymodel.Artifact{ID: "a2", Version: "v2", FilePath: art2Path, SizeBytes: st2.Size(), Manifest: manifest2}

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
			if err := eng.preserveRuntimeFiles(ctx, target, proj, dep, curManifest, v1Manifest, v1TargetDir, nil); err != nil {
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

			relV1 := filepath.Join(depDir, "releases", "rel-v1")
			mustWriteFile(t, filepath.Join(relV1, "uploads", "existing.png"), "precious-user-upload")
			if err := os.Symlink(relV1, filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			relV2 := filepath.Join(depDir, "releases", "rel-v2")
			mustWriteFile(t, filepath.Join(relV2, "uploads", "existing.png"), "repo-placeholder-do-not-overwrite")
			mustWriteFile(t, filepath.Join(relV2, "uploads", "default.png"), "initial-default-avatar")

			var target sshkit.Target = sshkit.NewLocalClient(&model.Host{ID: model.LocalHostID, Username: "root"})
			dep := &deploymodel.Deployment{
				ID:          "dep-shared",
				HostID:      model.LocalHostID,
				RemoteDir:   depDir,
				ProcessMode: "process",
				SharedDirs:  []string{"./uploads/", "public/files", "uploads"},
			}
			if tc.remote {
				target = &fakeRemoteTarget{LocalClient: sshkit.NewLocalClient(&model.Host{ID: "host-1", Username: "root"})}
				dep.HostID = "host-1"
				dep.ProcessMode = "systemd"
			}

			eng := &Engine{}
			if err := eng.syncSharedDirs(target, dep, "rel-v2", true, nil); err != nil {
				t.Fatalf("syncSharedDirs: %v", err)
			}

			lstat, err := os.Lstat(filepath.Join(relV2, "uploads"))
			if err != nil {
				t.Fatalf("Lstat rel-v2/uploads: %v", err)
			}
			if lstat.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("expected rel-v2/uploads to be a symlink, got mode %v", lstat.Mode())
			}

			assertFileContent(t, filepath.Join(depDir, "shared", "uploads", "existing.png"), "precious-user-upload")
			assertFileContent(t, filepath.Join(relV2, "uploads", "existing.png"), "precious-user-upload")
			assertFileContent(t, filepath.Join(relV2, "uploads", "default.png"), "initial-default-avatar")
		})
	}
}

// TestSeedOnceAndProtectedConfigLifecycleLocalAndRemote 接收 t（*testing.T，独立临时目录），无返回值。
// 三次发布分别覆盖首次初始化、默认保留和显式替换，任一端的保护或备份与预期不符时失败。
func TestSeedOnceAndProtectedConfigLifecycleLocalAndRemote(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remote bool
	}{
		{name: "local_fast_path", remote: false},
		{name: "remote_posix_shell_path", remote: true},
	} {
		// 接收 t（*testing.T，单端子测试），无返回值。每端独占归档和现场，任一阶段备份或版本内容不符即失败。
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			depDir := filepath.Join(root, "app")
			srcDir := filepath.Join(root, "project")
			artDir := filepath.Join(root, "artifacts")
			for _, d := range []string{depDir, srcDir, artDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			var target sshkit.Target = sshkit.NewLocalClient(&model.Host{ID: model.LocalHostID, Username: "root"})
			if tc.remote {
				target = &fakeRemoteTarget{LocalClient: sshkit.NewLocalClient(&model.Host{ID: "host-1", Username: "root"})}
			}

			proj := &records.Project{
				ID:       "proj-lifecycle",
				Slug:     "lifecycle",
				LocalDir: srcDir,
				SharedPaths: []deploymodel.SharedPathRule{
					{Path: "uploads", Mode: deploymodel.SharedModeSeedOnce},
					{Path: "config.yaml", Mode: deploymodel.SharedModeProtectedConfig},
				},
			}
			dep := &deploymodel.Deployment{
				ID:          "dep-lifecycle",
				ProjectID:   proj.ID,
				HostID:      model.LocalHostID,
				RemoteDir:   depDir,
				ProcessMode: "process",
			}
			if tc.remote {
				dep.HostID = "host-1"
				dep.ProcessMode = "systemd"
			}

			rules := deploystore.EffectiveSharedPaths(proj, dep)
			eng := &Engine{ArtifactsDir: artDir}
			ctx := context.Background()

			// --- 1st Deploy: Neither uploads/ nor config.yaml exists on target yet ---
			mustWriteFile(t, filepath.Join(srcDir, "server"), "v1-bin")
			mustWriteFile(t, filepath.Join(srcDir, "uploads", "welcome.png"), "seed-welcome-v1")
			mustWriteFile(t, filepath.Join(srcDir, "config.yaml"), "port: 8080\nenv: initial\n")

			stBefore1 := ProbeTargetSharedState(target, dep, rules)
			if stBefore1.Initialized["uploads"] || stBefore1.Initialized["config.yaml"] {
				t.Fatalf("expected target to be uninitialized before 1st deploy: %+v", stBefore1)
			}
			ignores1 := ComputePrePackExtraIgnores(rules, stBefore1, DeployOptions{})
			if len(ignores1) != 0 {
				t.Fatalf("expected zero pre-pack ignores on 1st deploy, got %v", ignores1)
			}

			art1Path := filepath.Join(artDir, "v1.tar.gz")
			manifest1, _, err := PackMappingsToTarGz(srcDir, []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}, ignores1, art1Path)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := manifest1["uploads/welcome.png"]; !ok {
				t.Fatalf("1st deploy archive must pack uploads/welcome.png")
			}
			if _, ok := manifest1["config.yaml"]; !ok {
				t.Fatalf("1st deploy archive must pack config.yaml")
			}
			a1Info, _ := os.Stat(art1Path)
			art1 := &deploymodel.Artifact{ID: "a1", Version: "v1", FilePath: art1Path, SizeBytes: a1Info.Size(), Manifest: manifest1}

			if err := eng.transferAndExtract(ctx, target, dep, proj, art1, "rel-v1", true, nil); err != nil {
				t.Fatalf("transferAndExtract v1: %v", err)
			}
			if err := eng.syncSharedPaths(target, proj, dep, "rel-v1", true, SharedSyncOptions{}, nil, nil); err != nil {
				t.Fatalf("syncSharedPaths v1: %v", err)
			}
			if err := os.Symlink(filepath.Join(depDir, "releases", "rel-v1"), filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			assertFileContent(t, filepath.Join(depDir, "shared", "uploads", "welcome.png"), "seed-welcome-v1")
			assertFileContent(t, filepath.Join(depDir, "shared", "config.yaml"), "port: 8080\nenv: initial\n")
			assertFileContent(t, filepath.Join(depDir, "current", "config.yaml"), "port: 8080\nenv: initial\n")

			// Simulate production changes on target + local edits in dev workspace:
			mustWriteFile(t, filepath.Join(depDir, "shared", "config.yaml"), "port: 9090\nenv: production-tuned\n")
			mustWriteFile(t, filepath.Join(depDir, "shared", "uploads", "user-photo.jpg"), "prod-user-photo")

			mustWriteFile(t, filepath.Join(srcDir, "server"), "v2-bin")
			mustWriteFile(t, filepath.Join(srcDir, "uploads", "welcome.png"), "modified-local-seed-should-skip")
			mustWriteFile(t, filepath.Join(srcDir, "config.yaml"), "port: 3000\nenv: new-local-feature\n")

			// --- 2nd Deploy (Default): Skip packing uploads/ and config.yaml, preserve production config ---
			stBefore2 := ProbeTargetSharedState(target, dep, rules)
			if !stBefore2.Initialized["uploads"] || !stBefore2.Initialized["config.yaml"] {
				t.Fatalf("expected both paths initialized before 2nd deploy: %+v", stBefore2)
			}
			if stBefore2.FileSHA256["config.yaml"] == "" {
				t.Fatalf("expected remote config.yaml SHA-256 to be probed")
			}
			ignores2 := ComputePrePackExtraIgnores(rules, stBefore2, DeployOptions{})
			if len(ignores2) != 2 {
				t.Fatalf("expected 2 pre-pack ignores on 2nd deploy, got %v", ignores2)
			}

			art2Path := filepath.Join(artDir, "v2.tar.gz")
			manifest2, _, err := PackMappingsToTarGz(srcDir, []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}, ignores2, art2Path)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := manifest2["uploads/welcome.png"]; ok {
				t.Fatalf("2nd deploy must NOT pack already-initialized seed_once directory uploads/")
			}
			if _, ok := manifest2["config.yaml"]; ok {
				t.Fatalf("2nd deploy must NOT pack protected_config when OverrideConfigs is not checked")
			}
			a2Info, _ := os.Stat(art2Path)
			art2 := &deploymodel.Artifact{ID: "a2", Version: "v2", FilePath: art2Path, SizeBytes: a2Info.Size(), Manifest: manifest2}

			if err := eng.transferAndExtract(ctx, target, dep, proj, art2, "rel-v2", true, nil); err != nil {
				t.Fatalf("transferAndExtract v2: %v", err)
			}
			if err := eng.syncSharedPaths(target, proj, dep, "rel-v2", true, SharedSyncOptions{}, nil, nil); err != nil {
				t.Fatalf("syncSharedPaths v2: %v", err)
			}
			_ = os.Remove(filepath.Join(depDir, "current"))
			if err := os.Symlink(filepath.Join(depDir, "releases", "rel-v2"), filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			assertFileContent(t, filepath.Join(depDir, "current", "server"), "v2-bin")
			assertFileContent(t, filepath.Join(depDir, "current", "config.yaml"), "port: 9090\nenv: production-tuned\n")
			assertFileContent(t, filepath.Join(depDir, "current", "uploads", "user-photo.jpg"), "prod-user-photo")
			assertFileContent(t, filepath.Join(depDir, "current", "uploads", "welcome.png"), "seed-welcome-v1")

			// --- 3rd Deploy (Explicit OverrideConfigs=["config.yaml"]): Back up .bak and overwrite config.yaml ---
			opts3 := DeployOptions{OverrideConfigs: []string{"config.yaml"}}
			stBefore3 := ProbeTargetSharedState(target, dep, rules)
			ignores3 := ComputePrePackExtraIgnores(rules, stBefore3, opts3)
			if len(ignores3) != 1 || ignores3[0] != "uploads" {
				t.Fatalf("expected only uploads to be ignored when config.yaml is in OverrideConfigs, got %v", ignores3)
			}

			art3Path := filepath.Join(artDir, "v3.tar.gz")
			manifest3, _, err := PackMappingsToTarGz(srcDir, []deploymodel.ArtifactMapping{{Source: ".", Target: "."}}, ignores3, art3Path)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := manifest3["config.yaml"]; !ok {
				t.Fatalf("3rd deploy must pack config.yaml when OverrideConfigs includes it")
			}
			a3Info, _ := os.Stat(art3Path)
			art3 := &deploymodel.Artifact{ID: "a3", Version: "v3", FilePath: art3Path, SizeBytes: a3Info.Size(), Manifest: manifest3}

			if err := eng.transferAndExtract(ctx, target, dep, proj, art3, "rel-v3", true, nil); err != nil {
				t.Fatalf("transferAndExtract v3: %v", err)
			}
			// 显式替换需要与执行器一样创建私有现场，测试结束仅删除本次的临时副本。
			checkpoint, err := startConfigCheckpoint(target, depDir)
			if err != nil {
				t.Fatal(err)
			}
			// 清理回调无参数、无返回值，私有现场残留时向当前子测试报告错误。
			t.Cleanup(func() {
				if err := checkpoint.cleanup(); err != nil {
					t.Error(err)
				}
			})
			if err := eng.syncSharedPaths(target, proj, dep, "rel-v3", true, SharedSyncOptions{OverrideConfigs: opts3.OverrideConfigs}, checkpoint, nil); err != nil {
				t.Fatalf("syncSharedPaths v3: %v", err)
			}
			_ = os.Remove(filepath.Join(depDir, "current"))
			if err := os.Symlink(filepath.Join(depDir, "releases", "rel-v3"), filepath.Join(depDir, "current")); err != nil {
				t.Fatal(err)
			}

			assertFileContent(t, filepath.Join(depDir, "shared", "config.yaml.bak"), "port: 9090\nenv: production-tuned\n")
			assertFileContent(t, filepath.Join(depDir, "current", "config.yaml"), "port: 3000\nenv: new-local-feature\n")
			assertFileContent(t, filepath.Join(depDir, "current", "uploads", "user-photo.jpg"), "prod-user-photo")

			stAfter3 := ProbeTargetSharedState(target, dep, rules)
			if !stAfter3.HasBackup["config.yaml"] {
				t.Fatalf("expected HasBackup[config.yaml]=true after override")
			}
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
	got := deploymodel.NormalizeSharedDirs(in)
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
