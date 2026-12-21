package deployer_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	projects "github.com/tp-life/dashbord/modules/projects"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/dashbord/modules/deploy/deployer"
	"github.com/tp-life/dashbord/modules/deploy/deploytest"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
)

func TestPackCrossFolderMappingsAndDeltaTarball(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	outDir := t.TempDir()

	// Project dirA with build output + ignored files
	_ = os.MkdirAll(filepath.Join(dirA, "dist"), 0o755)
	_ = os.MkdirAll(filepath.Join(dirA, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(dirA, "dist", "server"), []byte("binary-v1"), 0o755)
	_ = os.WriteFile(filepath.Join(dirA, ".git", "HEAD"), []byte("ref: main"), 0o644)

	// Separate folder dirB (e.g. frontend assets in another folder!)
	_ = os.WriteFile(filepath.Join(dirB, "index.html"), []byte("<html>v1</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "app.js"), []byte("console.log('unchanged')"), 0o644)

	fullTar := filepath.Join(outDir, "full.tar.gz")
	manifest, count, err := deployer.PackMappingsToTarGz(
		dirA,
		[]model.ArtifactMapping{
			{Source: "dist/server", Target: "server", Executable: true},
			{Source: dirB, Target: "public"},
		},
		[]string{".git", ".DS_Store"},
		fullTar,
	)
	if err != nil {
		t.Fatalf("PackMappingsToTarGz: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 files packed, got %d (%+v)", count, manifest)
	}
	for _, want := range []string{"server", "public/index.html", "public/app.js"} {
		if manifest[want] == "" {
			t.Fatalf("missing expected key %q in manifest: %+v", want, manifest)
		}
	}

	// Build a delta tarball with ONLY server changed
	deltaPath, err := deployer.BuildDeltaTarGz(fullTar, map[string]bool{"server": true}, manifest)
	if err != nil {
		t.Fatalf("BuildDeltaTarGz: %v", err)
	}
	defer os.Remove(deltaPath)

	entries := listTarEntries(t, deltaPath)
	if !entries["server"] || !entries[".manifest.json"] {
		t.Fatalf("expected server and .manifest.json in delta, got %+v", entries)
	}
	if entries["public/app.js"] || entries["public/index.html"] {
		t.Fatalf("unchanged files should NOT be in delta tarball: %+v", entries)
	}
}

func TestPackManifestTracksContentModTimeAndMode(t *testing.T) {
	dir := t.TempDir()
	outDir := t.TempDir()

	logFile := filepath.Join(dir, "faucet-retry.log")
	if err := os.WriteFile(logFile, []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(logFile, t1, t1); err != nil {
		t.Fatal(err)
	}

	m1, _, err := deployer.PackMappingsToTarGz(dir, []model.ArtifactMapping{{Source: ".", Target: "."}}, nil, filepath.Join(outDir, "v1.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}

	// Same content, newer ModTime -> manifest fingerprint MUST change
	t2 := t1.Add(5 * time.Minute)
	if err := os.Chtimes(logFile, t2, t2); err != nil {
		t.Fatal(err)
	}
	m2, _, err := deployer.PackMappingsToTarGz(dir, []model.ArtifactMapping{{Source: ".", Target: "."}}, nil, filepath.Join(outDir, "v2.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if m1["faucet-retry.log"] == m2["faucet-retry.log"] {
		t.Fatalf("manifest should change when mtime changes: %q", m1["faucet-retry.log"])
	}

	// Same content & mtime, permission changed -> manifest fingerprint MUST change
	if err := os.Chmod(logFile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(logFile, t2, t2); err != nil {
		t.Fatal(err)
	}
	m3, _, err := deployer.PackMappingsToTarGz(dir, []model.ArtifactMapping{{Source: ".", Target: "."}}, nil, filepath.Join(outDir, "v3.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if m2["faucet-retry.log"] == m3["faucet-retry.log"] {
		t.Fatalf("manifest should change when mode changes: %q", m2["faucet-retry.log"])
	}

	// Content edited -> manifest fingerprint MUST change and archive MUST contain new bytes
	if err := os.WriteFile(logFile, []byte("line1\nline2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	v4Tar := filepath.Join(outDir, "v4.tar.gz")
	m4, _, err := deployer.PackMappingsToTarGz(dir, []model.ArtifactMapping{{Source: ".", Target: "."}}, nil, v4Tar)
	if err != nil {
		t.Fatal(err)
	}
	if m3["faucet-retry.log"] == m4["faucet-retry.log"] {
		t.Fatalf("manifest should change when content changes: %q", m3["faucet-retry.log"])
	}
	gotContent := readTarEntryContent(t, v4Tar, "faucet-retry.log")
	if gotContent != "line1\nline2\n" {
		t.Fatalf("expected updated content in tarball, got %q", gotContent)
	}
}

func TestPackIgnoresNestedFoldersSymlinksAndLastWriteWins(t *testing.T) {
	realDir := t.TempDir()
	linkParent := t.TempDir()
	symlinkRoot := filepath.Join(linkParent, "proj-link")
	if err := os.Symlink(realDir, symlinkRoot); err != nil {
		t.Fatal(err)
	}

	_ = os.MkdirAll(filepath.Join(realDir, "logs"), 0o755)
	_ = os.MkdirAll(filepath.Join(realDir, "data", "runtime", "sub"), 0o755)
	_ = os.MkdirAll(filepath.Join(realDir, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(realDir, "app.py"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(realDir, "logs", "a.log"), []byte("ignored"), 0o644)
	_ = os.WriteFile(filepath.Join(realDir, "data", "runtime", "sub", "state.json"), []byte("ignored"), 0o644)
	_ = os.WriteFile(filepath.Join(realDir, "src", "main.py"), []byte("print('ok')"), 0o644)
	_ = os.WriteFile(filepath.Join(realDir, "src", "debug.log"), []byte("ignored"), 0o644)

	overrideFile := filepath.Join(t.TempDir(), "app.py")
	_ = os.WriteFile(overrideFile, []byte("v2-override"), 0o644)

	tarPath := filepath.Join(t.TempDir(), "pkg.tar.gz")
	manifest, count, err := deployer.PackMappingsToTarGz(
		symlinkRoot,
		[]model.ArtifactMapping{
			{Source: ".", Target: "."},
			{Source: overrideFile, Target: "app.py"},
		},
		[]string{"logs/", "./data/runtime/", "*.log"},
		tarPath,
	)
	if err != nil {
		t.Fatalf("PackMappingsToTarGz: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 files packed (app.py + src/main.py), got %d (%+v)", count, manifest)
	}
	if _, ok := manifest["logs/a.log"]; ok {
		t.Fatalf("logs/ should be ignored: %+v", manifest)
	}
	if _, ok := manifest["data/runtime/sub/state.json"]; ok {
		t.Fatalf("./data/runtime/ should be ignored: %+v", manifest)
	}
	if _, ok := manifest["src/debug.log"]; ok {
		t.Fatalf("*.log should be ignored: %+v", manifest)
	}
	if got := readTarEntryContent(t, tarPath, "app.py"); got != "v2-override" {
		t.Fatalf("later mapping should override app.py, got %q", got)
	}
}

func TestBuildAndArchiveSingleBinaryAndNonGitDist(t *testing.T) {
	dbDir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dbDir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := deploytest.OpenE(t, filepath.Join(dbDir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eng := &deployer.Engine{
		Store:        st,
		ArtifactsDir: filepath.Join(t.TempDir(), "artifacts"),
	}

	// 1. Single pre-compiled binary file with portable Source: "." mapping (no .git, no build command)
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "myapi")
	if err := os.WriteFile(binPath, []byte("\x7fELFfake-binary-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	binProj, err := st.CreateProject(projects.Project{
		Name:             "My API Binary",
		Slug:             "my-api-bin",
		ServiceType:      "binary",
		LocalDir:         binPath,
		BuildCommand:     "",
		ArtifactMappings: []model.ArtifactMapping{{Source: ".", Target: "myapi", Executable: true}},
		DefaultExecStart: "./myapi",
		Kind:             projects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}
	art, err := eng.BuildAndArchiveWithOptions(context.Background(), binProj, deployer.BuildOptions{
		TargetArch: "amd64",
		SkipBuild:  true,
	}, nil)
	if err != nil {
		t.Fatalf("BuildAndArchiveWithOptions single binary failed: %v", err)
	}
	if art.GitCommit != "" {
		t.Fatalf("expected empty git commit for single binary, got %q", art.GitCommit)
	}
	if got := readTarEntryContent(t, art.FilePath, "myapi"); got != "\x7fELFfake-binary-bytes" {
		t.Fatalf("unexpected binary payload in archive: %q", got)
	}
	if mode := readTarEntryMode(t, art.FilePath, "myapi"); mode&0o111 == 0 {
		t.Fatalf("expected executable permission bit on archived binary, got %04o", mode)
	}

	// 2. Single file with empty ArtifactMappings falls back to packing the file directly
	binProj2, err := st.CreateProject(projects.Project{
		Name:             "Fallback Binary",
		Slug:             "fallback-bin",
		ServiceType:      "binary",
		LocalDir:         binPath,
		ArtifactMappings: []model.ArtifactMapping{},
		Kind:             projects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}
	art2, err := eng.BuildAndArchiveWithOptions(context.Background(), binProj2, deployer.BuildOptions{TargetArch: "amd64"}, nil)
	if err != nil {
		t.Fatalf("BuildAndArchiveWithOptions fallback single binary failed: %v", err)
	}
	if !listTarEntries(t, art2.FilePath)["myapi"] {
		t.Fatalf("expected myapi in fallback single-file archive")
	}

	// 3. Compiled Node.js dist folder (no .git, no build command, explicit empty IgnorePatterns keeps bundled node_modules)
	distDir := filepath.Join(t.TempDir(), "order-svc", "dist")
	if err := os.MkdirAll(filepath.Join(distDir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(distDir, "node_modules", "mini"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(distDir, "index.js"), []byte("console.log('ok')"), 0o644)
	_ = os.WriteFile(filepath.Join(distDir, "chunks", "a.js"), []byte("export const x = 1"), 0o644)
	_ = os.WriteFile(filepath.Join(distDir, "node_modules", "mini", "index.js"), []byte("module.exports = 1"), 0o644)

	distProj, err := st.CreateProject(projects.Project{
		Name:             "Order Svc Dist",
		Slug:             "order-svc-dist",
		ServiceType:      "script",
		LocalDir:         distDir,
		BuildCommand:     "",
		ArtifactMappings: []model.ArtifactMapping{{Source: ".", Target: ".", Executable: false}},
		IgnorePatterns:   []string{},
		DefaultExecStart: "node index.js",
		Kind:             projects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}
	art3, err := eng.BuildAndArchiveWithOptions(context.Background(), distProj, deployer.BuildOptions{TargetArch: "amd64"}, nil)
	if err != nil {
		t.Fatalf("BuildAndArchiveWithOptions dist folder failed: %v", err)
	}
	entries := listTarEntries(t, art3.FilePath)
	for _, want := range []string{"index.js", "chunks/a.js", "node_modules/mini/index.js"} {
		if !entries[want] {
			t.Fatalf("missing %q in dist archive: %+v", want, entries)
		}
	}
}

func readTarEntryMode(t *testing.T, tarGzPath, target string) int64 {
	t.Helper()
	f, err := os.Open(tarGzPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == target {
			return h.Mode
		}
	}
	t.Fatalf("entry %q not found in %s", target, tarGzPath)
	return 0
}

func readTarEntryContent(t *testing.T, tarGzPath, target string) string {
	t.Helper()
	f, err := os.Open(tarGzPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == target {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
	t.Fatalf("entry %q not found in %s", target, tarGzPath)
	return ""
}

func listTarEntries(t *testing.T, tarGzPath string) map[string]bool {
	t.Helper()
	f, err := os.Open(tarGzPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	out := make(map[string]bool)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = true
	}
	return out
}
