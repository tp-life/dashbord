package remoteaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	wbevents "github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"

	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/remoteaccess/domain"
)

// Module 是远程访问（remote_access）独立业务模块。
// 遵循方案 §3：独立限界上下文，禁止直接导入其他业务模块包；组网视图、机器凭据、认证代次均通过宿主端口注入。
type Module struct {
	Enabled func() bool // 宿主提供的本机功能开关组合，独立宿主缺省开启。
	st      *Store
	dataDir string
	runner  cmdkit.Runner

	Catalog     NetworkCatalogPort
	Credentials CredentialResolverPort
	Keys        SSHKeyResolver
	AuthState   AuthStatePort
	Bus         *wbevents.Bus

	// 本地能力守卫（服务器模式默认禁用本机安装、服务控制和本机私钥路径读取，沿用宿主能力限制）。
	LocalInstallAllowed  func() error
	LocalServicesAllowed func() error
	FileBrowserAllowed   func() error

	probeCache *probeCache
	sessions   *sessionManager
	sftpPool   *isolatedSFTPPool

	mu              sync.RWMutex
	lastScopeKey    string
	lastDesktopAt   time.Time
	cancelBg        context.CancelFunc
	driveCleanupMu  sync.Mutex
	gatewayMu       sync.Mutex           // 串行修改受管实例，防止同名操作在检查与执行之间交错。
	nativeProcesses map[string]*exec.Cmd // 本机进程句柄仅属于当前宿主生命周期，不参与同步或备份。
	gwTasksMu       sync.Mutex
	gwTasks         map[string]*GatewayTaskState
}

var (
	_ module.Module         = (*Module)(nil)
	_ module.Migrator       = (*Module)(nil)
	_ module.Describer      = (*Module)(nil)
	_ module.Lifecycle      = (*Module)(nil)
	_ module.FeatureBinder  = (*Module)(nil)
	_ host.Registrar        = (*Module)(nil)
	_ wbsyncer.MetaProvider = (*Module)(nil)
)

// New 创建远程访问模块实例。
// 参数 wb 为内核存储，dataDir 为面板数据目录，runner 为本机受控命令执行器（可为 nil）。
func New(wb *wbstore.Store, dataDir string, runner cmdkit.Runner) *Module {
	st := NewStore(wb)
	m := &Module{
		st:            st,
		dataDir:       dataDir,
		runner:        runner,
		Catalog:       StaticNetworkCatalog{},
		probeCache:    newProbeCache(),
		sftpPool:      newIsolatedSFTPPool(),
		lastDesktopAt: time.Now(),
		gwTasks:       make(map[string]*GatewayTaskState),
	}
	m.sessions = newSessionManager(m)
	return m
}

// ID 实现 module.Module，模块与同步 ID 均为 remote_access。
func (m *Module) ID() string { return SyncModRemoteAccess }

// FeatureID 实现 module.FeatureBinder：远程访问归属「组网」功能开关，随其一同启停。
func (m *Module) FeatureID() string { return "network" }

// Store 返回模块持久化仓储（供测试与宿主装配使用）。
func (m *Module) Store() *Store { return m.st }

// Migrations 实现 module.Migrator，从 v1 建立模块表。
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter 实现同步适配器提供者。
func (m *Module) SyncAdapter() wbsyncer.Adapter { return NewSyncAdapter(m.st) }

// Manifest 实现 module.Describer，声明模块能力、事件与宿主依赖。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "远程访问",
		Description:     "基于 Tailscale 组网的快速终端、SFTP 文件传输、VNC/RDP 远程桌面与会话管理",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
		Consumes:        []module.ConsumedCapability{{ID: sshTargetV1, Optional: true, Degradation: "停用主机凭据引用和远端跳转，保留临时直连"}},
		Emits: []module.EventSpec{
			{Type: TypeRemoteAccessChanged, Title: "远程访问配置变更", Description: "设备别名、连接档案、分组、默认绑定或快捷命令变更时发出的实时刷新通知"},
			{Type: TypeSessionChanged, Title: "远程会话状态变更", Description: "仅本机生效的终端或远程桌面会话生命周期状态通知"},
			{Type: TypeTransferChanged, Title: "文件传输状态变更", Description: "仅本机生效的 SFTP 文件传输进度与取消通知"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "capability", Name: "connectors.install", Optional: true, Degradation: "服务器模式禁用本机 RDP 网关一键安装"},
			{Kind: "capability", Name: "local.services", Optional: true, Degradation: "服务器模式禁用本机 RDP 网关服务启停"},
			{Kind: "capability", Name: "fs.browse", Optional: true, Degradation: "服务器模式禁用读取宿主机本机私钥文件路径"},
		},
	}
}

// Register 实现 host.Registrar，接入事件总线与宿主能力限制。
func (m *Module) Register(h host.Context) error {
	m.Bus = h.Bus()
	// 注册阶段完成装配，执行期间不改写凭据端口，保留独立宿主提供的实现。
	if m.Credentials == nil && m.Keys != nil {
		m.Credentials = hostCredentials{SSHKeyResolver: m.Keys, bus: h.Broker()}
	}
	if caps := h.Capabilities(); caps != nil {
		if m.LocalInstallAllowed == nil {
			m.LocalInstallAllowed = func() error { return caps.Check("connectors.install") }
		}
		if m.LocalServicesAllowed == nil {
			m.LocalServicesAllowed = func() error { return caps.Check("local.services") }
		}
		if m.FileBrowserAllowed == nil {
			m.FileBrowserAllowed = func() error { return caps.Check("fs.browse") }
		}
	}
	if m.Bus != nil {
		// 监听面板登出/密码旋转与组网状态变化，立即撤销受影响会话并失效探测缓存。
		m.Bus.Tap(func(ev wbevents.Event) {
			switch ev.Type {
			case "panel.auth_rotated":
				m.OnAuthRotated()
			case "tailscale.changed", "connector.detail":
				m.probeCache.InvalidateAll()
				go m.checkScopeChange(context.Background())
			}
		})
	}
	return nil
}

// Start 实现 module.Starter / module.Lifecycle：幂等启动模块后台任务，
// 在启动时补偿未登记同步队列、将上次未闭合历史标为异常中断、清理过期记录和孤儿虚拟盘目录。
func (m *Module) Start() {
	if m.Enabled != nil && !m.Enabled() {
		return
	}
	m.mu.Lock()
	if m.cancelBg != nil {
		m.mu.Unlock()
		return
	}
	bgCtx, cancel := context.WithCancel(context.Background())
	m.cancelBg = cancel
	m.mu.Unlock()

	m.st.FlushPendingSync()
	_ = m.st.MarkUnclosedHistoryInterrupted()
	if pol, err := m.st.GetPolicy(); err == nil {
		_, _ = m.st.PurgeExpiredHistory(pol.Quotas.HistoryRetentionDays)
	}
	m.cleanupStaleVirtualDrives()

	// 后台定期清理过期历史、过期准备记录、超时断线会话与空闲托管网关。
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				m.sessions.SweepExpired()
				m.sweepIdleGateways(bgCtx)
				if pol, err := m.st.GetPolicy(); err == nil {
					_, _ = m.st.PurgeExpiredHistory(pol.Quotas.HistoryRetentionDays)
				}
			}
		}
	}()
}

// Stop 实现 module.Lifecycle：模块停用或关闭时幂等停止后台协程、断开所有活动会话并释放受管转发与临时盘。
func (m *Module) Stop() {
	_ = m.Close()
}

// Close 幂等关闭所有活动会话、本地转发、SFTP 连接池与临时虚拟盘目录。
func (m *Module) Close() error {
	m.mu.Lock()
	cancel := m.cancelBg
	m.cancelBg = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.gwTasksMu.Lock()
	for _, task := range m.gwTasks {
		if task.cancel != nil {
			task.cancel()
		}
	}
	m.gwTasksMu.Unlock()
	m.gatewayMu.Lock()
	for id, cmd := range m.nativeProcesses {
		_ = cmd.Process.Kill()
		delete(m.nativeProcesses, id)
	}
	m.gatewayMu.Unlock()
	if m.sessions != nil {
		m.sessions.RevokeAllForAuthRotation()
		m.sessions.CloseAll("service_stopped")
	}
	if m.sftpPool != nil {
		m.sftpPool.CloseAll()
	}
	m.cleanupStaleVirtualDrives()
	return nil
}

// OnAuthRotated 在面板注销或口令变更时调用，主动断开旧登录代次的全部流、撤销票据、停止传输并清理 SFTP 连接池。
func (m *Module) OnAuthRotated() {
	if m.sessions != nil {
		m.sessions.RevokeAllForAuthRotation()
	}
	if m.sftpPool != nil {
		m.sftpPool.CloseAll()
	}
}

// OnPolicyChanged 在本机安全策略变更时立即失效探测缓存并撤销不再被授权的会话与转发。
func (m *Module) OnPolicyChanged(pol domain.AccessPolicy) {
	m.probeCache.InvalidateAll()
	if m.sftpPool != nil && !pol.AllowFileTransfer {
		m.sftpPool.CloseAll()
	}
	if m.sessions != nil {
		m.sessions.EnforcePolicy(pol)
	}
}

func (m *Module) checkScopeChange(ctx context.Context) {
	if m.Catalog == nil {
		return
	}
	snap, err := m.Catalog.Snapshot(ctx)
	if err != nil || snap == nil {
		return
	}
	if m.sessions != nil {
		m.sessions.revokeInvalidRoutes(snap)
	}
	newScope := scopeKeyFromSnapshot(snap)
	m.mu.Lock()
	prev := m.lastScopeKey
	m.lastScopeKey = newScope
	m.mu.Unlock()
	if prev != "" && newScope != "" && prev != newScope {
		m.probeCache.InvalidateAll()
		if m.sftpPool != nil {
			m.sftpPool.CloseAll()
		}
		if m.sessions != nil {
			m.sessions.RevokeMismatchedScope(newScope)
		}
		m.emitChanged("组网账号或控制面已切换，已刷新设备目录")
	}
}

func scopeKeyFromSnapshot(snap *NetworkSnapshot) string {
	if snap == nil {
		return ""
	}
	id := domain.DeviceIdentity{
		ControlURL:   snap.ControlURL,
		NetworkID:    snap.NetworkID,
		AccountScope: snap.AccountScope,
	}
	return id.ScopeKey()
}

// currentScopeKey 返回当前组网作用域标识（优先读取实时快照，失败时回退上次记录）。
func (m *Module) currentScopeKey(ctx context.Context) string {
	if m.Catalog != nil {
		if snap, err := m.Catalog.Snapshot(ctx); err == nil && snap != nil {
			if k := scopeKeyFromSnapshot(snap); k != "" {
				m.mu.Lock()
				m.lastScopeKey = k
				m.mu.Unlock()
				return k
			}
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.lastScopeKey
}

func (m *Module) currentAuthGeneration() string {
	if m.AuthState != nil {
		return m.AuthState.AuthGeneration()
	}
	return "default"
}

func (m *Module) isServerProfile() bool {
	if m.AuthState != nil {
		return m.AuthState.IsServerProfile()
	}
	return false
}

func (m *Module) emitChanged(summary string) {
	if m.Bus != nil {
		m.Bus.Publish(wbevents.Event{Type: TypeRemoteAccessChanged, Source: m.ID(), Summary: summary})
	}
}

func (m *Module) emitSessionChanged(sessionID, state string) {
	if m.Bus != nil {
		m.Bus.Publish(wbevents.Event{
			Type:    TypeSessionChanged,
			Source:  m.ID(),
			Summary: "远程会话状态更新",
			Payload: map[string]any{"session_id": sessionID, "state": state},
		})
	}
}

func (m *Module) emitTransferChanged(transferID, state string, written, total int64) {
	if m.Bus != nil {
		m.Bus.Publish(wbevents.Event{
			Type:    TypeTransferChanged,
			Source:  m.ID(),
			Summary: "远程文件传输状态更新",
			Payload: map[string]any{"transfer_id": transferID, "state": state, "written": written, "total": total},
		})
	}
}

func (m *Module) virtualDriveRoot() string {
	if strings.TrimSpace(m.dataDir) == "" {
		return filepath.Join(os.TempDir(), "dashbord-ra-drives")
	}
	return filepath.Join(m.dataDir, "remote-access-drives")
}

func (m *Module) cleanupStaleVirtualDrives() {
	m.driveCleanupMu.Lock()
	defer m.driveCleanupMu.Unlock()
	root := m.virtualDriveRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if m.sessions != nil && m.sessions.IsActive(ent.Name()) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, ent.Name()))
	}
}

// ---------- Client Instance Credential (per-browser random token, server stores SHA-256 digest only) ----------

const clientInstanceCookieName = "dashbord_ra_inst"

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomHexToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ensureClientInstanceDigest 读取或签发绑定当前浏览器实例的随机凭证，并返回其服务端摘要。
// 凭证通过 HttpOnly Cookie 下发，服务端仅保留摘要不存明文；刷新可沿用原实例，跨设备不会共享。
func ensureClientInstanceDigest(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(clientInstanceCookieName); err == nil && len(strings.TrimSpace(c.Value)) >= 32 {
		return hashToken(strings.TrimSpace(c.Value))
	}
	// 允许非浏览器客户端（如自动化测试）通过请求头提供实例凭证。
	if hdr := strings.TrimSpace(r.Header.Get("X-RA-Client-Instance")); len(hdr) >= 16 {
		return hashToken(hdr)
	}
	tok, err := randomHexToken(24)
	if err != nil {
		return ""
	}
	if w != nil {
		http.SetCookie(w, &http.Cookie{
			Name:     clientInstanceCookieName,
			Value:    tok,
			Path:     "/api/remote-access",
			HttpOnly: true,
			Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
			SameSite: http.SameSiteStrictMode,
			MaxAge:   30 * 24 * 3600,
		})
	}
	return hashToken(tok)
}

func readClientInstanceDigest(r *http.Request) string {
	if c, err := r.Cookie(clientInstanceCookieName); err == nil && len(strings.TrimSpace(c.Value)) >= 32 {
		return hashToken(strings.TrimSpace(c.Value))
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-RA-Client-Instance")); len(hdr) >= 16 {
		return hashToken(hdr)
	}
	return ""
}

// validateWeakRefOnChange 遵循方案 §5.2 #4：仅在新建或变更引用目标时校验跨模块引用存在性，允许保留远端同步过来的悬空 ID。
func (m *Module) validateWeakRefOnChange(old *domain.ConnectionProfile, in *domain.ConnectionProfile) error {
	if m.Credentials == nil {
		return nil
	}
	newHostRef := strings.TrimSpace(in.HostRefID)
	if newHostRef != "" && (old == nil || newHostRef != strings.TrimSpace(old.HostRefID)) {
		if !m.Credentials.HostExists(newHostRef) {
			return errors.New("所选关联机器不存在或部署模块不可用，请重新选择凭据来源")
		}
	}
	newKeyRef := strings.TrimSpace(in.SSHKeyRefID)
	if newKeyRef != "" && (old == nil || newKeyRef != strings.TrimSpace(old.SSHKeyRefID)) {
		if !m.Credentials.SSHKeyExists(newKeyRef) {
			return errors.New("所选托管 SSH 密钥不存在，请重新选择密钥")
		}
	}
	return nil
}
