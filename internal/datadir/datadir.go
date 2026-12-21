// Package datadir wraps pkg/workbench/datadir with Dashbord's default lock file name
// (overridable via -ldflags for side-by-side preview builds).
package datadir

import (
	"strings"

	wbdatadir "github.com/tp-life/dashbord/pkg/workbench/datadir"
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

// Exit codes re-exported from pkg/workbench/datadir.
const (
	ExitLocked       = wbdatadir.ExitLocked
	ExitSchemaTooNew = wbdatadir.ExitSchemaTooNew
)

// ErrLocked is returned by Acquire when another process holds the lock.
var ErrLocked = wbdatadir.ErrLocked

// Holder and Lock alias pkg/workbench/datadir directly.
type (
	Holder = wbdatadir.Holder
	Lock   = wbdatadir.Lock
)

// Acquire takes the exclusive lock on dir using DefaultLockFile.
func Acquire(dir string, h Holder) (*Lock, *Holder, error) {
	return wbdatadir.Acquire(dir, activeLockFile(), h)
}

// ReadHolder reads the holder record from dir's lock file without taking the lock.
func ReadHolder(dir string) (*Holder, error) {
	return wbdatadir.ReadHolder(dir, activeLockFile())
}

// ID returns a stable opaque 16-hex identifier for dir.
var ID = wbdatadir.ID
