package syncer

import (
	"dashbord/internal/store"
	wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"
)

var ErrNotFound = wbsyncer.ErrNotFound

type (
	ObjectInfo    = wbsyncer.ObjectInfo
	Backend       = wbsyncer.Backend
	MemoryBackend = wbsyncer.MemoryBackend
)

func NewMemoryBackend() *MemoryBackend { return wbsyncer.NewMemoryBackend() }

// S3Backend adapts an S3/R2 client to Backend under a fixed prefix (kernel implementation).
type S3Backend = wbsyncer.S3Backend

// NewS3Backend builds a private S3/R2 backend from SyncSettings.
func NewS3Backend(cfg store.SyncSettings) (*S3Backend, error) {
	return wbsyncer.NewS3Backend(cfg.Kernel())
}
