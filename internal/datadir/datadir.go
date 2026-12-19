// Package datadir guards a Dashbord data directory against a second writer and gives it a stable,
// non-revealing identity.
//
// dashbord.db is a single SQLite file: two processes writing it (a desktop-managed backend plus a
// systemd/launchd service started a moment later, for example) would corrupt state, so every
// process holds an exclusive flock on <data_dir>/dashbord.lock for its whole lifetime. The lock file
// also records who holds it, so the desktop shell can attach to that process instead of failing.
//
// The lock file is machine-local runtime state: it is never synced or backed up (AGENTS.md §1.1,
// option 3 — local process state).
package datadir

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// LockFile is the canonical lock file name inside the data directory.
const LockFile = "dashbord.lock"

// DefaultLockFile can be overridden at build time via -ldflags for isolated side-by-side binaries
// (e.g. "dashbord-next.lock" in `make build-next`).
var DefaultLockFile = LockFile

func activeLockFile() string {
	if v := strings.TrimSpace(DefaultLockFile); v != "" {
		return v
	}
	return LockFile
}

// Exit codes the server uses so a supervisor (the desktop shell) can tell startup failures apart.
const (
	ExitLocked       = 75 // another process holds the data directory lock (EX_TEMPFAIL)
	ExitSchemaTooNew = 76 // the database was migrated by a newer Dashbord than this binary
)

// ErrLocked is returned by Acquire when another process holds the lock.
var ErrLocked = errors.New("数据目录已被另一个 Dashbord 进程使用")

// Holder describes the process holding the lock.
type Holder struct {
	PID         int    `json:"pid"`
	Addr        string `json:"addr"`
	ConsoleAddr string `json:"console_addr,omitempty"`
	Version     string `json:"version,omitempty"`
}

// Lock is a held data directory lock. It is released when the process exits, or by Release.
type Lock struct {
	f *os.File
}

// Acquire takes the exclusive lock on dir and records h in the lock file. When another process
// holds it, it returns ErrLocked together with that process's Holder record (nil if unreadable).
func Acquire(dir string, h Holder) (*Lock, *Holder, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, activeLockFile())
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errWouldBlock) {
			other, _ := ReadHolder(dir)
			return nil, other, ErrLocked
		}
		return nil, nil, err
	}
	data, err := json.Marshal(h)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt(append(data, '\n'), 0)
		_ = f.Sync()
	}
	return &Lock{f: f}, nil, nil
}

// Release drops the lock. The lock file is left in place (deleting it would race a new holder).
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Truncate(0)
	_ = unlockFile(l.f)
	_ = l.f.Close()
	l.f = nil
}

// ReadHolder reads the holder record from dir's lock file without taking the lock.
func ReadHolder(dir string) (*Holder, error) {
	data, err := os.ReadFile(filepath.Join(dir, activeLockFile()))
	if err != nil {
		return nil, err
	}
	var h Holder
	if err := json.Unmarshal(data, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// ID returns a stable identifier for dir (the first 16 hex digits of the SHA-256 of its cleaned
// absolute path). /api/health publishes it instead of the path, so the desktop shell can check it
// attached to the right data directory without the unauthenticated endpoint revealing server paths.
func ID(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(sum[:])[:16]
}
