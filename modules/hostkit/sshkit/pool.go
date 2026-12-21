package sshkit

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/model"

	"github.com/pkg/sftp"
)

const defaultSFTPPoolIdleTTL = 90 * time.Second

type pooledSFTPEntry struct {
	hostID string
	sig    string
	client *Client
	sftp   *sftp.Client
	home   string
	refs   int
	dead   bool
	timer  *time.Timer
}

// SFTPPool keeps warm SSH + SFTP sessions per remote host for interactive SFTP browsing, editing,
// and multi-file uploads so consecutive operations avoid repeating TCP/bastion/SSH/SFTP handshakes.
type SFTPPool struct {
	mu      sync.Mutex
	idleTTL time.Duration
	entries map[string]*pooledSFTPEntry
}

func NewSFTPPool(idleTTL time.Duration) *SFTPPool {
	if idleTTL <= 0 {
		idleTTL = defaultSFTPPoolIdleTTL
	}
	return &SFTPPool{
		idleTTL: idleTTL,
		entries: make(map[string]*pooledSFTPEntry),
	}
}

func hostSignature(h *model.Host) string {
	if h == nil {
		return ""
	}
	return fmt.Sprintf("%s|%s|%d|%s|%s|%s|%s|%s|%s|%v|%d",
		h.ID, h.Host, h.Port, h.Username, h.AuthType,
		h.SSHKeyID, h.KeyPath, h.LocalKeyPath, h.JumpHostID,
		h.ViaProxy, h.UpdatedAt.UnixNano(),
	)
}

// Acquire returns a live, concurrency-enabled SFTP session for host along with a release callback.
// Callers MUST invoke release() when finished instead of closing client/sc directly.
func (p *SFTPPool) Acquire(ctx context.Context, host *model.Host) (*Client, *sftp.Client, string, func(), error) {
	if host == nil {
		return nil, nil, "", nil, errors.New("未指定目标机器")
	}
	sig := hostSignature(host)

	p.mu.Lock()
	existing := p.entries[host.ID]
	if existing != nil && !existing.dead && existing.sig == sig {
		if existing.timer != nil {
			existing.timer.Stop()
			existing.timer = nil
		}
		existing.refs++
		p.mu.Unlock()

		// Quick liveness probe: verify the underlying SFTP channel is still responsive.
		if _, err := existing.sftp.Getwd(); err == nil {
			return existing.client, existing.sftp, existing.home, p.makeRelease(existing), nil
		}

		// Stale/broken connection: mark dead, release our ref (which closes if last), and dial fresh.
		p.markDeadAndRelease(existing)
	} else if existing != nil {
		// Host credentials/config changed: retire the old entry once active leases drain.
		delete(p.entries, host.ID)
		existing.dead = true
		if existing.timer != nil {
			existing.timer.Stop()
			existing.timer = nil
		}
		toClose := existing.refs == 0
		p.mu.Unlock()
		if toClose {
			_ = existing.sftp.Close()
			_ = existing.client.Close()
		}
	} else {
		p.mu.Unlock()
	}

	client, err := DialContext(ctx, host, 15*time.Second)
	if err != nil {
		return nil, nil, "", nil, err
	}
	sc, err := client.NewSFTPClient()
	if err != nil {
		_ = client.Close()
		return nil, nil, "", nil, err
	}
	home, err := sc.Getwd()
	if err != nil || strings.TrimSpace(home) == "" {
		home = "/"
	}
	home = path.Clean(home)

	entry := &pooledSFTPEntry{
		hostID: host.ID,
		sig:    sig,
		client: client,
		sftp:   sc,
		home:   home,
		refs:   1,
	}

	p.mu.Lock()
	if prev := p.entries[host.ID]; prev == nil || prev.dead {
		p.entries[host.ID] = entry
	} else {
		// Another goroutine raced and populated the pool; keep ours transient (dead=true so release closes it).
		entry.dead = true
	}
	p.mu.Unlock()

	return client, sc, home, p.makeRelease(entry), nil
}

func (p *SFTPPool) makeRelease(entry *pooledSFTPEntry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			entry.refs--
			if entry.refs > 0 {
				p.mu.Unlock()
				return
			}
			if entry.dead {
				if p.entries[entry.hostID] == entry {
					delete(p.entries, entry.hostID)
				}
				p.mu.Unlock()
				_ = entry.sftp.Close()
				_ = entry.client.Close()
				return
			}
			ttl := p.idleTTL
			entry.timer = time.AfterFunc(ttl, func() {
				p.evictIdle(entry)
			})
			p.mu.Unlock()
		})
	}
}

func (p *SFTPPool) markDeadAndRelease(entry *pooledSFTPEntry) {
	p.mu.Lock()
	entry.dead = true
	if p.entries[entry.hostID] == entry {
		delete(p.entries, entry.hostID)
	}
	entry.refs--
	shouldClose := entry.refs <= 0
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	p.mu.Unlock()
	if shouldClose {
		_ = entry.sftp.Close()
		_ = entry.client.Close()
	}
}

func (p *SFTPPool) evictIdle(entry *pooledSFTPEntry) {
	p.mu.Lock()
	if entry.refs > 0 {
		p.mu.Unlock()
		return
	}
	entry.dead = true
	if p.entries[entry.hostID] == entry {
		delete(p.entries, entry.hostID)
	}
	entry.timer = nil
	p.mu.Unlock()
	_ = entry.sftp.Close()
	_ = entry.client.Close()
}

// Invalidate evicts any cached SFTP session for hostID (e.g. after credentials or network settings change).
func (p *SFTPPool) Invalidate(hostID string) {
	if p == nil || hostID == "" {
		return
	}
	p.mu.Lock()
	entry := p.entries[hostID]
	if entry == nil {
		p.mu.Unlock()
		return
	}
	delete(p.entries, hostID)
	entry.dead = true
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	shouldClose := entry.refs <= 0
	p.mu.Unlock()
	if shouldClose {
		_ = entry.sftp.Close()
		_ = entry.client.Close()
	}
}

// CloseAll closes all idle sessions and marks active sessions for immediate close upon release.
func (p *SFTPPool) CloseAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	var toClose []*pooledSFTPEntry
	for k, e := range p.entries {
		delete(p.entries, k)
		e.dead = true
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		if e.refs <= 0 {
			toClose = append(toClose, e)
		}
	}
	p.mu.Unlock()
	for _, e := range toClose {
		_ = e.sftp.Close()
		_ = e.client.Close()
	}
}
