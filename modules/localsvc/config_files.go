package localsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxConfigBytes = 1 << 20
	keepBackups    = 5
)

// ErrConfigConflict is returned when the file changed on disk since it was read.
var ErrConfigConflict = errors.New("文件在你读取之后已被修改，请重新加载后再保存")

// ConfigFile is the editor view of one configuration file.
type ConfigFile struct {
	Path     string `json:"path"`
	Source   string `json:"source"`           // auto (provider definition) | detected (sniffed) | user
	Via      string `json:"via,omitempty"`    // detection evidence: open | args | env | env-file | mount | default
	Reason   string `json:"reason,omitempty"` // human readable evidence
	InUse    bool   `json:"in_use"`           // the running / declared service really uses this file
	Exists   bool   `json:"exists"`
	Size     int64  `json:"size"`
	MTime    string `json:"mtime"` // unix nanoseconds, used for optimistic concurrency
	Content  string `json:"content,omitempty"`
	Writable bool   `json:"writable"`
	NeedSudo bool   `json:"need_sudo"`
}

type configManager struct {
	r Runner
}

func canonicalPathKey(path string) string {
	path = filepath.Clean(expandHome(path))
	if real, err := filepath.EvalSymlinks(path); err == nil && real != "" {
		return filepath.Clean(real)
	}
	// If the file doesn't exist yet, resolve symlinks on its parent directory (e.g. /var -> /private/var on macOS).
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil && dir != "" {
		return filepath.Join(dir, filepath.Base(path))
	}
	return path
}

// allowedConfigFiles lists every file the service may edit: the provider's definition files, files
// detected from the service's processes / launch command, and user-registered paths. Files really in use
// come first.
func allowedConfigFiles(ctx context.Context, p Provider, svc *LocalService, detected []detectedConfig) []ConfigFile {
	out := []ConfigFile{}
	index := map[string]int{}
	add := func(path, source string) *ConfigFile {
		path = filepath.Clean(expandHome(path))
		if path == "." || !filepath.IsAbs(path) {
			return nil
		}
		key := canonicalPathKey(path)
		if i, ok := index[key]; ok {
			return &out[i]
		}
		index[key] = len(out)
		out = append(out, ConfigFile{Path: path, Source: source})
		return &out[len(out)-1]
	}
	for _, d := range detected {
		if cf := add(d.Path, "detected"); cf != nil {
			cf.Via, cf.Reason, cf.InUse = d.Via, d.Reason, true
		}
	}
	if auto, err := p.ConfigFiles(ctx, svc); err == nil {
		for _, f := range auto {
			if cf := add(f, "auto"); cf != nil && cf.Source == "detected" {
				cf.Source = "auto" // definition file that is also in use: keep the evidence, label as definition
			}
		}
	}
	for _, f := range svc.ConfigPaths {
		add(f, "user")
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].InUse && !out[j].InUse })
	for i := range out {
		fillStat(&out[i])
	}
	return out
}

func fillStat(cf *ConfigFile) {
	st, err := os.Stat(cf.Path)
	if err != nil {
		cf.Writable = false
		cf.NeedSudo = errors.Is(err, os.ErrPermission)
		return
	}
	cf.Exists = true
	cf.Size = st.Size()
	cf.MTime = strconv.FormatInt(st.ModTime().UnixNano(), 10)
	f, err := os.OpenFile(cf.Path, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
		cf.Writable = true
	} else {
		cf.NeedSudo = errors.Is(err, os.ErrPermission)
		cf.Writable = cf.NeedSudo
	}
}

// statPrivileged fills size / mtime through sudo for files we cannot stat ourselves.
func (m *configManager) statPrivileged(ctx context.Context, cf *ConfigFile) {
	if cf.Exists || !cf.NeedSudo {
		return
	}
	args := []string{"-c", "%s %.9Y", "--", cf.Path} // GNU coreutils
	if runtime.GOOS == "darwin" {
		args = []string{"-f", "%z %Fm", cf.Path}
	}
	b, err := m.r.Run(ctx, Cmd{Name: "stat", Args: args, Sudo: true})
	if err != nil {
		return
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return
	}
	size, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return
	}
	cf.Exists, cf.Size, cf.MTime, cf.Writable = true, size, "sudo:"+f[1], true
}

func (m *configManager) statAll(ctx context.Context, files []ConfigFile) []ConfigFile {
	for i := range files {
		m.statPrivileged(ctx, &files[i])
	}
	return files
}

func findAllowed(files []ConfigFile, path string) (*ConfigFile, error) {
	path = filepath.Clean(expandHome(path))
	key := canonicalPathKey(path)
	for i := range files {
		if files[i].Path == path || canonicalPathKey(files[i].Path) == key {
			return &files[i], nil
		}
	}
	return nil, errors.New("该文件不属于此服务的配置文件列表，可在编辑服务中先登记该路径")
}

func looksBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	return bytes.IndexByte(b[:n], 0) >= 0
}

func (m *configManager) read(ctx context.Context, cf *ConfigFile) error {
	m.statPrivileged(ctx, cf) // mtime for the conflict check when we can only reach the file through sudo
	if !cf.Exists && !cf.NeedSudo {
		return nil // new file: empty content
	}
	if cf.Size > maxConfigBytes {
		return fmt.Errorf("文件过大（%d 字节），面板仅支持编辑 1MB 以内的文本配置", cf.Size)
	}
	b, err := os.ReadFile(cf.Path)
	if errors.Is(err, os.ErrPermission) {
		b, err = m.r.Run(ctx, Cmd{Name: "cat", Args: []string{"--", cf.Path}, Sudo: true})
		cf.NeedSudo = true
	}
	if err != nil {
		return err
	}
	if len(b) > maxConfigBytes {
		return errors.New("文件过大，面板仅支持编辑 1MB 以内的文本配置")
	}
	if looksBinary(b) {
		return errors.New("这是一个二进制文件，无法在面板中编辑")
	}
	cf.Content = string(b)
	return nil
}

// write saves content after an mtime conflict check, keeping timestamped backups next to the file.
func (m *configManager) write(ctx context.Context, cf *ConfigFile, content, expectedMTime string) error {
	if len(content) > maxConfigBytes {
		return errors.New("内容超过 1MB")
	}
	fillStat(cf)
	m.statPrivileged(ctx, cf)
	if cf.Exists && expectedMTime != "" && cf.MTime != expectedMTime {
		return ErrConfigConflict
	}
	backup := ""
	if cf.Exists {
		backup = fmt.Sprintf("%s.dashbord.bak.%s", cf.Path, time.Now().Format("20060102-150405"))
	}
	if !cf.NeedSudo {
		if backup != "" {
			if old, err := os.ReadFile(cf.Path); err == nil {
				st, _ := os.Stat(cf.Path)
				mode := os.FileMode(0o600)
				if st != nil {
					mode = st.Mode().Perm()
				}
				if err := os.WriteFile(backup, old, mode); err != nil {
					return fmt.Errorf("创建备份失败: %w", err)
				}
			}
		}
		mode := os.FileMode(0o644)
		if !cf.Exists {
			if err := os.MkdirAll(filepath.Dir(cf.Path), 0o755); err != nil {
				return err
			}
		}
		// Truncate in place (not rename) so ownership, mode and hard links are preserved.
		err := os.WriteFile(cf.Path, []byte(content), mode)
		if err == nil {
			matches, _ := filepath.Glob(cf.Path + ".dashbord.bak.*")
			pruneBackups(cf.Path, matches, func(p string) { _ = os.Remove(p) })
			return nil
		}
		if !errors.Is(err, os.ErrPermission) {
			return err
		}
	}
	// Privileged path: stage into a temp file, then sudo cp (cp into an existing file keeps owner/mode).
	tmp, err := os.CreateTemp("", "dashbord-cfg-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	if backup != "" {
		if _, err := m.r.Run(ctx, Cmd{Name: "cp", Args: []string{"-p", "--", cf.Path, backup}, Sudo: true}); err != nil {
			return fmt.Errorf("创建备份失败: %w", err)
		}
	}
	if _, err := m.r.Run(ctx, Cmd{Name: "cp", Args: []string{"--", tmp.Name(), cf.Path}, Sudo: true}); err != nil {
		return err
	}
	// The directory may be unreadable to us (e.g. /root/...): list the backups through sudo too.
	var matches []string
	if b, err := m.r.Run(ctx, Cmd{Name: "find", Args: []string{filepath.Dir(cf.Path), "-maxdepth", "1", "-name", filepath.Base(cf.Path) + ".dashbord.bak.*"}, Sudo: true}); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				matches = append(matches, line)
			}
		}
	}
	pruneBackups(cf.Path, matches, func(p string) {
		_, _ = m.r.Run(ctx, Cmd{Name: "rm", Args: []string{"-f", "--", p}, Sudo: true})
	})
	return nil
}

func pruneBackups(path string, matches []string, remove func(string)) {
	if len(matches) <= keepBackups {
		return
	}
	sort.Strings(matches) // timestamp suffix sorts chronologically
	for _, old := range matches[:len(matches)-keepBackups] {
		if strings.HasPrefix(old, path+".dashbord.bak.") {
			remove(old)
		}
	}
}
