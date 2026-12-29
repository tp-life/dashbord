package remoteaccess

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

type isolatedSFTPEntry struct {
	key        string
	sshClient  *sshkit.Client
	sftpClient *sftp.Client
	home       string
	refs       int
	dead       bool
	timer      *time.Timer
	ownsSSH    bool
}

// isolatedSFTPPool 按目标、执行路径、身份、登录代次与策略版本隔离 SFTP 连接，撤权或注销立即回收。
type isolatedSFTPPool struct {
	mu      sync.Mutex
	entries map[string]*isolatedSFTPEntry
	idleTTL time.Duration
}

func newIsolatedSFTPPool() *isolatedSFTPPool {
	return &isolatedSFTPPool{
		entries: make(map[string]*isolatedSFTPEntry),
		idleTTL: 90 * time.Second,
	}
}

// AcquireFromSession 复用会话已建立的 SSH 传输通道开启或借用隔离的 SFTP 子系统。
// 文件操作失败只返回错误，绝不关闭所属终端会话。
func (p *isolatedSFTPPool) AcquireFromSession(ls *liveSession, authGen string, policyVer int64) (*sftp.Client, string, func(), error) {
	if ls == nil {
		return nil, "", nil, errors.New("会话不存在")
	}
	ls.mu.Lock()
	cli := ls.sshClient
	key := fmt.Sprintf("sess:%s|%s|%s|%s|%d", ls.Meta.ID, ls.Meta.Route.ExecMode, ls.Meta.Route.ExecHostID, authGen, policyVer)
	ls.mu.Unlock()
	if cli == nil {
		return nil, "", nil, errors.New("当前会话尚未建立 SSH 连接，无法打开 SFTP 文件通道（VNC/RDP 会话需使用 SSH 档案或独立文件入口）")
	}
	return p.acquireWithClient(key, cli, false)
}

func (p *isolatedSFTPPool) acquireWithClient(key string, cli *sshkit.Client, ownsSSH bool) (*sftp.Client, string, func(), error) {
	p.mu.Lock()
	if e, ok := p.entries[key]; ok && !e.dead {
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		e.refs++
		p.mu.Unlock()
		if _, err := e.sftpClient.Getwd(); err == nil {
			return e.sftpClient, e.home, p.makeRelease(e), nil
		}
		p.markDeadAndRelease(e)
	} else {
		p.mu.Unlock()
	}

	sc, err := cli.NewSFTPClient()
	if err != nil {
		if ownsSSH {
			_ = cli.Close()
		}
		return nil, "", nil, fmt.Errorf("目标不支持或拒绝开启 SFTP 子系统: %w", err)
	}
	home, err := sc.Getwd()
	if err != nil || strings.TrimSpace(home) == "" {
		home = "/"
	}
	home = path.Clean(home)

	entry := &isolatedSFTPEntry{
		key:        key,
		sshClient:  cli,
		sftpClient: sc,
		home:       home,
		refs:       1,
		ownsSSH:    ownsSSH,
	}
	p.mu.Lock()
	if prev := p.entries[key]; prev == nil || prev.dead {
		p.entries[key] = entry
	} else {
		entry.dead = true
	}
	p.mu.Unlock()
	return sc, home, p.makeRelease(entry), nil
}

func (p *isolatedSFTPPool) makeRelease(e *isolatedSFTPEntry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			e.refs--
			if e.refs > 0 {
				p.mu.Unlock()
				return
			}
			if e.dead {
				if p.entries[e.key] == e {
					delete(p.entries, e.key)
				}
				p.mu.Unlock()
				_ = e.sftpClient.Close()
				if e.ownsSSH && e.sshClient != nil {
					_ = e.sshClient.Close()
				}
				return
			}
			e.timer = time.AfterFunc(p.idleTTL, func() {
				p.evictIdle(e)
			})
			p.mu.Unlock()
		})
	}
}

func (p *isolatedSFTPPool) markDeadAndRelease(e *isolatedSFTPEntry) {
	p.mu.Lock()
	e.dead = true
	if p.entries[e.key] == e {
		delete(p.entries, e.key)
	}
	e.refs--
	shouldClose := e.refs <= 0
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	p.mu.Unlock()
	if shouldClose {
		_ = e.sftpClient.Close()
		if e.ownsSSH && e.sshClient != nil {
			_ = e.sshClient.Close()
		}
	}
}

func (p *isolatedSFTPPool) evictIdle(e *isolatedSFTPEntry) {
	p.mu.Lock()
	if e.refs > 0 {
		p.mu.Unlock()
		return
	}
	e.dead = true
	if p.entries[e.key] == e {
		delete(p.entries, e.key)
	}
	e.timer = nil
	p.mu.Unlock()
	_ = e.sftpClient.Close()
	if e.ownsSSH && e.sshClient != nil {
		_ = e.sshClient.Close()
	}
}

// CloseAll 立即回收所有空闲连接，并标记活动连接在释放后即刻关闭。
func (p *isolatedSFTPPool) CloseAll() {
	p.mu.Lock()
	var toClose []*isolatedSFTPEntry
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
		_ = e.sftpClient.Close()
		if e.ownsSSH && e.sshClient != nil {
			_ = e.sshClient.Close()
		}
	}
}

// acquireSessionSFTP 验证文件传输权限与归属后返回 SFTP 客户端；独立文件会话同样走此路径。
func (m *Module) acquireSessionSFTP(ctx context.Context, sessionID, clientDigest string) (*sftp.Client, string, func(), error) {
	pol, err := m.st.GetPolicy()
	if err != nil {
		return nil, "", nil, err
	}
	if !pol.AllowFileTransfer {
		return nil, "", nil, fmt.Errorf("%w: 本机安全策略已关闭文件传输能力", domain.ErrPolicyDenied)
	}
	ls, ok := m.sessions.Get(sessionID)
	if !ok {
		return nil, "", nil, fmt.Errorf("%w: 会话不存在或已过期", domain.ErrSessionExpired)
	}
	ls.mu.Lock()
	ownerDigest := ls.Meta.ClientDigest
	state := ls.Meta.State
	ls.mu.Unlock()
	if ownerDigest != "" && ownerDigest != clientDigest {
		return nil, "", nil, fmt.Errorf("%w: 无权访问其他客户端的会话文件通道", domain.ErrAuthRequired)
	}
	if state == domain.SessionEnded || state == domain.SessionFailed {
		return nil, "", nil, fmt.Errorf("%w: 会话已结束", domain.ErrSessionExpired)
	}
	// SSH 授权不蕴含文件访问，复用连接前仍须取得该目标的 SFTP 独立授权。
	current, err := m.recheckAccess(ctx, ls, true)
	if err != nil {
		return nil, "", nil, err
	}
	return m.sftpPool.AcquireFromSession(ls, m.currentAuthGeneration(), current.PolicyVersion)
}
