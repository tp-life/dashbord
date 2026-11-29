package localsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dashbord/internal/store"
)

type staticCfgProvider struct {
	processProvider
	files []string
}

func (p *staticCfgProvider) ConfigFiles(context.Context, *store.LocalService) ([]string, error) {
	return p.files, nil
}

func TestConfigFilesWhitelistConflictAndBackup(t *testing.T) {
	dir := t.TempDir()
	auto := filepath.Join(dir, "app.conf")
	user := filepath.Join(dir, "extra.env")
	_ = os.WriteFile(auto, []byte("a=1\n"), 0o640)

	p := staticCfgProvider{files: []string{auto}}
	svc := &store.LocalService{ConfigPaths: []string{user}}
	files := allowedConfigFiles(context.Background(), &p, svc, nil)
	if len(files) != 2 || files[0].Source != "auto" || !files[0].Exists || files[1].Exists {
		t.Fatalf("files: %+v", files)
	}
	if _, err := findAllowed(files, "/etc/passwd"); err == nil {
		t.Fatal("unregistered path must be rejected")
	}
	if _, err := findAllowed(files, filepath.Join(dir, "sub/../app.conf")); err != nil {
		t.Fatalf("cleaned path should match: %v", err)
	}

	m := &configManager{r: newFakeRunner()}
	cf, _ := findAllowed(files, auto)
	if err := m.read(context.Background(), cf); err != nil || cf.Content != "a=1\n" {
		t.Fatalf("read %q %v", cf.Content, err)
	}
	if err := m.write(context.Background(), cf, "a=2\n", "123"); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if err := m.write(context.Background(), cf, "a=2\n", cf.MTime); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(auto)
	st, _ := os.Stat(auto)
	if string(b) != "a=2\n" || st.Mode().Perm() != 0o640 {
		t.Fatalf("content=%q mode=%v", b, st.Mode())
	}
	backups, _ := filepath.Glob(auto + ".dashbord.bak.*")
	if len(backups) != 1 {
		t.Fatalf("want 1 backup, got %v", backups)
	}

	// New user-registered file is created.
	nf, _ := findAllowed(files, user)
	if err := m.write(context.Background(), nf, "X=1\n", ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(user); string(b) != "X=1\n" {
		t.Fatal("new file not written")
	}

	// Binary files are refused.
	bin := filepath.Join(dir, "bin.dat")
	_ = os.WriteFile(bin, []byte{0x7f, 'E', 'L', 'F', 0, 0}, 0o644)
	bf := &ConfigFile{Path: bin}
	fillStat(bf)
	if err := m.read(context.Background(), bf); err == nil {
		t.Fatal("binary must be refused")
	}
}

func TestPruneBackups(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "x.conf")
	for i := 0; i < 8; i++ {
		_ = os.WriteFile(f+".dashbord.bak.2026010"+string(rune('0'+i))+"-000000", nil, 0o600)
	}
	matches, _ := filepath.Glob(f + ".dashbord.bak.*")
	pruneBackups(f, matches, func(p string) { _ = os.Remove(p) })
	left, _ := filepath.Glob(f + ".dashbord.bak.*")
	if len(left) != keepBackups || filepath.Base(left[0]) != "x.conf.dashbord.bak.20260103-000000" {
		t.Fatalf("left: %v", left)
	}
}
