//go:build !unix

package datadir

import (
	"errors"
	"os"
)

// Dashbord ships for Linux and macOS only; elsewhere the lock is advisory-free (always granted).
var errWouldBlock = errors.New("would block")

func lockFile(*os.File) error   { return nil }
func unlockFile(*os.File) error { return nil }
