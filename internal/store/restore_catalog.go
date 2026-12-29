// 本机副本目录只接受宿主生成的随机标识。浏览器不能指定磁盘路径、访问旧明文或读取密文内容。
package store

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var guardIDPattern = regexp.MustCompile("^[A-Z2-7]{26}$")
var errLocalGuard = errors.New("本机安全副本不可用，请检查文件完整性和原机密钥")

// GuardFile 表示宿主可见的随机编号与文件时间，文件时间只用于排序，实际恢复时间必须取自认证后的副本。
type GuardFile struct {
	ID       string
	Modified time.Time
}

// openGuardRoot 在 dir（宿主数据目录）下打开专用目录，返回受限目录句柄或缺失、路径错误。
// 只读访问不创建目录。先拒绝链接，再对打开的目录核对文件身份，避免路径在检查期间被替换。
func openGuardRoot(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, errLocalGuard
	}
	path := filepath.Join(dir, "pre-restore-backups")
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errLocalGuard
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errLocalGuard
	}
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		root.Close()
		return nil, errLocalGuard
	}
	return root, nil
}

// ListRestoreGuards 按 dir（本机数据目录）列举已正式发布的副本，返回由新到旧的元数据或目录错误。
// 并发写入使用临时名后原子发布。排除未完成文件、历史明文、子目录和符号链接，不解密业务数据。
func (s *Store) ListRestoreGuards(dir string) ([]GuardFile, error) {
	root, err := openGuardRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errLocalGuard
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return nil, errLocalGuard
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, errLocalGuard
	}
	var files []GuardFile
	for _, entry := range entries {
		name := entry.Name()
		id := strings.TrimSuffix(strings.TrimPrefix(name, "pre-restore-"), ".enc")
		if !guardIDPattern.MatchString(id) || name != "pre-restore-"+id+".enc" {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, GuardFile{ID: id, Modified: info.ModTime().UTC()})
	}
	// 比较 i、j（int，文件下标），返回前者是否排在前面，无错误。相同时间按编号排序，避免翻页跳项。
	sort.Slice(files, func(i, j int) bool {
		if files[i].Modified.Equal(files[j].Modified) {
			return files[i].ID < files[j].ID
		}
		return files[i].Modified.After(files[j].Modified)
	})
	return files, nil
}

// LoadRestoreGuard 接收 dir（宿主数据目录）和 id（随机编号），返回经过认证的明文字节或统一的不可用错误。
// 通过已核对的文件句柄读取，目录枚举结果不能替代打开时的检查。明文仅交给宿主恢复流程，不能作为 HTTP 响应。
func (s *Store) LoadRestoreGuard(dir, id string) ([]byte, error) {
	if !guardIDPattern.MatchString(id) || s.cipher == nil {
		return nil, errLocalGuard
	}
	root, err := openGuardRoot(dir)
	if err != nil {
		return nil, errLocalGuard
	}
	defer root.Close()
	name := "pre-restore-" + id + ".enc"
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errLocalGuard
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, errLocalGuard
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, errLocalGuard
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, errLocalGuard
	}
	raw, err := s.decodeRestoreGuard(data)
	if err != nil {
		return nil, errLocalGuard
	}
	return raw, nil
}
