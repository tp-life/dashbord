// 本机安全副本独立验证文件权限、内容认证与恢复前的写入失败，测试不连接同步服务。
package store

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tp-life/workbench/crypto"
)

// TestLocalGuardIntegrity 接收 t（*testing.T）维护临时密钥和隔离目录，无返回值。
// 同秒写入相互覆盖、内容外泄、缺密钥仍写入或接受损坏数据时失败。
func TestLocalGuardIntegrity(t *testing.T) {
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{cipher: c}
	raw := []byte(`{"modules":{"one":[{"value":"sensitive-test-value"}]}}`)
	name, err := s.SaveRestoreGuard(dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.SaveRestoreGuard(dir, raw)
	if err != nil || name == second {
		t.Fatal("副本相互覆盖", err)
	}
	path := filepath.Join(dir, "pre-restore-backups", name)
	info, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatal("文件权限错误", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || bytes.Contains(data, []byte("sensitive-test-value")) {
		t.Fatal("未加密存储", err)
	}
	loaded, err := s.readRestoreGuard(path)
	if err != nil || !bytes.Equal(loaded, raw) {
		t.Fatal("读取副本不一致", err)
	}
	if err = os.WriteFile(path, data[:len(data)/2], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.readRestoreGuard(path); err == nil {
		t.Fatal("未发现截断")
	}
	if _, err = (&Store{}).SaveRestoreGuard(dir, raw); err == nil {
		t.Fatal("缺少主密钥仍写入")
	}
}

// TestGuardCatalogIsolation 接收 t（*testing.T），无返回值。目录混入旧文件、临时文件或链接时，只允许读取已发布的原件。
// 独占临时目录无需并发锁，任何编号越界、读取篡改内容或目录替换后仍可访问时失败。
func TestGuardCatalogIsolation(t *testing.T) {
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{cipher: c}
	if files, err := s.ListRestoreGuards(dir); err != nil || len(files) != 0 {
		t.Fatal("空目录读取错误", err)
	}
	raw := []byte("本机保护记录")
	name, err := s.SaveRestoreGuard(dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "pre-restore-backups")
	for _, file := range []string{"legacy.json", ".pending-file", "pre-restore-invalid.enc"} {
		if err := os.WriteFile(filepath.Join(root, file), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const linked = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, name), filepath.Join(root, "pre-restore-"+linked+".enc")); err != nil {
			t.Fatal(err)
		}
	}
	files, err := s.ListRestoreGuards(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("列举到非正式文件", err)
	}
	id := files[0].ID
	if got, err := s.LoadRestoreGuard(dir, id); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("无法读取正式文件", err)
	}
	for _, invalid := range []string{"", name, "../" + id, id + "/..", linked} {
		if _, err := s.LoadRestoreGuard(dir, invalid); err == nil {
			t.Fatal("接受了非法文件标识")
		}
	}
	if runtime.GOOS != "windows" {
		old := root + ".original"
		if err := os.Rename(root, old); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(old, root); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoadRestoreGuard(dir, id); err == nil {
			t.Fatal("接受了替换后的目录链接")
		}
	}
}
