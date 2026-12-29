package remoteaccess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/remoteaccess/domain"
)

const (
	prepareTTL      = 5 * time.Minute
	streamTicketTTL = 45 * time.Second
)

// preparedConnection 表示一次连接准备结果（短期有效，绝不持久化密码或私钥）。
type preparedConnection struct {
	ID                 string               `json:"prepare_id"`
	DeviceID           string               `json:"device_id"`
	DeviceName         string               `json:"device_name"`
	TargetKind         string               `json:"target_kind"`
	TargetKey          string               `json:"target_key"`
	ProfileID          string               `json:"profile_id,omitempty"`
	Purpose            string               `json:"purpose"`
	Protocol           string               `json:"protocol"`
	OpenMode           string               `json:"open_mode"`
	Username           string               `json:"username"`
	Domain             string               `json:"domain,omitempty"`
	Port               int                  `json:"port"`
	AuthType           string               `json:"auth_type"`
	HostRefID          string               `json:"host_ref_id,omitempty"`
	SSHKeyRefID        string               `json:"ssh_key_ref_id,omitempty"`
	LocalKeyPath       string               `json:"local_key_path,omitempty"`
	UseTmux            bool                 `json:"use_tmux"`
	TmuxSessionName    string               `json:"tmux_session_name,omitempty"`
	ReadOnly           bool                 `json:"read_only"`
	Route              domain.RouteSnapshot `json:"route"`
	RouteDisplay       string               `json:"route_display"`
	ScopeKey           string               `json:"scope_key"`
	PolicyVersion      int64                `json:"policy_version"`
	ExpectedHostKey    string               `json:"expected_host_key,omitempty"`
	HostKeyVerified    bool                 `json:"host_key_verified"`
	RequiredFields     []string             `json:"required_fields"`
	Warnings           []string             `json:"warnings,omitempty"`
	CanOneClickConnect bool                 `json:"can_one_click_connect"`
	AllowSaveCred      bool                 `json:"allow_save_credential"`
	ClientDigest       string               `json:"-"`
	AuthGeneration     string               `json:"-"`
	ExpiresAt          time.Time            `json:"expires_at"`
}

type streamTicket struct {
	Token        string
	SessionID    string
	ClientDigest string
	AuthGen      string
	LastSeq      uint64
	ExpiresAt    time.Time
	Consumed     bool
}

// terminalChunk 保存有界续接缓冲中的单条输出及其单调递增序号。
type terminalChunk struct {
	Seq  uint64
	Data []byte
}

// terminalRingBuffer 为单个终端维护行/字节双上限的有界输出缓冲，用于断网刷新后无损补发并标识缺口。
type terminalRingBuffer struct {
	mu       sync.Mutex
	maxBytes int
	maxLines int
	curBytes int
	curLines int
	nextSeq  uint64
	dropped  uint64 // 因超出上限而丢弃的最早序号上界
	chunks   []terminalChunk
}

func newTerminalRingBuffer(maxLines, maxBytes int) *terminalRingBuffer {
	if maxLines <= 0 {
		maxLines = 5000
	}
	if maxBytes <= 0 {
		maxBytes = 4 << 20
	}
	return &terminalRingBuffer{maxLines: maxLines, maxBytes: maxBytes}
}

func (b *terminalRingBuffer) Append(data []byte) uint64 {
	if len(data) == 0 {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.nextSeq
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	lines := 0
	for _, ch := range cp {
		if ch == '\n' {
			lines++
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextSeq++
	seq := b.nextSeq
	b.chunks = append(b.chunks, terminalChunk{Seq: seq, Data: cp})
	b.curBytes += len(cp)
	b.curLines += lines
	for len(b.chunks) > 1 && (b.curBytes > b.maxBytes || b.curLines > b.maxLines) {
		head := b.chunks[0]
		b.chunks = b.chunks[1:]
		b.curBytes -= len(head.Data)
		for _, ch := range head.Data {
			if ch == '\n' {
				b.curLines--
			}
		}
		b.dropped = head.Seq
	}
	return seq
}

// Since 返回严格大于 lastSeq 的所有输出块、是否存在丢失缺口以及最新序号。
func (b *terminalRingBuffer) Since(lastSeq uint64) (chunks []terminalChunk, gap bool, latest uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	latest = b.nextSeq
	if lastSeq < b.dropped {
		gap = true
	}
	// 序号连续，直接截取未读后缀，避免每个实时通知都扫描整个历史。
	if lastSeq < latest {
		n := min(uint64(len(b.chunks)), latest-lastSeq)
		chunks = append(chunks, b.chunks[len(b.chunks)-int(n):]...)
	}
	return chunks, gap, latest
}

// liveSession 封装后端持有的单个运行态会话（与浏览器 WebSocket 彻底解耦）。
type liveSession struct {
	mu sync.Mutex

	Meta             domain.RemoteSession
	TargetKind       string
	TargetKey        string
	TargetAddr       string
	TargetPort       int
	ViaRelay         bool
	AuthorizedRoutes []string
	// 一次性连接上下文（仅保留给桌面重连/原生转发或 SFTP 复用，不落盘、不对外暴露）。
	sshClient    *sshkit.Client
	pty          *sshkit.PTYSession
	dialCancel   context.CancelFunc
	buf          *terminalRingBuffer
	activeWS     *websocket.Conn
	activeWSID   string
	writerStop   context.CancelFunc
	detachTimer  *time.Timer
	localForward net.Listener
	forwardStop  context.CancelFunc
	driveDir     string
	// 仅在活动桌面会话存活期间由内存持有，会话结束立即清空。
	rdpPass    string
	rdpDomain  string
	rdpGateway string
	rdpTLSPin  string

	rdpQuality  string
	quotaKind   string // terminal | desktop | none
	quotaFreed  bool
	historyDone bool

	// 终端输出广播通道，供当前唯一活动 WebSocket 消费。
	outCh chan struct{}
}

type transferRecord struct {
	ID         string     `json:"id"`
	SessionID  string     `json:"session_id"`
	Direction  string     `json:"direction"` // upload | download
	FileName   string     `json:"file_name"`
	RemotePath string     `json:"remote_path"`
	Written    int64      `json:"written"`
	Total      int64      `json:"total"`
	State      string     `json:"state"` // running | done | cancelled | failed
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	cancel     context.CancelFunc
	quotaFreed bool
}

// sessionManager 统一管理准备态、会话配额、控制权、单次流票据与文件传输配额。
type sessionManager struct {
	mod *Module

	mu          sync.Mutex
	prepared    map[string]*preparedConnection
	sessions    map[string]*liveSession
	idempotency map[string]string // clientDigest|requestID -> sessionID
	tickets     map[string]*streamTicket
	transfers   map[string]*transferRecord

	usedTerminals int
	usedDesktops  int
	usedTransfers int
}

func newSessionManager(mod *Module) *sessionManager {
	return &sessionManager{
		mod:         mod,
		prepared:    make(map[string]*preparedConnection),
		sessions:    make(map[string]*liveSession),
		idempotency: make(map[string]string),
		tickets:     make(map[string]*streamTicket),
		transfers:   make(map[string]*transferRecord),
	}
}

func (sm *sessionManager) SavePrepared(p *preparedConnection) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.prepared[p.ID] = p
}

func (sm *sessionManager) GetPrepared(id, clientDigest string) (*preparedConnection, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	p, ok := sm.prepared[id]
	if !ok {
		return nil, fmt.Errorf("%w: 准备上下文不存在或已失效，请重新准备连接", domain.ErrSessionExpired)
	}
	if time.Now().After(p.ExpiresAt) {
		delete(sm.prepared, id)
		return nil, fmt.Errorf("%w: 准备上下文已过期，请重新准备连接", domain.ErrSessionExpired)
	}
	if p.ClientDigest != "" && p.ClientDigest != clientDigest {
		return nil, domain.ErrAuthRequired
	}
	return p, nil
}

func (sm *sessionManager) ConsumePrepared(id string) {
	sm.mu.Lock()
	delete(sm.prepared, id)
	sm.mu.Unlock()
}

// ReserveSession 原子检查并预占并发配额，连接中和保留中的会话均计入限额。
// 若同一发起者提交了相同的幂等 requestID，直接返回已有会话而不重复拨号。
func (sm *sessionManager) ReserveSession(clientDigest, requestID string, ls *liveSession, quotas domain.QuotaPolicy) (*liveSession, bool, error) {
	quotas = quotas.Normalized()
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if requestID != "" {
		idemKey := clientDigest + "|" + requestID
		if existingID, ok := sm.idempotency[idemKey]; ok {
			if existing, exists := sm.sessions[existingID]; exists {
				return existing, true, nil
			}
		}
	}

	switch ls.quotaKind {
	case domain.PurposeTerminal:
		if sm.usedTerminals >= quotas.MaxTerminals {
			return nil, false, fmt.Errorf("%w: 终端会话已达上限（%d）", domain.ErrCapacityExceeded, quotas.MaxTerminals)
		}
		sm.usedTerminals++
	case domain.PurposeDesktop:
		if sm.usedDesktops >= quotas.MaxDesktops {
			return nil, false, fmt.Errorf("%w: 内嵌桌面会话已达上限（%d）", domain.ErrCapacityExceeded, quotas.MaxDesktops)
		}
		sm.usedDesktops++
	}

	sm.sessions[ls.Meta.ID] = ls
	if requestID != "" {
		sm.idempotency[clientDigest+"|"+requestID] = ls.Meta.ID
	}
	return ls, false, nil
}

// ReserveTransfer 原子预占并发传输名额（默认 3）。
func (sm *sessionManager) ReserveTransfer(sessionID, direction, fileName, remotePath string, total int64, cancel context.CancelFunc) (*transferRecord, error) {
	pol, _ := sm.mod.st.GetPolicy()
	maxT := pol.Quotas.Normalized().MaxTransfers

	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.usedTransfers >= maxT {
		return nil, fmt.Errorf("%w: 并发文件传输已达上限（%d）", domain.ErrCapacityExceeded, maxT)
	}
	sm.usedTransfers++
	tr := &transferRecord{
		ID:         uuid.NewString(),
		SessionID:  sessionID,
		Direction:  direction,
		FileName:   fileName,
		RemotePath: remotePath,
		Total:      total,
		State:      "running",
		StartedAt:  time.Now().UTC(),
		cancel:     cancel,
	}
	sm.transfers[tr.ID] = tr
	return tr, nil
}

func (sm *sessionManager) FinishTransfer(id, state string, written int64, errMsg string) {
	sm.mu.Lock()
	tr, ok := sm.transfers[id]
	if !ok {
		sm.mu.Unlock()
		return
	}
	now := time.Now().UTC()
	tr.Written = written
	tr.State = state
	tr.Error = errMsg
	tr.EndedAt = &now
	if !tr.quotaFreed {
		tr.quotaFreed = true
		if sm.usedTransfers > 0 {
			sm.usedTransfers--
		}
	}
	total := tr.Total
	sm.mu.Unlock()
	sm.mod.emitTransferChanged(id, state, written, total)
}

func (sm *sessionManager) UpdateTransferProgress(id string, written int64) {
	sm.mu.Lock()
	if tr, ok := sm.transfers[id]; ok && tr.State == "running" {
		tr.Written = written
	}
	sm.mu.Unlock()
}

func (sm *sessionManager) CancelTransfer(id string) bool {
	sm.mu.Lock()
	tr, ok := sm.transfers[id]
	if !ok {
		sm.mu.Unlock()
		return false
	}
	cancel := tr.cancel
	written := tr.Written
	sm.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	sm.FinishTransfer(id, "cancelled", written, "已取消传输")
	return true
}

func (sm *sessionManager) isSessionOwnedLocked(sessionID, clientDigest string) bool {
	ls, ok := sm.sessions[sessionID]
	if !ok {
		return false
	}
	ls.mu.Lock()
	owner := ls.Meta.ClientDigest
	ls.mu.Unlock()
	return owner == "" || owner == clientDigest
}

func (sm *sessionManager) GetTransferForClient(id, clientDigest string) (*transferRecord, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	tr, ok := sm.transfers[id]
	if !ok {
		return nil, nil
	}
	if !sm.isSessionOwnedLocked(tr.SessionID, clientDigest) {
		return nil, domain.ErrAuthRequired
	}
	cp := *tr
	cp.cancel = nil
	return &cp, nil
}

func (sm *sessionManager) CancelTransferForClient(id, clientDigest string) (bool, error) {
	sm.mu.Lock()
	tr, ok := sm.transfers[id]
	if !ok {
		sm.mu.Unlock()
		return false, nil
	}
	if !sm.isSessionOwnedLocked(tr.SessionID, clientDigest) {
		sm.mu.Unlock()
		return false, domain.ErrAuthRequired
	}
	sm.mu.Unlock()
	return sm.CancelTransfer(id), nil
}

func (sm *sessionManager) ListTransfersForClient(sessionID, clientDigest string) []*transferRecord {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	var out []*transferRecord
	for _, tr := range sm.transfers {
		if sessionID != "" && tr.SessionID != sessionID {
			continue
		}
		if !sm.isSessionOwnedLocked(tr.SessionID, clientDigest) {
			continue
		}
		cp := *tr
		cp.cancel = nil
		out = append(out, &cp)
	}
	return out
}

func (sm *sessionManager) GetTransfer(id string) (*transferRecord, bool) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	tr, ok := sm.transfers[id]
	if !ok {
		return nil, false
	}
	cp := *tr
	cp.cancel = nil
	return &cp, true
}

func (sm *sessionManager) ListTransfers(sessionID string) []*transferRecord {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	var out []*transferRecord
	for _, tr := range sm.transfers {
		if sessionID != "" && tr.SessionID != sessionID {
			continue
		}
		cp := *tr
		cp.cancel = nil
		out = append(out, &cp)
	}
	return out
}

func (sm *sessionManager) releaseQuotaLocked(ls *liveSession) {
	if ls.quotaFreed {
		return
	}
	ls.quotaFreed = true
	switch ls.quotaKind {
	case domain.PurposeTerminal:
		if sm.usedTerminals > 0 {
			sm.usedTerminals--
		}
	case domain.PurposeDesktop:
		if sm.usedDesktops > 0 {
			sm.usedDesktops--
		}
	}
}

// Get 返回指定会话。
func (sm *sessionManager) Get(id string) (*liveSession, bool) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	ls, ok := sm.sessions[id]
	return ls, ok
}

// IsActive 判断会话是否仍处于未结束状态。
func (sm *sessionManager) IsActive(id string) bool {
	sm.mu.Lock()
	ls, ok := sm.sessions[id]
	sm.mu.Unlock()
	if !ok {
		return false
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.Meta.State != domain.SessionEnded && ls.Meta.State != domain.SessionFailed
}

// ListForClient 仅返回当前客户端实例有权访问的会话摘要（敏感字段与非本人 CheckURL 剥离）。
func (sm *sessionManager) ListForClient(clientDigest string) []domain.RemoteSession {
	sm.mu.Lock()
	list := make([]*liveSession, 0, len(sm.sessions))
	for _, ls := range sm.sessions {
		list = append(list, ls)
	}
	sm.mu.Unlock()

	out := make([]domain.RemoteSession, 0, len(list))
	for _, ls := range list {
		ls.mu.Lock()
		cp := ls.Meta
		// 仅向发起者展示 CheckURL。
		if clientDigest == "" || cp.ClientDigest != clientDigest {
			cp.CheckURL = ""
		}
		owned := cp.ClientDigest == "" || cp.ClientDigest == clientDigest
		ls.mu.Unlock()
		if owned {
			out = append(out, cp)
		}
	}
	return out
}

// IssueStreamTicket 验证归属、登录代次、期限与策略后签发短期单次 WebSocket 接入许可。
func (sm *sessionManager) IssueStreamTicket(sessionID, clientDigest, authGen string, lastSeq uint64, snap *NetworkSnapshot, pol domain.AccessPolicy) (*streamTicket, error) {
	ls, ok := sm.Get(sessionID)
	if !ok {
		return nil, domain.ErrSessionExpired
	}
	ls.mu.Lock()
	metaCopy := ls.Meta
	targetKind := ls.TargetKind
	targetKey := ls.TargetKey
	targetAddr := ls.TargetAddr
	viaRelay := ls.ViaRelay
	ls.mu.Unlock()

	var routes []string
	scopeKey := ""
	if snap != nil {
		routes = snap.AuthorizedRoutes
		scopeKey = scopeKeyFromSnapshot(snap)
	}
	if err := checkRoute(snap, metaCopy.DeviceID, targetKind, targetKey, metaCopy.ScopeKey, metaCopy.Route); err != nil {
		return nil, err
	}
	if err := domain.CanResumeSession(domain.ResumeCheckInput{
		Session:              &metaCopy,
		ClientDigest:         clientDigest,
		CurrentAuthGen:       authGen,
		CurrentScopeKey:      scopeKey,
		CurrentPolicyVersion: pol.PolicyVersion,
		Policy:               pol,
		Now:                  time.Now().UTC(),
		ViaServerRelay:       viaRelay,
		TargetKind:           targetKind,
		TargetKey:            targetKey,
		TargetIP:             targetAddr,
		AuthorizedRoutes:     routes,
	}); err != nil {
		return nil, err
	}

	// 若重新登录后登录代次更新，刷新会话绑定的登录代次。
	ls.mu.Lock()
	ls.Meta.AuthGeneration = authGen
	ls.mu.Unlock()

	tok, err := randomHexToken(24)
	if err != nil {
		return nil, err
	}
	tk := &streamTicket{
		Token:        tok,
		SessionID:    sessionID,
		ClientDigest: clientDigest,
		AuthGen:      authGen,
		LastSeq:      lastSeq,
		ExpiresAt:    time.Now().Add(streamTicketTTL),
	}
	sm.mu.Lock()
	sm.tickets[tok] = tk
	sm.mu.Unlock()
	return tk, nil
}

// ConsumeStreamTicket 原子消费一次性流接入许可；过期、重复使用、会话不匹配或登录代次失效一律拒绝。
func (sm *sessionManager) ConsumeStreamTicket(token, sessionID, clientDigest, currentAuthGen string) (*streamTicket, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	tk, ok := sm.tickets[token]
	if !ok || tk.Consumed {
		return nil, domain.ErrAuthRequired
	}
	delete(sm.tickets, token)
	tk.Consumed = true
	if tk.SessionID != sessionID {
		return nil, domain.ErrAuthRequired
	}
	if time.Now().After(tk.ExpiresAt) {
		return nil, domain.ErrSessionExpired
	}
	if tk.ClientDigest != "" && tk.ClientDigest != clientDigest {
		return nil, domain.ErrAuthRequired
	}
	if tk.AuthGen != "" && currentAuthGen != "" && tk.AuthGen != currentAuthGen {
		return nil, domain.ErrAuthRequired
	}
	return tk, nil
}

// StartInitialDetachTimer 为尚未连接 /stream 的新建会话启动超时回收计时器，
// 防止浏览器在创建会话后崩溃或放弃附着导致并发配额永久泄漏。
func (sm *sessionManager) StartInitialDetachTimer(ls *liveSession, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	ls.mu.Lock()
	if ls.activeWS != nil || ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		ls.mu.Unlock()
		return
	}
	dl := time.Now().UTC().Add(ttl)
	ls.Meta.ResumeDeadline = &dl
	if ls.detachTimer != nil {
		ls.detachTimer.Stop()
	}
	sid := ls.Meta.ID
	ls.detachTimer = time.AfterFunc(ttl, func() {
		ls.mu.Lock()
		stillUnattached := ls.Meta.ResumeDeadline != nil && ls.activeWS == nil && ls.Meta.State != domain.SessionEnded && ls.Meta.State != domain.SessionFailed
		ls.mu.Unlock()
		if stillUnattached {
			sm.EndSession(sid, "detach_timeout", false)
		}
	})
	ls.mu.Unlock()
}

// MarkDetached 在浏览器断开或刷新时释放旧控制端并启动保留倒计时（不会延长既有截止时间）。
func (sm *sessionManager) MarkDetached(ls *liveSession, wsID string) {
	pol, _ := sm.mod.st.GetPolicy()
	quotas := pol.Quotas.Normalized()

	ls.mu.Lock()
	if ls.activeWSID != "" && wsID != "" && ls.activeWSID != wsID {
		// 已被新连接接管，旧连接的收尾不得影响当前新控制端。
		ls.mu.Unlock()
		return
	}
	ls.activeWS = nil
	ls.activeWSID = ""
	if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
		ls.mu.Unlock()
		return
	}
	now := time.Now().UTC()
	ls.Meta.State = domain.SessionResumable
	ls.Meta.DetachedAt = &now

	var ttl time.Duration
	if ls.Meta.Purpose == domain.PurposeDesktop {
		ttl = time.Duration(quotas.DesktopDetachSeconds) * time.Second
	} else {
		ttl = time.Duration(quotas.TerminalDetachMinutes) * time.Minute
	}
	if ls.Meta.ResumeDeadline == nil {
		dl := now.Add(ttl)
		ls.Meta.ResumeDeadline = &dl
	}
	remain := time.Until(*ls.Meta.ResumeDeadline)
	if remain <= 0 {
		ls.mu.Unlock()
		sm.EndSession(ls.Meta.ID, "detach_timeout", false)
		return
	}
	if ls.detachTimer != nil {
		ls.detachTimer.Stop()
	}
	sid := ls.Meta.ID
	ls.detachTimer = time.AfterFunc(remain, func() {
		sm.EndSession(sid, "detach_timeout", false)
	})
	ls.mu.Unlock()
	sm.mod.emitSessionChanged(sid, domain.SessionResumable)
}

// EndSession 幂等结束会话，释放底层 PTY/SSH/转发/虚拟盘、取消计时器并仅释放一次并发配额。
// 参数 killTmux 仅在用户明确确认结束远端 tmux 会话时为 true；否则只脱离 tmux 保留远端任务。
func (sm *sessionManager) EndSession(sessionID, reason string, killTmux bool) bool {
	sm.mu.Lock()
	ls, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return false
	}
	// 使该会话尚未使用的接入票据全部失效。
	for k, tk := range sm.tickets {
		if tk.SessionID == sessionID {
			delete(sm.tickets, k)
		}
	}
	sm.releaseQuotaLocked(ls)
	sm.mu.Unlock()

	ls.mu.Lock()
	alreadyEnded := ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed
	if !alreadyEnded {
		now := time.Now().UTC()
		if reason == "failed" || reason == "dial_failed" || reason == "auth_failed" {
			ls.Meta.State = domain.SessionFailed
		} else {
			ls.Meta.State = domain.SessionEnded
		}
		ls.Meta.EndedAt = &now
		ls.Meta.TerminationReason = reason
		ls.Meta.ResumeDeadline = nil
		ls.Meta.CheckURL = ""
	}
	if ls.detachTimer != nil {
		ls.detachTimer.Stop()
		ls.detachTimer = nil
	}
	dialCancel := ls.dialCancel
	ls.dialCancel = nil
	ws := ls.activeWS
	ls.activeWS = nil
	ls.activeWSID = ""
	pty := ls.pty
	ls.pty = nil
	sshCli := ls.sshClient
	ls.sshClient = nil
	fwd := ls.localForward
	ls.localForward = nil
	fwdStop := ls.forwardStop
	ls.forwardStop = nil
	driveDir := ls.driveDir
	ls.driveDir = ""
	tmuxName := ls.Meta.TmuxSession
	useTmux := ls.Meta.UseTmux
	// 已结束会话只保留短期状态元数据，屏幕内容和通道不应等到清扫周期才释放。
	ls.buf = nil
	ls.outCh = nil
	if ls.writerStop != nil {
		ls.writerStop()
		ls.writerStop = nil
	}
	ls.rdpPass = ""
	needHistory := !ls.historyDone
	ls.historyDone = true
	finalState := ls.Meta.State
	ls.mu.Unlock()

	if dialCancel != nil {
		dialCancel()
	}
	if ws != nil {
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, reason), time.Now().Add(time.Second))
		_ = ws.Close()
	}
	if killTmux && useTmux && tmuxName != "" && sshCli != nil {
		_, _ = sshCli.Run("tmux kill-session -t " + sshkit.ShellQuote(tmuxName))
	}
	if pty != nil {
		_ = pty.Close()
	}
	if sshCli != nil {
		_ = sshCli.Close()
	}
	if fwdStop != nil {
		fwdStop()
	}
	if fwd != nil {
		_ = fwd.Close()
	}
	if driveDir != "" {
		_ = removeDirSafe(driveDir)
	}
	// 取消隶属于该会话的所有进行中传输。
	sm.cancelSessionTransfers(sessionID)

	if needHistory {
		histResult := "closed"
		errCat := ""
		switch reason {
		case "policy_revoked", "scope_changed", "auth_rotated":
			histResult = "revoked"
			errCat = reason
		case "service_stopped":
			histResult = "interrupted"
			errCat = reason
		case "failed", "dial_failed", "auth_failed":
			histResult = "failed"
			errCat = reason
		}
		_ = sm.mod.st.FinishHistory(sessionID, histResult, errCat)
	}
	sm.mod.emitSessionChanged(sessionID, finalState)
	return true
}

func (sm *sessionManager) cancelSessionTransfers(sessionID string) {
	sm.mu.Lock()
	var ids []string
	for id, tr := range sm.transfers {
		if tr.SessionID == sessionID && tr.State == "running" {
			ids = append(ids, id)
		}
	}
	sm.mu.Unlock()
	for _, id := range ids {
		sm.CancelTransfer(id)
	}
}

// RevokeAllForAuthRotation 在面板锁定或注销时调用：主动断开全部实时流、清空一次性票据、取消文件传输，
// 会话转入可续接态（需重新登录并验证原客户端实例归属后方可在原期限内续接）。
func (sm *sessionManager) RevokeAllForAuthRotation() {
	sm.mu.Lock()
	sm.tickets = make(map[string]*streamTicket)
	sm.prepared = make(map[string]*preparedConnection)
	list := make([]*liveSession, 0, len(sm.sessions))
	for _, ls := range sm.sessions {
		list = append(list, ls)
	}
	var activeTransfers []string
	for id, tr := range sm.transfers {
		if tr.State == "running" {
			activeTransfers = append(activeTransfers, id)
		}
	}
	sm.mu.Unlock()

	for _, id := range activeTransfers {
		sm.CancelTransfer(id)
	}
	for _, ls := range list {
		ls.mu.Lock()
		ws := ls.activeWS
		wsID := ls.activeWSID
		state := ls.Meta.State
		fwd := ls.localForward
		ls.localForward = nil
		fwdStop := ls.forwardStop
		ls.forwardStop = nil
		ls.Meta.LocalForwardAddr = ""
		ls.mu.Unlock()
		if fwdStop != nil {
			fwdStop()
		}
		if fwd != nil {
			_ = fwd.Close()
		}
		if ws != nil {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "auth_rotated"), time.Now().Add(time.Second))
			_ = ws.Close()
		}
		if state == domain.SessionConnecting || state == domain.SessionPendingConfirm {
			sm.EndSession(ls.Meta.ID, "auth_rotated", false)
		} else if state == domain.SessionConnected {
			sm.MarkDetached(ls, wsID)
		}
	}
}

// EnforcePolicy 在本机安全策略变更时立即停止不再被授权的活动会话与转发。
func (sm *sessionManager) EnforcePolicy(pol domain.AccessPolicy) {
	sm.mu.Lock()
	list := make([]*liveSession, 0, len(sm.sessions))
	for _, ls := range sm.sessions {
		list = append(list, ls)
	}
	sm.mu.Unlock()

	var liveRoutes []string
	if sm.mod != nil && sm.mod.Catalog != nil {
		if snap, err := sm.mod.Catalog.Snapshot(context.Background()); err == nil && snap != nil {
			liveRoutes = snap.AuthorizedRoutes
		}
	}

	for _, ls := range list {
		ls.mu.Lock()
		active := ls.Meta.State != domain.SessionEnded && ls.Meta.State != domain.SessionFailed
		routes := liveRoutes

		req := domain.AccessRequest{
			TargetKind:       ls.TargetKind,
			TargetKey:        ls.TargetKey,
			TargetIP:         ls.TargetAddr,
			Protocol:         ls.Meta.Protocol,
			Purpose:          ls.Meta.Purpose,
			ViaServerRelay:   ls.ViaRelay,
			AuthorizedRoutes: routes,
		}
		ls.mu.Unlock()
		if !active {
			continue
		}
		if err := domain.EvaluateAccess(pol, req); err != nil {
			sm.EndSession(ls.Meta.ID, "policy_revoked", false)
		}
	}
}

// RevokeMismatchedScope 在切换组网账号或控制面时立即销毁属于旧作用域的会话及续接资格。
func (sm *sessionManager) RevokeMismatchedScope(newScope string) {
	sm.mu.Lock()
	list := make([]*liveSession, 0, len(sm.sessions))
	for _, ls := range sm.sessions {
		list = append(list, ls)
	}
	sm.mu.Unlock()

	for _, ls := range list {
		ls.mu.Lock()
		mismatch := ls.Meta.ScopeKey != "" && ls.Meta.ScopeKey != newScope
		active := ls.Meta.State != domain.SessionEnded && ls.Meta.State != domain.SessionFailed
		ls.mu.Unlock()
		if active && mismatch {
			sm.EndSession(ls.Meta.ID, "scope_changed", false)
		}
	}
}

// CloseAll 终止全部会话（用于服务关闭或停用模块）。
func (sm *sessionManager) CloseAll(reason string) {
	sm.mu.Lock()
	ids := make([]string, 0, len(sm.sessions))
	for id := range sm.sessions {
		ids = append(ids, id)
	}
	sm.mu.Unlock()
	for _, id := range ids {
		sm.EndSession(id, reason, false)
	}
}

// SweepExpired 清理过期的准备上下文、一次性票据、超时可续接会话、过期文件传输记录及已结束的历史会话内存项。
func (sm *sessionManager) SweepExpired() {
	now := time.Now()
	var expiredResumable []string
	sm.mu.Lock()
	for id, p := range sm.prepared {
		if now.After(p.ExpiresAt) {
			delete(sm.prepared, id)
		}
	}
	for tok, tk := range sm.tickets {
		if now.After(tk.ExpiresAt) {
			delete(sm.tickets, tok)
		}
	}
	for id, tr := range sm.transfers {
		if tr.State != "running" && tr.EndedAt != nil && now.Sub(*tr.EndedAt) > 10*time.Minute {
			delete(sm.transfers, id)
		}
	}
	for id, ls := range sm.sessions {
		ls.mu.Lock()
		ended := (ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed) &&
			ls.Meta.EndedAt != nil && now.Sub(*ls.Meta.EndedAt) > 10*time.Minute
		resumableExpired := ls.Meta.State == domain.SessionResumable && ls.activeWS == nil &&
			ls.Meta.ResumeDeadline != nil && now.After(*ls.Meta.ResumeDeadline)
		ls.mu.Unlock()
		if ended {
			delete(sm.sessions, id)
		} else if resumableExpired {
			expiredResumable = append(expiredResumable, id)
		}
	}
	for k, sid := range sm.idempotency {
		if _, ok := sm.sessions[sid]; !ok {
			delete(sm.idempotency, k)
		}
	}
	sm.mu.Unlock()

	for _, sid := range expiredResumable {
		sm.EndSession(sid, "detach_timeout", false)
	}
}

// QuotaStats 返回当前并发占用情况（供环境页与测试观测）。
func (sm *sessionManager) QuotaStats() (terminals, desktops, transfers int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.usedTerminals, sm.usedDesktops, sm.usedTransfers
}

// ActiveDesktopCount 返回当前未结束的内嵌桌面数量（用于网关停机前影响提示）。
func (sm *sessionManager) ActiveDesktopCount() int {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.usedDesktops
}

func removeDirSafe(dir string) error {
	if dir == "" || dir == "/" {
		return errors.New("refuse to remove root")
	}
	return removeAllPath(dir)
}

// revokeInvalidRoutes 从快照 snap（*NetworkSnapshot）重新解析活动目标。无返回值，身份或路径不一致时关闭会话。
// 先复制指针再逐个加锁，避免结束会话回收计时器或通道时重复获得管理器锁。
func (sm *sessionManager) revokeInvalidRoutes(snap *NetworkSnapshot) {
	sm.mu.Lock()
	list := make([]*liveSession, 0, len(sm.sessions))
	for _, ls := range sm.sessions {
		list = append(list, ls)
	}
	sm.mu.Unlock()
	for _, ls := range list {
		ls.mu.Lock()
		meta, kind, key := ls.Meta, ls.TargetKind, ls.TargetKey
		ls.mu.Unlock()
		if checkRoute(snap, meta.DeviceID, kind, key, meta.ScopeKey, meta.Route) != nil {
			sm.EndSession(meta.ID, "route_changed", false)
		}
	}
}
