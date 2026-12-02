package syncer

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/objstore"
	"dashbord/internal/store"
)

// ErrNotFound is returned when an object does not exist on the sync backend.
var ErrNotFound = errors.New("sync object not found")

// ObjectInfo describes one remote object (Key is relative to the configured prefix).
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// Backend abstracts remote object storage (Cloudflare R2 / S3 / Memory mock).
type Backend interface {
	Put(ctx context.Context, key string, body []byte, contentType string) error
	Get(ctx context.Context, key string) ([]byte, error)
	Head(ctx context.Context, key string) (ObjectInfo, error)
	List(ctx context.Context, prefix string) ([]ObjectInfo, error)
	Delete(ctx context.Context, key string) error
}

// S3Backend adapts objstore.Client to Backend under a fixed prefix.
type S3Backend struct {
	client *objstore.Client
	prefix string // normalized without leading/trailing slash
}

// NewS3Backend builds a private S3/R2 backend from SyncSettings.
func NewS3Backend(cfg store.SyncSettings) (*S3Backend, error) {
	c, err := objstore.New(objstore.Config{
		Endpoint:  cfg.Endpoint,
		Region:    cfg.Region,
		Bucket:    cfg.Bucket,
		AccessKey: cfg.AccessKey,
		SecretKey: cfg.SecretKey,
		PathStyle: cfg.PathStyle,
		PublicACL: false, // sync bucket is strictly private
	})
	if err != nil {
		return nil, err
	}
	return &S3Backend{
		client: c,
		prefix: strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
	}, nil
}

func (b *S3Backend) fullKey(key string) string {
	key = strings.TrimLeft(key, "/")
	if b.prefix == "" {
		return key
	}
	return b.prefix + "/" + key
}

func (b *S3Backend) trimKey(full string) string {
	if b.prefix == "" {
		return full
	}
	return strings.TrimPrefix(full, b.prefix+"/")
}

func (b *S3Backend) Put(ctx context.Context, key string, body []byte, contentType string) error {
	return b.client.PutPrivate(ctx, b.fullKey(key), body, contentType)
}

func (b *S3Backend) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := b.client.Get(ctx, b.fullKey(key))
	if errors.Is(err, objstore.ErrNotFound) {
		return nil, ErrNotFound
	}
	return data, err
}

func (b *S3Backend) Head(ctx context.Context, key string) (ObjectInfo, error) {
	info, err := b.client.Head(ctx, b.fullKey(key))
	if errors.Is(err, objstore.ErrNotFound) {
		return ObjectInfo{}, ErrNotFound
	}
	if err != nil {
		return ObjectInfo{}, err
	}
	return ObjectInfo{Key: key, Size: info.Size, LastModified: info.LastModified}, nil
}

func (b *S3Backend) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	fullPrefix := b.fullKey(prefix)
	items, err := b.client.List(ctx, fullPrefix, "")
	if err != nil {
		return nil, err
	}
	out := make([]ObjectInfo, 0, len(items))
	for _, it := range items {
		out = append(out, ObjectInfo{
			Key:          b.trimKey(it.Key),
			Size:         it.Size,
			LastModified: it.LastModified,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (b *S3Backend) Delete(ctx context.Context, key string) error {
	return b.client.Delete(ctx, b.fullKey(key))
}

// MemoryBackend is an in-memory Backend for deterministic multi-client sync tests.
type MemoryBackend struct {
	mu            sync.RWMutex
	objects       map[string]memObj
	UploadedBytes int64
	PutCalls      int
}

type memObj struct {
	data []byte
	mod  time.Time
}

func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{objects: map[string]memObj{}}
}

func (m *MemoryBackend) ResetStats() {
	m.mu.Lock()
	m.UploadedBytes = 0
	m.PutCalls = 0
	m.mu.Unlock()
}

func (m *MemoryBackend) Put(_ context.Context, key string, body []byte, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), body...)
	m.objects[key] = memObj{data: cp, mod: time.Now().UTC()}
	m.UploadedBytes += int64(len(cp))
	m.PutCalls++
	return nil
}

// PutAt stores an object with an explicit timestamp (used by GC / GFS tests).
func (m *MemoryBackend) PutAt(key string, body []byte, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]byte(nil), body...)
	m.objects[key] = memObj{data: cp, mod: at.UTC()}
}

func (m *MemoryBackend) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.objects[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), o.data...), nil
}

func (m *MemoryBackend) Head(_ context.Context, key string) (ObjectInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.objects[key]
	if !ok {
		return ObjectInfo{}, ErrNotFound
	}
	return ObjectInfo{Key: key, Size: int64(len(o.data)), LastModified: o.mod}, nil
}

func (m *MemoryBackend) List(_ context.Context, prefix string) ([]ObjectInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ObjectInfo
	for k, o := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, ObjectInfo{Key: k, Size: int64(len(o.data)), LastModified: o.mod})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (m *MemoryBackend) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.objects, key)
	m.mu.Unlock()
	return nil
}
