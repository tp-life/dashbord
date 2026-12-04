package deployer_test

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/deployer"
	"dashbord/internal/store"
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
		[]store.ArtifactMapping{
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

	m1, _, err := deployer.PackMappingsToTarGz(dir, []store.ArtifactMapping{{Source: ".", Target: "."}}, nil, filepath.Join(outDir, "v1.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}

	// Same content, newer ModTime -> manifest fingerprint MUST change
	t2 := t1.Add(5 * time.Minute)
	if err := os.Chtimes(logFile, t2, t2); err != nil {
		t.Fatal(err)
	}
	m2, _, err := deployer.PackMappingsToTarGz(dir, []store.ArtifactMapping{{Source: ".", Target: "."}}, nil, filepath.Join(outDir, "v2.tar.gz"))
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
	m3, _, err := deployer.PackMappingsToTarGz(dir, []store.ArtifactMapping{{Source: ".", Target: "."}}, nil, filepath.Join(outDir, "v3.tar.gz"))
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
	m4, _, err := deployer.PackMappingsToTarGz(dir, []store.ArtifactMapping{{Source: ".", Target: "."}}, nil, v4Tar)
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
		[]store.ArtifactMapping{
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
