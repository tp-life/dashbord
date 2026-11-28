package deployer_test

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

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
