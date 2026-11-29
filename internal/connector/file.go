package connector

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// FileTarget is the transport for tools configured only through a file (reserved for future
// integrations). Writes are validated, backed up and atomic: a failed Validate never touches the file.
type FileTarget struct {
	Path string
	// Validate checks new content before it is written; nil accepts anything.
	Validate func(data []byte) error
	// KeepBackups is how many timestamped backups to keep (default 5).
	KeepBackups int
}

// Read returns the file content; a missing file returns (nil, nil).
func (f FileTarget) Read() ([]byte, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// Write validates data, backs up the current file to <path>.bak-<timestamp>, then atomically
// replaces it (temp file + rename), preserving the existing permission bits.
func (f FileTarget) Write(data []byte) (backup string, err error) {
	if f.Path == "" {
		return "", errors.New("文件路径为空")
	}
	if f.Validate != nil {
		if err := f.Validate(data); err != nil {
			return "", fmt.Errorf("内容校验失败: %w", err)
		}
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(f.Path); err == nil {
		mode = st.Mode().Perm()
		old, err := os.ReadFile(f.Path)
		if err != nil {
			return "", err
		}
		backup = fmt.Sprintf("%s.bak-%s", f.Path, time.Now().Format("20060102-150405"))
		if err := os.WriteFile(backup, old, mode); err != nil {
			return "", fmt.Errorf("备份失败: %w", err)
		}
		f.pruneBackups()
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".dashbord-*")
	if err != nil {
		return backup, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return backup, err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return backup, err
	}
	if err := tmp.Close(); err != nil {
		return backup, err
	}
	return backup, os.Rename(tmp.Name(), f.Path)
}

func (f FileTarget) pruneBackups() {
	keep := f.KeepBackups
	if keep <= 0 {
		keep = 5
	}
	matches, _ := filepath.Glob(f.Path + ".bak-*")
	if len(matches) <= keep {
		return
	}
	// Timestamps sort lexicographically; remove the oldest.
	for _, m := range matches[:len(matches)-keep] {
		_ = os.Remove(m)
	}
}
