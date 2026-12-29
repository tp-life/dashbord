package remoteaccess

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sftpkit"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/wsx"
	"dashbord/modules/remoteaccess/domain"
)

// Mount 将远程访问模块的全部 HTTP 与 WebSocket 路由挂载到 /api/remote-access 下。
func (m *Module) Mount(r chi.Router) {
	r.Route("/remote-access", func(r chi.Router) {
		// 父开关只负责组网路由，单独关闭远程访问时也阻断所有入口和新票据。
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if m.Enabled != nil && !m.Enabled() {
					httpx.WriteJSON(w, http.StatusConflict, map[string]string{"module": m.ID(), "error": "远程访问已停用"})
					return
				}
				next.ServeHTTP(w, req)
			})
		})
		// 设备目录与按需检测
		r.Get("/devices", m.handleListDevices)
		r.Post("/devices", m.handleCreateDevice)
		r.Post("/devices/reorder", m.handleBatchReorder(EntityDevice))
		r.Get("/devices/{id}", m.handleGetDevice)
		r.Put("/devices/{id}", m.handleUpdateDevice)
		r.Delete("/devices/{id}", m.handleDeleteDevice)
		r.Post("/devices/{id}/probe", m.handleProbeDevice)

		// 连接档案、默认绑定、分组、成员与快捷命令
		r.Get("/profiles", m.handleListProfiles)
		r.Post("/profiles", m.handleCreateProfile)
		r.Get("/profiles/{id}", m.handleGetProfile)
		r.Put("/profiles/{id}", m.handleUpdateProfile)
		r.Delete("/profiles/{id}", m.handleDeleteProfile)
		r.Delete("/profiles/{id}/credential", m.handleClearProfileCredential)
		r.Post("/profiles/{id}/unseal", m.handleUnsealProfile)

		r.Get("/defaults", m.handleListDefaults)
		r.Post("/defaults", m.handleSetDefault)
		r.Put("/defaults", m.handleSetDefault)

		r.Get("/groups", m.handleListGroups)
		r.Post("/groups", m.handleSaveGroup)
		r.Post("/groups/reorder", m.handleBatchReorder(EntityGroup))
		r.Get("/groups/{id}", m.handleGetGroup)
		r.Put("/groups/{id}", m.handleSaveGroup)
		r.Delete("/groups/{id}", m.handleDeleteGroup)

		r.Get("/members", m.handleListMembers)
		r.Post("/members", m.handleUpsertMember)
		r.Post("/members/reorder", m.handleBatchReorder(EntityMember))
		r.Delete("/members/{id}", m.handleDeleteMember)

		r.Get("/commands", m.handleListCommands)
		r.Post("/commands", m.handleSaveCommand)
		r.Post("/commands/reorder", m.handleBatchReorder(EntityCommand))
		r.Get("/commands/{id}", m.handleGetCommand)
		r.Put("/commands/{id}", m.handleSaveCommand)
		r.Delete("/commands/{id}", m.handleDeleteCommand)

		// 连接准备与会话生命周期
		r.Post("/connections/prepare", m.handlePrepareConnection)
		r.Post("/sessions", m.handleCreateSession)
		r.Get("/sessions", m.handleListSessions)
		r.Get("/sessions/{id}", m.handleGetSession)
		r.Put("/sessions/{id}", m.handleUpdateSession)
		r.Delete("/sessions/{id}", m.handleDeleteSession)
		r.Post("/sessions/{id}/attach", m.handleAttachSession)
		r.Get("/sessions/{id}/stream", m.handleSessionStream)
		r.Post("/sessions/{id}/launch", m.handleLaunchNative)

		// 会话内 / 独立 SFTP 文件操作与传输控制
		r.Route("/sessions/{id}/files", func(r chi.Router) {
			r.Get("/list", m.handleFilesList)
			r.Get("/search", m.handleFilesSearch)
			r.Get("/read", m.handleFilesRead)
			r.Put("/write", m.handleFilesWrite)
			r.Post("/create", m.handleFilesCreate)
			r.Post("/upload", m.handleFilesUpload)
			r.Get("/download", m.handleFilesDownload)
			r.Post("/mkdir", m.handleFilesMkdir)
			r.Post("/rename", m.handleFilesRename)
			r.Post("/delete", m.handleFilesDelete)
		})
		// RDP 会话隔离虚拟盘文件操作（仅当本机允许文件传输且网关启用虚拟盘时可用）
		r.Route("/sessions/{id}/drive", func(r chi.Router) {
			r.Get("/list", m.handleDriveList)
			r.Post("/upload", m.handleDriveUpload)
			r.Get("/download", m.handleDriveDownload)
			r.Post("/delete", m.handleDriveDelete)
		})
		r.Get("/transfers", m.handleListTransfers)
		r.Get("/transfers/{id}", m.handleGetTransfer)
		r.Delete("/transfers/{id}", m.handleCancelTransfer)

		// 审计历史、本机策略、信任指纹、环境检测与网关运维
		r.Get("/history", m.handleListHistory)
		r.Delete("/history", m.handleClearHistory)

		r.Get("/policy", m.handleGetPolicy)
		r.Put("/policy", m.handleSavePolicy)

		r.Get("/preferences", m.handleGetPreferences)
		r.Put("/preferences", m.handleSavePreferences)

		r.Get("/trust", m.handleListTrust)
		r.Post("/trust", m.handleSaveTrust)
		r.Delete("/trust/{id}", m.handleDeleteTrust)

		r.Get("/environment", m.handleEnvironment)

		r.Get("/gateways", m.handleListGateways)
		r.Post("/gateways", m.handleSaveGateway)
		r.Put("/gateways/{id}", m.handleSaveGateway)
		r.Delete("/gateways/{id}", m.handleDeleteGateway)
		r.Post("/gateways/{id}/actions", m.handleGatewayAction)
		r.Get("/gateways/tasks/{taskId}", m.handleGetGatewayTask)
		r.Post("/gateways/tasks/{taskId}/cancel", m.handleCancelGatewayTask)
	})
}

func writeAPIError(w http.ResponseWriter, err error) {
	status, code := classifyDomainError(err)
	payload := map[string]any{
		"error": err.Error(),
		"code":  code,
	}
	var vErr *domain.VersionConflictError
	if errors.As(err, &vErr) && vErr.CurrentVersion > 0 {
		payload["current_version"] = vErr.CurrentVersion
	}
	httpx.WriteJSON(w, status, payload)
}

func classifyDomainError(err error) (int, string) {
	switch {
	case errors.Is(err, domain.ErrAuthRequired):
		return http.StatusUnauthorized, "AUTH_REQUIRED"
	case errors.Is(err, domain.ErrPolicyDenied):
		return http.StatusForbidden, "POLICY_DENIED"
	case errors.Is(err, domain.ErrNoRoute):
		return http.StatusForbidden, "NO_ROUTE"
	case errors.Is(err, domain.ErrIdentityChanged), errors.Is(err, domain.ErrCredentialSealed), errors.Is(err, domain.ErrScopeMismatch):
		return http.StatusConflict, "IDENTITY_CHANGED"
	case errors.Is(err, domain.ErrVersionConflict), errors.Is(err, sftpkit.ErrVersionConflict):
		return http.StatusConflict, "VERSION_CONFLICT"
	case errors.Is(err, domain.ErrSessionExpired):
		return http.StatusGone, "SESSION_EXPIRED"
	case errors.Is(err, domain.ErrCapacityExceeded):
		return http.StatusTooManyRequests, "CAPACITY_EXCEEDED"
	case errors.Is(err, sql.ErrNoRows):
		return http.StatusNotFound, "NOT_FOUND"
	case errors.Is(err, domain.ErrInvalidInput):
		return http.StatusBadRequest, "INVALID_INPUT"
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "TARGET_TIMEOUT"
	default:
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "guacd") || strings.Contains(msg, "网关") {
			return http.StatusServiceUnavailable, "GATEWAY_UNAVAILABLE"
		}
		if strings.Contains(msg, "timeout") || strings.Contains(msg, "i/o timeout") {
			return http.StatusGatewayTimeout, "TARGET_TIMEOUT"
		}
		return http.StatusBadRequest, "BAD_REQUEST"
	}
}

// ---------- Device Catalog View ----------

// DeviceView 是面向前端工作区、节点行、首页与搜索的聚合设备视图。
type DeviceView struct {
	ID                  string                      `json:"id"`
	Identity            domain.DeviceIdentity       `json:"identity"`
	DisplayName         string                      `json:"display_name"`
	HostName            string                      `json:"host_name"`
	Alias               string                      `json:"alias,omitempty"`
	DNSName             string                      `json:"dns_name,omitempty"`
	OS                  string                      `json:"os,omitempty"`
	IPs                 []string                    `json:"ips"`
	PrimaryIP           string                      `json:"primary_ip,omitempty"`
	Routes              []string                    `json:"routes,omitempty"`
	Tags                []string                    `json:"tags,omitempty"`
	Online              bool                        `json:"online"`
	Active              bool                        `json:"active"`
	Direct              bool                        `json:"direct"`
	Relay               string                      `json:"relay,omitempty"`
	IsSelf              bool                        `json:"is_self,omitempty"`
	InCurrentScope      bool                        `json:"in_current_scope"`
	Favorite            bool                        `json:"favorite"`
	SortOrder           int                         `json:"sort_order"`
	Notes               string                      `json:"notes,omitempty"`
	SubnetCIDR          string                      `json:"subnet_cidr,omitempty"`
	Version             int                         `json:"version"`
	CandidateHostID     string                      `json:"candidate_host_id,omitempty"`
	CandidateHostName   string                      `json:"candidate_host_name,omitempty"`
	RecommendedDesktop  string                      `json:"recommended_desktop"` // rdp | vnc
	RecommendedTerminal string                      `json:"recommended_terminal"`
	GroupIDs            []string                    `json:"group_ids,omitempty"`
	Profiles            []*domain.ConnectionProfile `json:"profiles,omitempty"`
	DefaultProfiles     map[string]string           `json:"default_profiles,omitempty"` // purpose -> profile_id
	Saved               bool                        `json:"saved"`
	LastConnectedAt     *time.Time                  `json:"last_connected_at,omitempty"`
	ExecSourceLabel     string                      `json:"exec_source_label"`
	RelayAuthorized     bool                        `json:"relay_authorized"`
	AvailableActions    []string                    `json:"available_actions"`
}

func (m *Module) buildDeviceCatalog(ctx context.Context) (*NetworkSnapshot, []DeviceView, error) {
	var snap *NetworkSnapshot
	if m.Catalog != nil {
		snap, _ = m.Catalog.Snapshot(ctx)
	}
	if snap == nil {
		snap = &NetworkSnapshot{BackendState: "NoState", Where: "本机"}
	}
	pol, _ := m.st.GetPolicy()
	savedDevices, _ := m.st.ListDevices()
	profiles, _ := m.st.ListProfiles("")
	defaults, _ := m.st.ListDefaults()
	members, _ := m.st.ListMembers("")

	savedByID := make(map[string]*domain.RemoteDevice, len(savedDevices))
	for _, d := range savedDevices {
		savedByID[d.ID] = d
	}
	profByDev := make(map[string][]*domain.ConnectionProfile)
	for _, p := range profiles {
		profByDev[p.DeviceID] = append(profByDev[p.DeviceID], p)
	}
	defByDev := make(map[string]map[string]string)
	for _, df := range defaults {
		if defByDev[df.DeviceID] == nil {
			defByDev[df.DeviceID] = make(map[string]string)
		}
		defByDev[df.DeviceID][df.Purpose] = df.ProfileID
	}
	grpByDev := make(map[string][]string)
	for _, mem := range members {
		if mem.ItemType == "device" {
			grpByDev[mem.ItemID] = append(grpByDev[mem.ItemID], mem.GroupID)
		}
	}

	curScope := scopeKeyFromSnapshot(snap)
	sourceLabel := snap.Where
	if sourceLabel == "" {
		sourceLabel = "本机"
	}
	if m.isServerProfile() {
		sourceLabel = "Dashbord 服务器（中转）"
	}

	seen := make(map[string]bool)
	views := make([]DeviceView, 0, len(snap.Peers)+len(savedDevices))

	for _, peer := range snap.Peers {
		ident := domain.DeviceIdentity{
			ControlURL:   snap.ControlURL,
			NetworkID:    snap.NetworkID,
			AccountScope: snap.AccountScope,
			TargetKind:   domain.TargetKindNode,
			TargetKey:    peer.NodeID,
		}.Normalize()
		if ident.TargetKey == "" {
			continue
		}
		id := ident.SyncEntityID()
		seen[id] = true

		saved := savedByID[id]
		primaryIP := pickPrimaryIP(peer.IPs)
		osStr := peer.OS
		if osStr == "" && saved != nil {
			osStr = saved.OSHint
		}
		dispName := peer.HostName
		if saved != nil && strings.TrimSpace(saved.Alias) != "" {
			dispName = saved.Alias
		}
		if dispName == "" {
			dispName = primaryIP
		}
		v := DeviceView{
			ID:                  id,
			Identity:            ident,
			DisplayName:         dispName,
			HostName:            peer.HostName,
			DNSName:             peer.DNSName,
			OS:                  osStr,
			IPs:                 peer.IPs,
			PrimaryIP:           primaryIP,
			Routes:              peer.Routes,
			Tags:                peer.Tags,
			Online:              peer.Online,
			Active:              peer.Active,
			Direct:              peer.Direct,
			Relay:               peer.Relay,
			IsSelf:              peer.IsSelf,
			InCurrentScope:      true,
			CandidateHostID:     peer.CandidateHostID,
			CandidateHostName:   peer.CandidateHostName,
			RecommendedDesktop:  recommendDesktopProtocol(osStr),
			RecommendedTerminal: recommendTerminalProtocol(osStr),
			GroupIDs:            grpByDev[id],
			Profiles:            profByDev[id],
			DefaultProfiles:     defByDev[id],
			ExecSourceLabel:     sourceLabel,
			RelayAuthorized:     !m.isServerProfile() || (pol.RelayEnabled && isTargetGranted(pol.RelayGrants, ident.TargetKey)),
			AvailableActions:    []string{"terminal", "desktop", "files"},
		}
		if saved != nil {
			v.Saved = true
			v.Alias = saved.Alias
			v.Favorite = saved.Favorite
			v.SortOrder = saved.SortOrder
			v.Notes = saved.Notes
			v.Version = saved.Version
		}
		views = append(views, v)
	}

	// 合并已保存的子网设备及跨设备恢复但尚未在当前实时列表中出现的已保存设备。
	for _, d := range savedDevices {
		if seen[d.ID] {
			continue
		}
		inScope := curScope == "" || d.Identity.ScopeKey() == curScope
		isSubnet := d.Identity.TargetKind == domain.TargetKindSubnet
		online := false
		var ips []string
		primaryIP := ""
		if isSubnet {
			primaryIP = d.Identity.TargetKey
			ips = []string{primaryIP}
			// 子网目标只有在当前网络存在已授权路由覆盖时视为可达候选。
			online = domain.IsAddrInRoutes(primaryIP, snap.AuthorizedRoutes)
		}
		dispName := d.Alias
		if dispName == "" {
			dispName = d.Identity.TargetKey
		}
		views = append(views, DeviceView{
			ID:                  d.ID,
			Identity:            d.Identity,
			DisplayName:         dispName,
			HostName:            d.Identity.TargetKey,
			Alias:               d.Alias,
			OS:                  d.OSHint,
			IPs:                 ips,
			PrimaryIP:           primaryIP,
			Online:              online,
			InCurrentScope:      inScope,
			Favorite:            d.Favorite,
			SortOrder:           d.SortOrder,
			Notes:               d.Notes,
			SubnetCIDR:          d.SubnetCIDR,
			Version:             d.Version,
			RecommendedDesktop:  recommendDesktopProtocol(d.OSHint),
			RecommendedTerminal: domain.ProtocolSSH,
			GroupIDs:            grpByDev[d.ID],
			Profiles:            profByDev[d.ID],
			DefaultProfiles:     defByDev[d.ID],
			Saved:               true,
			ExecSourceLabel:     sourceLabel,
			RelayAuthorized:     !m.isServerProfile() || (pol.RelayEnabled && isTargetGranted(pol.RelayGrants, d.Identity.TargetKey)),
			AvailableActions:    []string{"terminal", "desktop", "files"},
		})
	}

	return snap, views, nil
}

// isMacTarget 检查目录中的系统名称 osStr（字符串），返回是否为 macOS。空值视为未知，不报错。
// Darwin 的后缀也包含 win，必须在 Windows 匹配前单独识别。
func isMacTarget(osStr string) bool {
	low := strings.ToLower(strings.TrimSpace(osStr))
	return strings.Contains(low, "mac") || strings.Contains(low, "darwin")
}

// recommendTerminalProtocol 根据 osStr（系统名称）返回无档案时的终端协议，无错误。
// Mac 自带的远程登录接受普通 SSH。加入组网本身不能证明该节点已启用 Tailscale SSH。
func recommendTerminalProtocol(osStr string) string {
	if isMacTarget(osStr) {
		return domain.ProtocolSSH
	}
	return domain.ProtocolTailscaleSSH
}

// recommendDesktopProtocol 根据 osStr（系统名称）返回桌面推荐协议。未知系统默认 VNC，无错误。
func recommendDesktopProtocol(osStr string) string {
	if !isMacTarget(osStr) && strings.Contains(strings.ToLower(osStr), "win") {
		return domain.ProtocolRDP
	}
	return domain.ProtocolVNC
}

func pickPrimaryIP(ips []string) string {
	for _, ip := range ips {
		if !strings.Contains(ip, ":") {
			return ip
		}
	}
	if len(ips) > 0 {
		return ips[0]
	}
	return ""
}

func isTargetGranted(grants []domain.RelayGrant, targetKey string) bool {
	for _, g := range grants {
		if strings.TrimSpace(g.TargetKey) == strings.TrimSpace(targetKey) && len(g.Protocols) > 0 {
			return true
		}
	}
	return false
}

// ---------- HTTP Handlers: Devices ----------

// handleListDevices 从 r（HTTP 请求）获取当前网络，向 w（响应）写入目录或查询错误，无返回值。
// 首页、搜索和工作区会并发读取目录。只在准备连接时创建客户端标识，防止迟到的列表响应覆盖会话归属。
func (m *Module) handleListDevices(w http.ResponseWriter, r *http.Request) {
	snap, views, err := m.buildDeviceCatalog(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	groups, _ := m.st.ListGroups("device")
	recentIDs := m.st.RecentDeviceIDs(12)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"network":    snap,
		"devices":    views,
		"groups":     groups,
		"recent_ids": recentIDs,
	})
}

func (m *Module) handleCreateDevice(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identity   domain.DeviceIdentity `json:"identity"`
		Alias      string                `json:"alias"`
		Favorite   bool                  `json:"favorite"`
		SortOrder  int                   `json:"sort_order"`
		Notes      string                `json:"notes"`
		SubnetCIDR string                `json:"subnet_cidr"`
		OSHint     string                `json:"os_hint"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	// 子网目标录入必须校验是否落在当前已授权且可用的路由中（方案 §2.1 Q32）。
	if body.Identity.TargetKind == domain.TargetKindSubnet {
		snap, _, _ := m.buildDeviceCatalog(r.Context())
		if snap == nil || !domain.IsAddrInRoutes(body.Identity.TargetKey, snap.AuthorizedRoutes) {
			writeAPIError(w, fmt.Errorf("%w: 手动录入的子网目标 %s 必须落在当前网络已授权、可用的子网路由内", domain.ErrNoRoute, body.Identity.TargetKey))
			return
		}
		if body.Identity.ControlURL == "" {
			body.Identity.ControlURL = snap.ControlURL
		}
		if body.Identity.NetworkID == "" {
			body.Identity.NetworkID = snap.NetworkID
		}
		if body.Identity.AccountScope == "" {
			body.Identity.AccountScope = snap.AccountScope
		}
	}
	saved, err := m.st.SaveDevice(&domain.RemoteDevice{
		Identity:   body.Identity,
		Alias:      body.Alias,
		Favorite:   body.Favorite,
		SortOrder:  body.SortOrder,
		Notes:      body.Notes,
		SubnetCIDR: body.SubnetCIDR,
		OSHint:     body.OSHint,
	}, 0)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已保存远程设备配置")
	httpx.WriteJSON(w, http.StatusCreated, saved)
}

func (m *Module) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, views, err := m.buildDeviceCatalog(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	for _, v := range views {
		if v.ID == id {
			httpx.WriteJSON(w, http.StatusOK, v)
			return
		}
	}
	writeAPIError(w, sql.ErrNoRows)
}

func (m *Module) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Identity        domain.DeviceIdentity `json:"identity"`
		Alias           string                `json:"alias"`
		Favorite        bool                  `json:"favorite"`
		SortOrder       int                   `json:"sort_order"`
		Notes           string                `json:"notes"`
		SubnetCIDR      string                `json:"subnet_cidr"`
		OSHint          string                `json:"os_hint"`
		Version         int                   `json:"version"`
		ExpectedVersion int                   `json:"expected_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	if body.ExpectedVersion == 0 {
		body.ExpectedVersion = body.Version
	}
	existing, err := m.st.GetDevice(id)
	if errors.Is(err, sql.ErrNoRows) {
		// 允许对当前组网实时节点首次设置别名/收藏时自动落库。
		_, views, _ := m.buildDeviceCatalog(r.Context())
		for _, v := range views {
			if v.ID == id {
				body.Identity = v.Identity
				if body.OSHint == "" {
					body.OSHint = v.OS
				}
				break
			}
		}
	} else if err == nil {
		body.Identity = existing.Identity
	}
	saved, err := m.st.SaveDevice(&domain.RemoteDevice{
		ID:         id,
		Identity:   body.Identity,
		Alias:      body.Alias,
		Favorite:   body.Favorite,
		SortOrder:  body.SortOrder,
		Notes:      body.Notes,
		SubnetCIDR: body.SubnetCIDR,
		OSHint:     body.OSHint,
	}, body.ExpectedVersion)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已更新远程设备偏好")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.DeleteDevice(id); err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已移除远程访问设备配置")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (m *Module) handleProbeDevice(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Protocol string `json:"protocol"`
		Port     int    `json:"port"`
		Force    bool   `json:"force"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body)
	if body.Protocol == "" {
		body.Protocol = domain.ProtocolSSH
	}

	snap, views, err := m.buildDeviceCatalog(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	var dev *DeviceView
	for i := range views {
		if views[i].ID == id {
			dev = &views[i]
			break
		}
	}
	if dev == nil {
		writeAPIError(w, sql.ErrNoRows)
		return
	}

	pol, _ := m.st.GetPolicy()
	if err := domain.EvaluateAccess(pol, domain.AccessRequest{
		TargetKind:       dev.Identity.TargetKind,
		TargetKey:        dev.Identity.TargetKey,
		TargetIP:         dev.PrimaryIP,
		Protocol:         body.Protocol,
		Purpose:          purposeForProtocol(body.Protocol),
		ViaServerRelay:   m.isServerProfile(),
		AuthorizedRoutes: snap.AuthorizedRoutes,
	}); err != nil {
		writeAPIError(w, err)
		return
	}

	res := m.probeTargetPort(r.Context(), snap, pol, dev.ID, dev.PrimaryIP, body.Protocol, body.Port, dev.Online, body.Force)
	httpx.WriteJSON(w, http.StatusOK, res)
}

func purposeForProtocol(protocol string) string {
	switch protocol {
	case domain.ProtocolRDP, domain.ProtocolVNC:
		return domain.PurposeDesktop
	case domain.ProtocolSFTP:
		return domain.PurposeFiles
	default:
		return domain.PurposeTerminal
	}
}

// ---------- HTTP Handlers: Profiles, Defaults, Groups, Members, Commands ----------

func (m *Module) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListProfiles(r.URL.Query().Get("device_id"))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"profiles": list})
}

func (m *Module) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProfile(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (m *Module) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	m.saveProfileRequest(w, r, "")
}

func (m *Module) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	m.saveProfileRequest(w, r, chi.URLParam(r, "id"))
}

func (m *Module) saveProfileRequest(w http.ResponseWriter, r *http.Request, pathID string) {
	var body struct {
		domain.ConnectionProfile
		Secret          *domain.ProfileSecret `json:"secret,omitempty"`
		ExpectedVersion int                   `json:"expected_version"`
		SetAsDefault    bool                  `json:"set_as_default"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	if pathID != "" {
		body.ID = pathID
	}
	if body.ExpectedVersion == 0 && pathID != "" {
		body.ExpectedVersion = body.Version
	}

	var old *domain.ConnectionProfile
	if body.ID != "" {
		old, _ = m.st.GetProfile(body.ID)
	}
	if err := m.validateWeakRefOnChange(old, &body.ConnectionProfile); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}

	pol, _ := m.st.GetPolicy()
	// 仅在新增凭据保存或本次提交了新密文时校验本机允许保存凭据策略；
	// 编辑既有档案的非凭据字段（如名称、偏好）不应因关闭策略而被拒绝。
	wantStoreNewSecret := body.Secret != nil || (body.SaveCredential && (old == nil || !old.SaveCredential))
	if wantStoreNewSecret && !pol.AllowSaveCredentials {
		writeAPIError(w, fmt.Errorf("%w: 本机安全策略未开启「允许保存凭据」，请先在安全设置中启用或取消勾选保存凭据", domain.ErrPolicyDenied))
		return
	}

	// 严格保护封存态：普通编辑不得静默解除 credential_sealed，必须显式调用 /profiles/{id}/unseal 或重新提交新凭据；
	// 若修改了登录身份或主机/密钥绑定且存在既有凭据，自动封存原凭据要求重新核实。
	if old != nil {
		body.ConnectionProfile.CredentialSealed = old.CredentialSealed
		identOrBindingChanged := old.Username != body.Username ||
			old.Port != body.Port ||
			old.AuthType != body.AuthType ||
			old.HostRefID != body.HostRefID ||
			old.SSHKeyRefID != body.SSHKeyRefID
		if identOrBindingChanged && old.HasSavedSecret && body.Secret == nil {
			body.ConnectionProfile.CredentialSealed = true
		}
		if body.Secret != nil && (body.Secret.Password != "" || body.Secret.KeyContent != "") {
			body.ConnectionProfile.CredentialSealed = false
		}
	}

	saved, err := m.st.SaveProfile(&body.ConnectionProfile, body.Secret, body.ExpectedVersion, pol.AllowSaveCredentials)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if body.SetAsDefault {
		_, _ = m.st.SetDefaultProfile(saved.DeviceID, saved.Purpose, saved.ID)
	}
	m.emitChanged("已保存连接档案")
	status := http.StatusOK
	if pathID == "" {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, saved)
}

func (m *Module) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.DeleteProfile(id); err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已删除连接档案")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (m *Module) handleClearProfileCredential(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.ClearProfileCredential(id); err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已清除档案保存的凭据")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (m *Module) handleUnsealProfile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.UnsealProfileCredential(id); err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (m *Module) handleListDefaults(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListDefaults()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"defaults": list})
}

func (m *Module) handleSetDefault(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID  string `json:"device_id"`
		Purpose   string `json:"purpose"`
		ProfileID string `json:"profile_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	b, err := m.st.SetDefaultProfile(body.DeviceID, body.Purpose, body.ProfileID)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已更新设备默认档案")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "default": b})
}

func (m *Module) handleListGroups(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListGroups(r.URL.Query().Get("kind"))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"groups": list})
}

func (m *Module) handleGetGroup(w http.ResponseWriter, r *http.Request) {
	g, err := m.st.GetGroup(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, g)
}

func (m *Module) handleSaveGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		domain.DeviceGroup
		ExpectedVersion int `json:"expected_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	if pid := chi.URLParam(r, "id"); pid != "" {
		body.ID = pid
		if body.ExpectedVersion == 0 {
			body.ExpectedVersion = body.Version
		}
	}
	saved, err := m.st.SaveGroup(&body.DeviceGroup, body.ExpectedVersion)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已更新设备分组")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteGroup(chi.URLParam(r, "id")); err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已删除分组")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleListMembers(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListMembers(r.URL.Query().Get("group_id"))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"members": list})
}

func (m *Module) handleUpsertMember(w http.ResponseWriter, r *http.Request) {
	var body domain.GroupMember
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	saved, err := m.st.UpsertMember(&body)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已更新分组成员")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteMember(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteMember(chi.URLParam(r, "id")); err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已移出分组成员")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleListCommands(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListEffectiveCommands()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"commands": list})
}

func (m *Module) handleGetCommand(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	c, err := m.st.GetStoredCommand(id)
	if err == nil {
		httpx.WriteJSON(w, http.StatusOK, c)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		if list, lErr := m.st.ListEffectiveCommands(); lErr == nil {
			for _, item := range list {
				if item.ID == id {
					httpx.WriteJSON(w, http.StatusOK, item)
					return
				}
			}
		}
	}
	writeAPIError(w, err)
}

func (m *Module) handleBatchReorder(entityType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items []ReorderItem `json:"items"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&body); err != nil {
			writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
			return
		}
		if err := m.st.BatchReorder(entityType, body.Items); err != nil {
			writeAPIError(w, err)
			return
		}
		m.emitChanged("已更新排序")
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(body.Items)})
	}
}

func (m *Module) handleSaveCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		domain.QuickCommand
		ExpectedVersion int `json:"expected_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	if pid := chi.URLParam(r, "id"); pid != "" {
		body.ID = pid
		if body.ExpectedVersion == 0 {
			body.ExpectedVersion = body.Version
		}
	}
	saved, err := m.st.SaveCommand(&body.QuickCommand, body.ExpectedVersion)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已保存快捷命令")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteCommand(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteCommand(chi.URLParam(r, "id")); err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已删除快捷命令")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- Connection Prepare -> CreateSession -> Attach -> Stream ----------

// handlePrepareConnection 根据设备、用途及本机信任生成短期连接准备记录。
// 参数 w 为 HTTP 响应，r 为请求指针，无返回值。目录、档案或策略检查失败时写入对应错误。
func (m *Module) handlePrepareConnection(w http.ResponseWriter, r *http.Request) {
	clientDigest := ensureClientInstanceDigest(w, r)
	var body struct {
		DeviceID        string `json:"device_id"`
		Purpose         string `json:"purpose"` // terminal | desktop | files
		ProfileID       string `json:"profile_id"`
		Protocol        string `json:"protocol"`
		OpenMode        string `json:"open_mode"`
		Username        string `json:"username"`
		Domain          string `json:"domain"`
		Port            int    `json:"port"`
		AuthType        string `json:"auth_type"`
		HostRefID       string `json:"host_ref_id"`
		SSHKeyRefID     string `json:"ssh_key_ref_id"`
		LocalKeyPath    string `json:"local_key_path"`
		UseTmux         bool   `json:"use_tmux"`
		TmuxSessionName string `json:"tmux_session_name"`
		ReadOnly        bool   `json:"read_only"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	if body.Purpose == "" {
		body.Purpose = domain.PurposeTerminal
	}

	snap, views, err := m.buildDeviceCatalog(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	var dev *DeviceView
	for i := range views {
		if views[i].ID == body.DeviceID {
			dev = &views[i]
			break
		}
	}
	if dev == nil {
		writeAPIError(w, fmt.Errorf("%w: 未在当前组网目录中找到目标设备", sql.ErrNoRows))
		return
	}

	// 读取指定档案或该设备此用途的默认档案。
	var prof *domain.ConnectionProfile
	pid := strings.TrimSpace(body.ProfileID)
	if pid == "" && dev.DefaultProfiles != nil {
		pid = dev.DefaultProfiles[body.Purpose]
	}
	if pid != "" {
		prof, err = m.st.GetProfile(pid)
		if err != nil || prof.CheckBinding(dev.ID, body.Purpose, prof.Protocol) != nil {
			writeAPIError(w, fmt.Errorf("%w: 档案已失效或不属于当前设备及用途", domain.ErrPolicyDenied))
			return
		}
		// 手动改协议时不继承旧协议的端口、认证材料或档案主键。
		if body.Protocol != "" && body.Protocol != prof.Protocol {
			prof = nil
			pid = ""
		}
	}

	protocol := body.Protocol
	if protocol == "" && prof != nil {
		protocol = prof.Protocol
	}
	if protocol == "" {
		switch body.Purpose {
		case domain.PurposeDesktop:
			protocol = dev.RecommendedDesktop
		case domain.PurposeFiles:
			protocol = domain.ProtocolSFTP
		default:
			protocol = dev.RecommendedTerminal
		}
	}

	if err := domain.ValidateProtocol(body.Purpose, protocol); err != nil {
		writeAPIError(w, err)
		return
	}
	if !snap.Connected || dev.PrimaryIP == "" || dev.Identity.ScopeKey() != scopeKeyFromSnapshot(snap) {
		writeAPIError(w, domain.ErrScopeMismatch)
		return
	}
	port := body.Port
	if port <= 0 && prof != nil && prof.Port > 0 {
		port = prof.Port
	}
	if port <= 0 {
		port = domain.DefaultPort(protocol)
	}

	authType := body.AuthType
	if authType == "" && prof != nil {
		authType = prof.AuthType
	}
	if authType == "" {
		switch protocol {
		case domain.ProtocolTailscaleSSH:
			authType = domain.AuthTailscaleSSH
		default:
			authType = domain.AuthPassword
		}
	}

	username := strings.TrimSpace(body.Username)
	if username == "" && prof != nil {
		username = prof.Username
	}
	if username == "" && (protocol == domain.ProtocolSSH || protocol == domain.ProtocolTailscaleSSH || protocol == domain.ProtocolSFTP) {
		if isMacTarget(dev.OS) {
			username = snap.SourceUser
		} else {
			username = "root"
		}
	}

	openMode := body.OpenMode
	if openMode == "" && prof != nil {
		openMode = prof.OpenMode
	}
	if openMode == "" {
		openMode = domain.OpenModeEmbedded
	}

	hostRefID := strings.TrimSpace(body.HostRefID)
	if hostRefID == "" && prof != nil {
		hostRefID = prof.HostRefID
	}
	sshKeyRefID := strings.TrimSpace(body.SSHKeyRefID)
	if sshKeyRefID == "" && prof != nil {
		sshKeyRefID = prof.SSHKeyRefID
	}

	pol, _ := m.st.GetPolicy()
	viaRelay := m.isServerProfile()
	if err := domain.EvaluateAccess(pol, domain.AccessRequest{
		TargetKind:       dev.Identity.TargetKind,
		TargetKey:        dev.Identity.TargetKey,
		TargetIP:         dev.PrimaryIP,
		Protocol:         protocol,
		Purpose:          body.Purpose,
		ViaServerRelay:   viaRelay,
		WantFileTransfer: body.Purpose == domain.PurposeFiles,
		AuthorizedRoutes: snap.AuthorizedRoutes,
	}); err != nil {
		writeAPIError(w, err)
		return
	}

	scopeKey := scopeKeyFromSnapshot(snap)
	trustProto := protocol
	if trustProto == domain.ProtocolTailscaleSSH || trustProto == domain.ProtocolSFTP {
		trustProto = domain.ProtocolSSH
	}
	trust, _ := m.st.GetTrustRecord(dev.ID, scopeKey, trustProto, fmt.Sprintf("%s:%d", dev.Identity.TargetKey, port))

	var requiredFields []string
	var warnings []string

	if !dev.Online {
		warnings = append(warnings, "目标节点当前显示离线，尝试连接可能超时")
	}
	if prof != nil && prof.CredentialSealed {
		warnings = append(warnings, "该档案因目标身份或主机绑定发生变化已被封存，本次连接需重新核实凭据")
	}
	hasUnresolvedConflict := m.st.HasUnresolvedSyncConflict(dev.ID, pid)
	if hasUnresolvedConflict {
		warnings = append(warnings, "该设备或档案存在未解决的多端同步冲突，在解决冲突前已禁止自动登录")
	}
	if protocol == domain.ProtocolSSH && port == 22 {
		warnings = append(warnings, "如目标启用了 Tailscale SSH，其 22 端口可能被 Tailscale SSH 接管，请确认普通 sshd 实际监听端口")
	}

	// 检查认证材料是否已齐备（决定能否一键直连）。
	switch authType {
	case domain.AuthTailscaleSSH:
		if username == "" {
			requiredFields = append(requiredFields, "username")
		}
	case domain.AuthPassword:
		if username == "" && protocol != domain.ProtocolVNC {
			requiredFields = append(requiredFields, "username")
		}
		hasSaved := prof != nil && prof.HasSavedSecret && !prof.CredentialSealed
		if !hasSaved {
			requiredFields = append(requiredFields, "password")
		}
		if protocol == domain.ProtocolVNC && openMode == domain.OpenModeEmbedded {
			// 方案 §3.1 技术验证：浏览器内嵌 noVNC 不提供通用明文凭据读取接口，使用本次手输密码。
			requiredFields = appendUnique(requiredFields, "password")
			warnings = append(warnings, "内嵌 VNC 在浏览器内完成 RFB 认证；为避免暴露后端密文接口，请在本次连接时输入 VNC 密码")
		}
	case domain.AuthHostRef:
		if hostRefID == "" || m.Credentials == nil || !m.Credentials.HostExists(hostRefID) {
			requiredFields = append(requiredFields, "host_ref_id")
			warnings = append(warnings, "引用的机器凭据不可用或部署模块已停用，请重新选择凭据来源")
		}
	case domain.AuthManagedKey:
		if sshKeyRefID == "" || m.Credentials == nil || !m.Credentials.SSHKeyExists(sshKeyRefID) {
			requiredFields = append(requiredFields, "ssh_key_ref_id")
			warnings = append(warnings, "引用的托管 SSH 密钥不存在，请重新选择密钥")
		}
	case domain.AuthKeyFile:
		localPath := strings.TrimSpace(body.LocalKeyPath)
		if localPath == "" && trust != nil {
			localPath = trust.LocalKeyPathOverride
		}
		if localPath == "" {
			requiredFields = append(requiredFields, "local_key_path")
		}
	case domain.AuthKeyContent:
		hasSaved := prof != nil && prof.HasSavedSecret && !prof.CredentialSealed
		if !hasSaved {
			requiredFields = append(requiredFields, "key_content")
		}
	}

	execMode := "local"
	if snap.Remote {
		execMode = "remote_host"
	} else if viaRelay {
		execMode = "server_relay"
	}
	route := domain.RouteSnapshot{
		ExecMode:       execMode,
		ExecHostID:     snap.ExecHostID,
		ExecLabel:      dev.ExecSourceLabel,
		TargetAddr:     dev.PrimaryIP,
		TargetPort:     port,
		SourceNodeName: snap.SourceNodeName,
		SourceUser:     snap.SourceUser,
		ViaRelay:       viaRelay,
	}

	if protocol == domain.ProtocolRDP && openMode == domain.OpenModeEmbedded {
		if gw, gErr := m.gatewayForRoute("", route); gErr != nil {
			warnings = append(warnings, gErr.Error())
		} else if gw.Kind == "docker" {
			if ok, note := m.probeDockerGatewayRoute(r.Context(), *gw, route); !ok {
				warnings = append(warnings, note)
			}
		}
	}

	localKeyPath := strings.TrimSpace(body.LocalKeyPath)
	if localKeyPath == "" && trust != nil {
		localKeyPath = trust.LocalKeyPathOverride
	}

	prep := &preparedConnection{
		ID:                 uuid.NewString(),
		DeviceID:           dev.ID,
		DeviceName:         dev.DisplayName,
		TargetKind:         dev.Identity.TargetKind,
		TargetKey:          dev.Identity.TargetKey,
		ProfileID:          pid,
		Purpose:            body.Purpose,
		Protocol:           protocol,
		OpenMode:           openMode,
		Username:           username,
		Domain:             firstNonEmpty(body.Domain, profileDomain(prof)),
		Port:               port,
		AuthType:           authType,
		HostRefID:          hostRefID,
		SSHKeyRefID:        sshKeyRefID,
		LocalKeyPath:       localKeyPath,
		UseTmux:            body.UseTmux || (prof != nil && prof.UseTmux),
		TmuxSessionName:    firstNonEmpty(body.TmuxSessionName, profileTmux(prof)),
		ReadOnly:           body.ReadOnly || (prof != nil && prof.ReadOnly),
		Route:              route,
		RouteDisplay:       route.FormatPath(username),
		ScopeKey:           scopeKey,
		PolicyVersion:      pol.PolicyVersion,
		ExpectedHostKey:    trustFingerprint(trust),
		HostKeyVerified:    trust != nil && trust.Fingerprint != "",
		RequiredFields:     requiredFields,
		Warnings:           warnings,
		CanOneClickConnect: len(requiredFields) == 0 && prof != nil && !prof.CredentialSealed && !hasUnresolvedConflict && trustFingerprint(trust) != "" && port == prof.Port && username == prof.Username && authType == prof.AuthType,
		AllowSaveCred:      pol.AllowSaveCredentials,
		ClientDigest:       clientDigest,
		AuthGeneration:     m.currentAuthGeneration(),
		ExpiresAt:          time.Now().Add(prepareTTL),
	}
	m.sessions.SavePrepared(prep)
	httpx.WriteJSON(w, http.StatusOK, prep)
}

// handleCreateSession 校验客户端准备记录并协调配额、认证和对应协议的会话启动。
// 参数 w 为 HTTP 响应，r 为会话请求指针，无返回值。拒绝失效许可、超额、认证失败或握手期间的撤权。
func (m *Module) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	clientDigest := ensureClientInstanceDigest(w, r)
	var body struct {
		PrepareID            string `json:"prepare_id"`
		RequestID            string `json:"request_id"`
		Title                string `json:"title"`
		Username             string `json:"username"`
		Domain               string `json:"domain"`
		Port                 int    `json:"port"`
		AuthType             string `json:"auth_type"`
		Password             string `json:"password"`
		KeyPath              string `json:"key_path"`
		KeyContent           string `json:"key_content"`
		KeyPassphrase        string `json:"key_passphrase"`
		HostRefID            string `json:"host_ref_id"`
		SSHKeyRefID          string `json:"ssh_key_ref_id"`
		OpenMode             string `json:"open_mode"`
		UseTmux              *bool  `json:"use_tmux"`
		TmuxSessionName      string `json:"tmux_session_name"`
		ReadOnly             *bool  `json:"read_only"`
		InitialCWD           string `json:"initial_cwd"`
		Cols                 int    `json:"cols"`
		Rows                 int    `json:"rows"`
		ConfirmedFingerprint string `json:"confirmed_fingerprint"`
		AcceptNewHostKey     bool   `json:"accept_new_host_key"`
		RememberProfile      bool   `json:"remember_profile"`
		ProfileName          string `json:"profile_name"`
		SaveCredential       bool   `json:"save_credential"`
		GatewayID            string `json:"gateway_id"`
		TLSPin               string `json:"tls_pin"`
		Quality              string `json:"quality"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}

	prep, err := m.sessions.GetPrepared(body.PrepareID, clientDigest)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if clientDigest == "" || prep.AuthGeneration != m.currentAuthGeneration() {
		writeAPIError(w, domain.ErrAuthRequired)
		return
	}
	snap, err := m.Catalog.Snapshot(r.Context())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if err := checkRoute(snap, prep.DeviceID, prep.TargetKind, prep.TargetKey, prep.ScopeKey, prep.Route); err != nil {
		writeAPIError(w, err)
		return
	}
	pol, err := m.st.GetPolicy()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if err := domain.EvaluateAccess(pol, domain.AccessRequest{
		TargetKind:       prep.TargetKind,
		TargetKey:        prep.TargetKey,
		TargetIP:         prep.Route.TargetAddr,
		Protocol:         prep.Protocol,
		Purpose:          prep.Purpose,
		ViaServerRelay:   prep.Route.ViaRelay || m.isServerProfile(),
		WantFileTransfer: prep.Purpose == domain.PurposeFiles,
		AuthorizedRoutes: snap.AuthorizedRoutes,
	}); err != nil {
		writeAPIError(w, err)
		return
	}

	username := firstNonEmpty(body.Username, prep.Username)
	rdpDomain := firstNonEmpty(body.Domain, prep.Domain)
	port := body.Port
	if port <= 0 {
		port = prep.Port
	}
	if port < 1 || port > 65535 {
		writeAPIError(w, fmt.Errorf("%w: 端口号必须在 1-65535 之间", domain.ErrInvalidInput))
		return
	}
	authType := firstNonEmpty(body.AuthType, prep.AuthType)
	if authType == domain.AuthKeyFile && m.FileBrowserAllowed != nil {
		if err := m.FileBrowserAllowed(); err != nil {
			writeAPIError(w, fmt.Errorf("%w: 当前宿主策略禁止读取本机私钥文件路径（请改用托管密钥或临时粘贴私钥）", domain.ErrPolicyDenied))
			return
		}
	}
	// 若本次提交修改了端口，重新按新端口查询本机信任指纹，避免复用旧端口指纹。
	expectedHostKey := prep.ExpectedHostKey
	if port != prep.Port {
		trustProto := prep.Protocol
		if trustProto == domain.ProtocolTailscaleSSH || trustProto == domain.ProtocolSFTP {
			trustProto = domain.ProtocolSSH
		}
		if tr, tErr := m.st.GetTrustRecord(prep.DeviceID, prep.ScopeKey, trustProto, fmt.Sprintf("%s:%d", prep.TargetKey, port)); tErr == nil && tr != nil {
			expectedHostKey = tr.Fingerprint
		} else {
			expectedHostKey = ""
		}
	}
	openMode := firstNonEmpty(body.OpenMode, prep.OpenMode)
	if openMode != domain.OpenModeEmbedded && (openMode != domain.OpenModeNative || prep.Purpose != domain.PurposeDesktop) {
		writeAPIError(w, domain.ErrInvalidInput)
		return
	}
	if body.AcceptNewHostKey && (prep.Purpose == domain.PurposeDesktop || !strings.HasPrefix(body.ConfirmedFingerprint, "SHA256:")) {
		writeAPIError(w, fmt.Errorf("%w: 请核对并确认具体的主机指纹", domain.ErrIdentityChanged))
		return
	}
	if prep.Protocol == domain.ProtocolRDP && expectedHostKey != "" && body.TLSPin != "" && body.TLSPin != expectedHostKey {
		_ = m.st.SealDeviceCredentials(prep.DeviceID)
		writeAPIError(w, domain.ErrIdentityChanged)
		return
	}
	useTmux := prep.UseTmux
	if body.UseTmux != nil {
		useTmux = *body.UseTmux
	}
	readOnly := prep.ReadOnly
	if body.ReadOnly != nil {
		readOnly = *body.ReadOnly
	}

	quotaKind := domain.PurposeTerminal
	if prep.Purpose == domain.PurposeDesktop {
		if openMode == domain.OpenModeNative {
			quotaKind = "none"
		} else {
			quotaKind = domain.PurposeDesktop
		}
	} else if prep.Purpose == domain.PurposeFiles {
		quotaKind = "none"
	}

	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = prep.DeviceName
	}
	sessionID := uuid.NewString()
	// 在保存档案前确定名称，重启后重新连接同一档案时可找回原远端会话。
	tmuxName := firstNonEmpty(body.TmuxSessionName, prep.TmuxSessionName)
	if useTmux && !safeTmuxNameRe.MatchString(tmuxName) {
		tmuxName = "dashbord-" + sessionID[:8]
	}
	now := time.Now().UTC()
	route := prep.Route
	route.TargetPort = port

	ls := &liveSession{
		Meta: domain.RemoteSession{
			ID:             sessionID,
			DeviceID:       prep.DeviceID,
			DeviceName:     prep.DeviceName,
			ProfileID:      prep.ProfileID,
			Title:          title,
			Purpose:        prep.Purpose,
			Protocol:       prep.Protocol,
			OpenMode:       openMode,
			Username:       username,
			Route:          route,
			State:          domain.SessionConnecting,
			ReadOnly:       readOnly,
			UseTmux:        useTmux,
			TmuxSession:    tmuxName,
			ClientDigest:   clientDigest,
			AuthGeneration: m.currentAuthGeneration(),
			PolicyVersion:  pol.PolicyVersion,
			ScopeKey:       prep.ScopeKey,
			CreatedAt:      now,
		},
		TargetKind:       prep.TargetKind,
		TargetKey:        prep.TargetKey,
		TargetAddr:       prep.Route.TargetAddr,
		TargetPort:       port,
		ViaRelay:         prep.Route.ViaRelay,
		AuthorizedRoutes: append([]string(nil), snap.AuthorizedRoutes...),
		rdpDomain:        rdpDomain,
		rdpGateway:       body.GatewayID,

		rdpQuality: firstNonEmpty(body.Quality, func() string { p, _ := m.st.GetPreferences(); return p.Desktop.Quality }()),
		rdpTLSPin: firstNonEmpty(body.TLSPin, func() string {
			if prep.Protocol == domain.ProtocolRDP {
				return expectedHostKey
			}
			return ""
		}()),
		quotaKind: quotaKind,
	}

	// 原子预占配额并校验幂等性。
	reserved, duplicate, err := m.sessions.ReserveSession(clientDigest, strings.TrimSpace(body.RequestID), ls, pol.Quotas)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if duplicate {
		reserved.mu.Lock()
		cp := reserved.Meta
		reserved.mu.Unlock()
		httpx.WriteJSON(w, http.StatusOK, cp)
		return
	}

	// 写入脱敏连接审计开始记录（从首次连接即生效）。
	_ = m.st.InsertHistoryStart(domain.HistoryEntry{
		SessionID:  sessionID,
		DeviceID:   prep.DeviceID,
		DeviceName: prep.DeviceName,
		Protocol:   prep.Protocol,
		Purpose:    prep.Purpose,
		Username:   username,
		SourcePath: route.FormatPath(username),
		StartedAt:  now,
		Result:     "running",
	})

	// 解析认证凭据（严格单一方式，不自动轮试）。
	resolvedPass := body.Password
	resolvedKeyContent := body.KeyContent
	resolvedKeyPass := body.KeyPassphrase
	resolvedKeyPath := firstNonEmpty(body.KeyPath, prep.LocalKeyPath)
	hostRefID := firstNonEmpty(body.HostRefID, prep.HostRefID)
	sshKeyRefID := firstNonEmpty(body.SSHKeyRefID, prep.SSHKeyRefID)

	if prep.ProfileID != "" {
		prof, pErr := m.st.GetProfile(prep.ProfileID)
		if pErr != nil || prof.CheckBinding(prep.DeviceID, prep.Purpose, prep.Protocol) != nil {
			m.sessions.EndSession(sessionID, "profile_changed", false)
			writeAPIError(w, domain.ErrPolicyDenied)
			return
		}
		{
			// 只允许完全相同的身份引用原密文。改用一次性身份时不得把旧档案重绑到新端点。
			sameBinding := prof.Username == username && prof.Domain == rdpDomain && prof.Port == port && prof.AuthType == authType && prof.HostRefID == hostRefID && prof.SSHKeyRefID == sshKeyRefID
			if !sameBinding && body.RememberProfile {
				body.RememberProfile = false
			}
			// 若档案因身份/绑定/同步冲突处于封存态，且用户未在本次提交一次性认证材料，阻断所有自动凭据复用（含 host_ref/managed_key/key_file/tailscale_ssh）。
			explicitAuthProvided := resolvedPass != "" || resolvedKeyContent != "" || strings.TrimSpace(body.KeyPath) != "" || (body.AcceptNewHostKey && authType == domain.AuthTailscaleSSH)
			if (prof.CredentialSealed || m.st.HasUnresolvedSyncConflict(prep.DeviceID, prep.ProfileID)) && !explicitAuthProvided {
				m.sessions.EndSession(sessionID, "auth_failed", false)
				writeAPIError(w, domain.ErrCredentialSealed)
				return
			}
			if sameBinding && prep.Protocol != domain.ProtocolVNC && !prof.CredentialSealed && !body.AcceptNewHostKey && resolvedPass == "" && resolvedKeyContent == "" && authType != domain.AuthHostRef && authType != domain.AuthManagedKey {
				if sec, cleared, sErr := m.st.GetProfileSecret(prep.ProfileID); sErr == nil && !cleared && sec != nil {
					resolvedPass = sec.Password
					resolvedKeyContent = sec.KeyContent
					resolvedKeyPass = sec.KeyPassphrase
				}
			}
		}
	}

	effectiveAuth := authType
	if authType == domain.AuthHostRef {
		if m.Credentials == nil {
			m.sessions.EndSession(sessionID, "auth_failed", false)
			writeAPIError(w, errors.New("主机凭据库不可用，请重新选择凭据"))
			return
		}
		h, hErr := m.Credentials.GetHost(hostRefID)
		if hErr != nil {
			m.sessions.EndSession(sessionID, "auth_failed", false)
			writeAPIError(w, errors.New("引用的已纳管机器不存在，请重新选择凭据"))
			return
		}
		// 严格只复用凭据和用户名，拨号目标始终锁定为当前已核实的组网目标地址。
		if username == "" {
			username = h.Username
			ls.Meta.Username = username
		}
		switch h.AuthType {
		case "key_file":
			effectiveAuth = domain.AuthKeyFile
			resolvedKeyPath = firstNonEmpty(h.LocalKeyPath, h.KeyPath)
			resolvedKeyPass = h.Password
		case "managed_key":
			effectiveAuth = domain.AuthManagedKey
			resolvedKeyContent = h.KeyContent
			resolvedKeyPass = firstNonEmpty(h.ManagedKeyPassphrase, h.Password)
		case "key_content":
			effectiveAuth = domain.AuthKeyContent
			resolvedKeyContent = h.KeyContent
			resolvedKeyPass = h.Password
		default:
			effectiveAuth = domain.AuthPassword
			resolvedPass = h.Password
		}
	} else if authType == domain.AuthManagedKey {
		if m.Credentials == nil {
			m.sessions.EndSession(sessionID, "auth_failed", false)
			writeAPIError(w, errors.New("托管 SSH 密钥库不可用"))
			return
		}
		k, kErr := m.Credentials.GetSSHKey(sshKeyRefID)
		if kErr != nil {
			m.sessions.EndSession(sessionID, "auth_failed", false)
			writeAPIError(w, errors.New("所选托管 SSH 密钥不存在，请重新选择"))
			return
		}
		resolvedKeyContent = k.PrivateKey
		resolvedKeyPass = k.Passphrase
	}

	// SSH 认证和授权复核通过后才记住路径及档案，错误指纹或口令不会覆盖原配置。
	remember := func() {
		// 可选记住连接配置（凭据仅在本机允许且用户明确勾选时保存）。
		if body.RememberProfile {
			// 托管凭据只保存弱引用，不将解析后的私钥或密码复制进档案。VNC 由浏览器单次认证。
			canStore := body.SaveCredential && pol.AllowSaveCredentials && prep.Protocol != domain.ProtocolVNC && (authType == domain.AuthPassword || authType == domain.AuthKeyContent || authType == domain.AuthKeyFile)
			m.rememberProfileIfValid(prep, username, rdpDomain, port, authType, openMode, hostRefID, sshKeyRefID, useTmux, tmuxName, readOnly, body.ProfileName, canStore, resolvedPass, resolvedKeyContent, resolvedKeyPass)
		}
		if resolvedKeyPath != "" && authType == domain.AuthKeyFile && body.RememberProfile {
			_, _ = m.st.UpsertTrustRecord(&domain.TrustRecord{
				DeviceID:             prep.DeviceID,
				ScopeKey:             prep.ScopeKey,
				Protocol:             domain.ProtocolSSH,
				Endpoint:             fmt.Sprintf("%s:%d", prep.TargetKey, port),
				LocalKeyPathOverride: resolvedKeyPath,
			})
		}

	}

	m.sessions.ConsumePrepared(body.PrepareID)

	// 按用途启动会话。
	switch prep.Purpose {
	case domain.PurposeTerminal, domain.PurposeFiles:
		jumpChain, jErr := m.buildJumpChainFromSnapshot(snap)
		if jErr != nil {
			m.sessions.EndSession(sessionID, "dial_failed", false)
			writeAPIError(w, jErr)
			return
		}
		expectedFP := expectedHostKey
		if body.AcceptNewHostKey {
			expectedFP = body.ConfirmedFingerprint
		}
		dialOpts := sshkit.StrictDialOptions{
			Host:            prep.Route.TargetAddr,
			Port:            port,
			Username:        username,
			AuthType:        effectiveAuth,
			Password:        resolvedPass,
			KeyPath:         resolvedKeyPath,
			KeyContent:      resolvedKeyContent,
			KeyPassphrase:   resolvedKeyPass,
			ExpectedHostKey: expectedFP, RequireKnownHost: true,
			JumpChain: jumpChain,
			Timeout:   20 * time.Second,
		}

		if prep.Purpose == domain.PurposeFiles {
			// 独立文件会话：仅建立 SSH 连接供 SFTP 复用，不开启交互式 shell PTY。
			dialCtx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			cli, actualFP, dErr := sshkit.DialStrict(dialCtx, dialOpts)
			if dErr != nil {
				m.sessions.EndSession(sessionID, "dial_failed", false)
				var hkErr *sshkit.HostKeyChangedError
				if errors.As(dErr, &hkErr) {
					if expectedHostKey != "" {
						_ = m.st.SealDeviceCredentials(prep.DeviceID)
					}
					writeAPIError(w, fmt.Errorf("%w: %s", domain.ErrIdentityChanged, hkErr.Error()))
					return
				}
				writeAPIError(w, dErr)
				return
			}
			if _, err := m.recheckAccess(dialCtx, ls, true); err != nil {
				_ = cli.Close()
				m.sessions.EndSession(sessionID, "permission_changed", false)
				writeAPIError(w, err)
				return
			}
			ls.mu.Lock()
			if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
				ls.mu.Unlock()
				_ = cli.Close()
				writeAPIError(w, domain.ErrSessionExpired)
				return
			}
			ls.sshClient = cli
			ls.Meta.State = domain.SessionConnected
			cNow := time.Now().UTC()
			ls.Meta.ConnectedAt = &cNow
			connected := ls.Meta
			ls.mu.Unlock()
			if actualFP != "" {
				_, _ = m.st.UpsertTrustRecord(&domain.TrustRecord{
					DeviceID: prep.DeviceID, ScopeKey: prep.ScopeKey, Protocol: domain.ProtocolSSH,
					Endpoint: fmt.Sprintf("%s:%d", prep.TargetKey, port), Fingerprint: actualFP,
				})
			}
			m.emitSessionChanged(sessionID, domain.SessionConnected)
			remember()
			httpx.WriteJSON(w, http.StatusCreated, connected)
			return
		}

		// 一般认证在向导内等待，错误直接返回给发起者。仅收到组网复核链接时提前交给终端，
		// 以便用户完成确认。超过常规拨号窗口才改由会话查询跟踪，避免代理长时间挂起请求。
		dialCtx, cancel := context.WithCancel(context.Background())
		ls.mu.Lock()
		ls.dialCancel = cancel
		ls.mu.Unlock()

		pending := make(chan struct{}, 1)
		if prep.Protocol == domain.ProtocolTailscaleSSH {
			// 多条横幅只需一次唤醒。关闭或撤权后到达的迟发回调不得恢复会话。
			dialOpts.OnCheckURL = func(authURL string) {
				ls.mu.Lock()
				if ls.Meta.State != domain.SessionConnecting && ls.Meta.State != domain.SessionPendingConfirm {
					ls.mu.Unlock()
					return
				}
				ls.Meta.CheckURL = authURL
				ls.Meta.State = domain.SessionPendingConfirm
				ls.mu.Unlock()
				m.emitSessionChanged(sessionID, domain.SessionPendingConfirm)
				select {
				case pending <- struct{}{}:
				default:
				}
			}
		}
		dialDone := make(chan error, 1)
		go func() {
			err := m.dialAndStartTerminal(dialCtx, ls, dialOpts, body.Cols, body.Rows, body.InitialCWD)
			if err != nil {
				m.sessions.EndSession(sessionID, "dial_failed", false)
			}
			if err == nil {
				remember()
			}
			dialDone <- err
		}()

		select {
		case dErr := <-dialDone:
			if dErr != nil {
				writeAPIError(w, dErr)
				return
			}
		case <-pending:
		case <-time.After(22 * time.Second):
		case <-r.Context().Done():
			m.sessions.EndSession(sessionID, "closed", false)
			return
		}
		ls.mu.Lock()
		cp := ls.Meta
		ls.mu.Unlock()
		httpx.WriteJSON(w, http.StatusCreated, cp)
		return

	case domain.PurposeDesktop:
		remember()
		// 仅嵌入式 RDP 需要后端代交口令，VNC 与原生客户端分别在浏览器和本机认证。
		ls.mu.Lock()
		if ls.Meta.State == domain.SessionEnded || ls.Meta.State == domain.SessionFailed {
			ls.mu.Unlock()
			writeAPIError(w, domain.ErrSessionExpired)
			return
		}
		if prep.Protocol == domain.ProtocolRDP && openMode == domain.OpenModeEmbedded {
			ls.rdpPass = resolvedPass
		}
		ls.Meta.State = domain.SessionResumable
		detachTTL := time.Duration(pol.Quotas.Normalized().DesktopDetachSeconds) * time.Second
		dl := time.Now().UTC().Add(detachTTL)
		ls.Meta.ResumeDeadline = &dl
		cp := ls.Meta
		ls.mu.Unlock()
		// 立即启动初始断线回收计时器，避免客户端崩溃未附着 /stream 导致桌面配额永久泄漏。
		m.sessions.StartInitialDetachTimer(ls, detachTTL)
		m.emitSessionChanged(sessionID, cp.State)
		httpx.WriteJSON(w, http.StatusCreated, cp)
		return
	}
}

// rememberProfileIfValid 保存连接参数、可选密文及同用途默认引用，保留原档案的显示偏好和封存状态。
// prep 为准备记录，字符串参数表示身份、引用、名称及临时认证材料，port 为端口，布尔参数为连接及保存选项。
// 无返回值。乐观锁冲突时不覆盖并发编辑，不影响本次已授权连接。
func (m *Module) rememberProfileIfValid(
	prep *preparedConnection,
	username, rdpDomain string,
	port int,
	authType, openMode, hostRefID, sshKeyRefID string,
	useTmux bool, tmuxName string, readOnly bool,
	profileName string, saveCred bool,
	pass, keyContent, keyPass string,
) {
	// 确保设备记录已落库。
	if _, err := m.st.GetDevice(prep.DeviceID); errors.Is(err, sql.ErrNoRows) {
		_, views, _ := m.buildDeviceCatalog(context.Background())
		for _, v := range views {
			if v.ID == prep.DeviceID {
				_, _ = m.st.SaveDevice(&domain.RemoteDevice{
					Identity: v.Identity,
					Alias:    v.Alias,
					OSHint:   v.OS,
				}, 0)
				break
			}
		}
	}
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = fmt.Sprintf("%s@%s", firstNonEmpty(username, prep.Protocol), prep.Protocol)
	}
	prof := &domain.ConnectionProfile{
		ID:              prep.ProfileID,
		DeviceID:        prep.DeviceID,
		Name:            name,
		Purpose:         prep.Purpose,
		Protocol:        prep.Protocol,
		Username:        username,
		Domain:          rdpDomain,
		Port:            port,
		AuthType:        authType,
		HostRefID:       hostRefID,
		SSHKeyRefID:     sshKeyRefID,
		OpenMode:        openMode,
		UseTmux:         useTmux,
		TmuxSessionName: tmuxName,
		ReadOnly:        readOnly,
		SaveCredential:  saveCred,
	}
	version := 0
	if prof.ID != "" {
		old, err := m.st.GetProfile(prof.ID)
		if err != nil || old.CheckBinding(prof.DeviceID, prof.Purpose, prof.Protocol) != nil {
			return
		}
		version = old.Version
		if profileName == "" {
			prof.Name = old.Name
		}
		prof.Preferences = old.Preferences
		prof.CredentialSealed = old.CredentialSealed
		prof.SaveCredential = saveCred || old.SaveCredential
	}
	var sec *domain.ProfileSecret
	if saveCred && (pass != "" || keyContent != "" || keyPass != "") {
		sec = &domain.ProfileSecret{
			CredentialType: authType,
			Password:       pass,
			KeyContent:     keyContent,
			KeyPassphrase:  keyPass,
		}
	}
	if saved, err := m.st.SaveProfile(prof, sec, version, saveCred); err == nil {
		_, _ = m.st.SetDefaultProfile(saved.DeviceID, saved.Purpose, saved.ID)
	}
}

// handleListSessions 按 r（HTTP 请求）中的现有浏览器标识向 w（响应）写入会话，无返回值。新浏览器返回空列表。
func (m *Module) handleListSessions(w http.ResponseWriter, r *http.Request) {
	clientDigest := readClientInstanceDigest(r)
	if clientDigest == "" {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"sessions": []domain.RemoteSession{}})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"sessions": m.sessions.ListForClient(clientDigest),
	})
}

func (m *Module) handleGetSession(w http.ResponseWriter, r *http.Request) {
	clientDigest := readClientInstanceDigest(r)
	id := chi.URLParam(r, "id")
	ls, ok := m.sessions.Get(id)
	if !ok {
		writeAPIError(w, domain.ErrSessionExpired)
		return
	}
	ls.mu.Lock()
	cp := ls.Meta
	ls.mu.Unlock()
	if cp.ClientDigest != "" && cp.ClientDigest != clientDigest {
		writeAPIError(w, domain.ErrAuthRequired)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cp)
}

func (m *Module) handleUpdateSession(w http.ResponseWriter, r *http.Request) {
	clientDigest := readClientInstanceDigest(r)
	id := chi.URLParam(r, "id")
	ls, ok := m.sessions.Get(id)
	if !ok {
		writeAPIError(w, domain.ErrSessionExpired)
		return
	}
	var body struct {
		Title    *string `json:"title"`
		ReadOnly *bool   `json:"read_only"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	ls.mu.Lock()
	if ls.Meta.ClientDigest != "" && ls.Meta.ClientDigest != clientDigest {
		ls.mu.Unlock()
		writeAPIError(w, domain.ErrAuthRequired)
		return
	}
	if body.Title != nil && strings.TrimSpace(*body.Title) != "" {
		ls.Meta.Title = strings.TrimSpace(*body.Title)
	}
	if body.ReadOnly != nil {
		ls.Meta.ReadOnly = *body.ReadOnly
	}
	cp := ls.Meta
	ls.mu.Unlock()
	m.emitSessionChanged(id, cp.State)
	httpx.WriteJSON(w, http.StatusOK, cp)
}

func (m *Module) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	clientDigest := readClientInstanceDigest(r)
	id := chi.URLParam(r, "id")
	if ls, ok := m.sessions.Get(id); ok {
		ls.mu.Lock()
		owner := ls.Meta.ClientDigest
		ls.mu.Unlock()
		if owner != "" && owner != clientDigest {
			writeAPIError(w, domain.ErrAuthRequired)
			return
		}
	}
	killTmux := r.URL.Query().Get("kill_tmux") == "1" || r.URL.Query().Get("kill_tmux") == "true"
	ok := m.sessions.EndSession(id, "user_closed", killTmux)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "closed": ok, "id": id})
}

func (m *Module) handleAttachSession(w http.ResponseWriter, r *http.Request) {
	clientDigest := ensureClientInstanceDigest(w, r)
	id := chi.URLParam(r, "id")
	var body struct {
		LastSeq uint64 `json:"last_seq"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body)

	snap, _, _ := m.buildDeviceCatalog(r.Context())
	pol, _ := m.st.GetPolicy()
	tk, err := m.sessions.IssueStreamTicket(id, clientDigest, m.currentAuthGeneration(), body.LastSeq, snap, pol)
	if err != nil {
		writeAPIError(w, err)
		return
	}

	// 通过限定到当前流路径的短期 HttpOnly Cookie 下发一次性许可，URL/日志/SSE 均不出现票据。
	streamPath := fmt.Sprintf("/api/remote-access/sessions/%s/stream", id)
	http.SetCookie(w, &http.Cookie{
		Name:     streamTicketCookieName(id),
		Value:    tk.Token,
		Path:     streamPath,
		HttpOnly: true,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(streamTicketTTL.Seconds()),
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"session_id":  id,
		"stream_path": streamPath,
		"expires_at":  tk.ExpiresAt,
	})
}

func streamTicketCookieName(sessionID string) string {
	clean := strings.ReplaceAll(sessionID, "-", "")
	if len(clean) > 12 {
		clean = clean[:12]
	}
	return "ra_st_" + clean
}

func (m *Module) handleSessionStream(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	clientDigest := readClientInstanceDigest(r)

	// 严格禁止 URL 查询参数携带票据（方案 §6 流协议 #2）。
	if r.URL.Query().Get("ticket") != "" || r.URL.Query().Get("token") != "" {
		writeAPIError(w, fmt.Errorf("%w: 不允许在 URL 中传递接入票据", domain.ErrAuthRequired))
		return
	}
	ticketVal := ""
	if c, err := r.Cookie(streamTicketCookieName(id)); err == nil {
		ticketVal = strings.TrimSpace(c.Value)
	}
	if ticketVal == "" {
		ticketVal = strings.TrimSpace(r.Header.Get("X-RA-Stream-Ticket"))
	}
	tk, err := m.sessions.ConsumeStreamTicket(ticketVal, id, clientDigest, m.currentAuthGeneration())
	if err != nil {
		writeAPIError(w, err)
		return
	}
	ls, ok := m.sessions.Get(id)
	if !ok {
		writeAPIError(w, domain.ErrSessionExpired)
		return
	}

	if _, err := m.recheckAccess(r.Context(), ls, false); err != nil {
		writeAPIError(w, err)
		return
	}
	// 消费后立即清除短期 Cookie。
	http.SetCookie(w, &http.Cookie{
		Name:     streamTicketCookieName(id),
		Value:    "",
		Path:     fmt.Sprintf("/api/remote-access/sessions/%s/stream", id),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})

	// 兼容 noVNC ("binary") 与 Guacamole WebSocketTunnel ("guacamole") 子协议协商。
	var respHeader http.Header
	for _, proto := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		p := strings.TrimSpace(proto)
		if p == "guacamole" || p == "binary" {
			respHeader = http.Header{"Sec-WebSocket-Protocol": []string{p}}
			break
		}
	}

	conn, err := wsx.WSUpgrader.Upgrade(w, r, respHeader)
	if err != nil {
		return
	}
	defer conn.Close()

	ls.mu.Lock()
	purpose := ls.Meta.Purpose
	protocol := ls.Meta.Protocol
	ls.mu.Unlock()

	switch {
	case purpose == domain.PurposeTerminal:
		m.serveTerminalStream(conn, ls, tk.LastSeq)
	case purpose == domain.PurposeDesktop && protocol == domain.ProtocolVNC:
		m.serveVNCStream(r.Context(), conn, ls)
	case purpose == domain.PurposeDesktop && protocol == domain.ProtocolRDP:
		wPx, _ := strconv.Atoi(r.URL.Query().Get("width"))
		hPx, _ := strconv.Atoi(r.URL.Query().Get("height"))
		dpi, _ := strconv.Atoi(r.URL.Query().Get("dpi"))
		m.serveRDPGuacStream(r.Context(), conn, ls, wPx, hPx, dpi)
	}
}

func (m *Module) handleLaunchNative(w http.ResponseWriter, r *http.Request) {
	clientDigest := readClientInstanceDigest(r)
	id := chi.URLParam(r, "id")
	ls, ok := m.sessions.Get(id)
	if !ok {
		writeAPIError(w, domain.ErrSessionExpired)
		return
	}
	ls.mu.Lock()
	owner := ls.Meta.ClientDigest
	ls.mu.Unlock()
	if owner != "" && owner != clientDigest {
		writeAPIError(w, domain.ErrAuthRequired)
		return
	}
	if _, err := m.recheckAccess(r.Context(), ls, false); err != nil {
		writeAPIError(w, err)
		return
	}
	desc, err := m.buildNativeLaunch(r, ls)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, desc)
}

// ---------- Session Files (SFTP) & Transfers ----------

func (m *Module) handleFilesList(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	res, err := sftpkit.ListDir(sc, r.URL.Query().Get("path"), home)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleFilesSearch(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	dir := strings.TrimSpace(r.URL.Query().Get("path"))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	entries, truncated, err := sftpkit.Search(ctx, sc, dir, home, q, sftpkit.DefaultMaxSearchDepth, sftpkit.DefaultMaxSearchResults)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"entries":   entries,
		"truncated": truncated,
	})
}

func (m *Module) handleFilesRead(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	res, err := sftpkit.ReadFile(sc, r.URL.Query().Get("path"), home, sftpkit.MaxReadBytes)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleFilesWrite(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	var body struct {
		Path            string `json:"path"`
		Content         string `json:"content"`
		Backup          bool   `json:"backup"`
		ExpectedVersion string `json:"expected_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, sftpkit.MaxReadBytes*2+64*1024)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: 请求过大或格式错误", domain.ErrInvalidInput))
		return
	}
	res, err := sftpkit.WriteFile(sc, home, sftpkit.WriteOptions{
		Path:            body.Path,
		Content:         body.Content,
		Backup:          body.Backup,
		ExpectedVersion: body.ExpectedVersion,
		MaxBytes:        sftpkit.MaxReadBytes,
	})
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"path":      res.Path,
		"size":      res.Size,
		"perm":      res.Perm,
		"mod_time":  res.ModTime,
		"version":   res.Version,
		"backed_up": res.BackedUp,
	})
}

func (m *Module) handleFilesUpload(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, sftpkit.MaxUploadBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), sessionID, readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()

	rawDir := strings.TrimSpace(r.URL.Query().Get("path"))
	uploaded := make([]sftpkit.UploadItem, 0, 4)

	for {
		part, pErr := mr.NextPart()
		if pErr == io.EOF {
			break
		}
		if pErr != nil {
			writeAPIError(w, pErr)
			return
		}
		if part.FileName() == "" {
			if part.FormName() == "path" {
				if val, _ := io.ReadAll(io.LimitReader(part, 4096)); strings.TrimSpace(string(val)) != "" {
					rawDir = strings.TrimSpace(string(val))
				}
			}
			_ = part.Close()
			continue
		}

		dir, dErr := sftpkit.ResolvePath(rawDir, home)
		if dErr != nil {
			_ = part.Close()
			writeAPIError(w, dErr)
			return
		}
		base := path.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
		if base == "" || base == "." || base == ".." || base == "/" {
			_ = part.Close()
			writeAPIError(w, fmt.Errorf("%w: 非法文件名 %s", domain.ErrInvalidInput, part.FileName()))
			return
		}
		dest := path.Join(dir, base)
		if r.URL.Query().Get("overwrite") == "0" || r.URL.Query().Get("overwrite") == "false" {
			if _, statErr := sc.Stat(dest); statErr == nil {
				_ = part.Close()
				writeAPIError(w, fmt.Errorf("%w: 目标文件 %s 已存在，请先确认覆盖", domain.ErrVersionConflict, base))
				return
			}
		}

		upCtx, cancel := context.WithCancel(r.Context())
		tr, tErr := m.sessions.ReserveTransfer(sessionID, "upload", base, dest, r.ContentLength, cancel)
		if tErr != nil {
			cancel()
			_ = part.Close()
			writeAPIError(w, tErr)
			return
		}
		var lastEmit time.Time
		n, uErr := sftpkit.StreamUploadToTemp(upCtx, sc, part, dest, func(written int64) {
			m.sessions.UpdateTransferProgress(tr.ID, written)
			if time.Since(lastEmit) >= 250*time.Millisecond {
				lastEmit = time.Now()
				m.emitTransferChanged(tr.ID, "running", written, tr.Total)
			}
		})
		_ = part.Close()
		cancel()
		if uErr != nil {
			if errors.Is(uErr, context.Canceled) {
				m.sessions.FinishTransfer(tr.ID, "cancelled", n, "上传已取消并清理临时文件")
			} else {
				m.sessions.FinishTransfer(tr.ID, "failed", n, uErr.Error())
			}
			writeAPIError(w, uErr)
			return
		}
		m.sessions.FinishTransfer(tr.ID, "done", n, "")
		uploaded = append(uploaded, sftpkit.UploadItem{Name: base, Path: dest, Size: n})
	}
	if len(uploaded) == 0 {
		writeAPIError(w, fmt.Errorf("%w: 未选择上传文件", domain.ErrInvalidInput))
		return
	}
	dir, _ := sftpkit.ResolvePath(rawDir, home)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "dir": dir, "uploaded": uploaded})
}

func (m *Module) handleFilesDownload(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "id")
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		writeAPIError(w, fmt.Errorf("%w: 缺少文件路径", domain.ErrInvalidInput))
		return
	}
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), sessionID, readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()

	target, err := sftpkit.ResolvePath(rawPath, home)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	st, err := sc.Stat(target)
	if err != nil {
		writeAPIError(w, fmt.Errorf("文件不存在或无权访问: %w", err))
		return
	}
	if st.IsDir() {
		writeAPIError(w, fmt.Errorf("%w: 暂不支持直接下载目录，请选择具体文件", domain.ErrInvalidInput))
		return
	}

	dlCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	name := path.Base(target)
	tr, tErr := m.sessions.ReserveTransfer(sessionID, "download", name, target, st.Size(), cancel)
	if tErr != nil {
		writeAPIError(w, tErr)
		return
	}
	f, err := sc.Open(target)
	if err != nil {
		m.sessions.FinishTransfer(tr.ID, "failed", 0, err.Error())
		writeAPIError(w, err)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", name, url.PathEscape(name)))
	if st.Size() >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
	}
	w.WriteHeader(http.StatusOK)
	written, cErr := io.CopyBuffer(w, &ctxReader{ctx: dlCtx, r: f}, make([]byte, 256*1024))
	if cErr != nil {
		m.sessions.FinishTransfer(tr.ID, "cancelled", written, cErr.Error())
		return
	}
	m.sessions.FinishTransfer(tr.ID, "done", written, "")
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (m *Module) handleFilesMkdir(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	var body struct {
		Path string `json:"path"`
		Dir  string `json:"dir"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: 请求格式错误", domain.ErrInvalidInput))
		return
	}
	target, err := sftpkit.Mkdir(sc, home, body.Path, body.Dir, body.Name)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "path": target})
}

func (m *Module) handleFilesRename(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: 请求格式错误", domain.ErrInvalidInput))
		return
	}
	from, to, err := sftpkit.Rename(sc, home, body.From, body.To)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "from": from, "to": to})
}

func (m *Module) handleFilesDelete(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	var body struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: 请求格式错误", domain.ErrInvalidInput))
		return
	}
	target, err := sftpkit.Delete(sc, home, body.Path, body.Recursive)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": target})
}

func (m *Module) handleListTransfers(w http.ResponseWriter, r *http.Request) {
	clientDigest := readClientInstanceDigest(r)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"transfers": m.sessions.ListTransfersForClient(r.URL.Query().Get("session_id"), clientDigest),
	})
}

func (m *Module) handleGetTransfer(w http.ResponseWriter, r *http.Request) {
	tr, err := m.sessions.GetTransferForClient(chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if tr == nil {
		writeAPIError(w, sql.ErrNoRows)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, tr)
}

func (m *Module) handleCancelTransfer(w http.ResponseWriter, r *http.Request) {
	ok, err := m.sessions.CancelTransferForClient(chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": ok})
}

// ---------- History, Policy, Trust, Environment & Gateways ----------

func (m *Module) handleListHistory(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	items, total, err := m.st.ListHistory(
		r.URL.Query().Get("device_id"),
		r.URL.Query().Get("protocol"),
		r.URL.Query().Get("result"),
		limit,
		offset,
	)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (m *Module) handleClearHistory(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("device_id")
	olderDays, _ := strconv.Atoi(r.URL.Query().Get("older_than_days"))
	n, err := m.st.ClearHistory(deviceID, olderDays)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}

func (m *Module) handleGetPolicy(w http.ResponseWriter, r *http.Request) {
	pol, err := m.st.GetPolicy()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, pol)
}

func (m *Module) handleSavePolicy(w http.ResponseWriter, r *http.Request) {
	var body domain.AccessPolicy
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	saved, err := m.st.SavePolicy(body)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.OnPolicyChanged(saved)
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleListTrust(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListTrustRecords()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"records": list})
}

func (m *Module) handleSaveTrust(w http.ResponseWriter, r *http.Request) {
	var body domain.TrustRecord
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	saved, err := m.st.UpsertTrustRecord(&body)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteTrust(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteTrustRecord(chi.URLParam(r, "id")); err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleEnvironment(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, m.InspectEnvironment(r.Context()))
}

func (m *Module) handleListGateways(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListGateways()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"gateways": list})
}

func (m *Module) handleSaveGateway(w http.ResponseWriter, r *http.Request) {
	var body domain.GatewayConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	if pid := chi.URLParam(r, "id"); pid != "" {
		body.ID = pid
	}
	saved, err := m.st.SaveGateway(&body)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteGateway(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteGateway(chi.URLParam(r, "id")); err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleGatewayAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action        string `json:"action"` // check | install_docker | start | stop | upgrade | uninstall
		ConfirmActive bool   `json:"confirm_active"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	taskID, err := m.RunGatewayAction(r.Context(), chi.URLParam(r, "id"), body.Action, body.ConfirmActive)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": taskID})
}

func (m *Module) handleGetPreferences(w http.ResponseWriter, _ *http.Request) {
	prefs, err := m.st.GetPreferences()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prefs)
}

func (m *Module) handleSavePreferences(w http.ResponseWriter, r *http.Request) {
	var body RemoteAccessPreferences
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	saved, err := m.st.SavePreferences(body)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	m.emitChanged("已更新远程访问全局默认偏好")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleFilesCreate(w http.ResponseWriter, r *http.Request) {
	sc, home, release, err := m.acquireSessionSFTP(r.Context(), chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	defer release()
	var body struct {
		Dir     string `json:"dir"`
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: 请求格式错误", domain.ErrInvalidInput))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		writeAPIError(w, fmt.Errorf("%w: 文件名不合法", domain.ErrInvalidInput))
		return
	}
	dir, err := sftpkit.ResolvePath(body.Dir, home)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	target := path.Join(dir, name)
	if _, statErr := sc.Stat(target); statErr == nil {
		writeAPIError(w, fmt.Errorf("%w: 文件 %s 已存在", domain.ErrVersionConflict, name))
		return
	}
	res, err := sftpkit.WriteFile(sc, home, sftpkit.WriteOptions{
		Path:    target,
		Content: body.Content,
	})
	if err != nil {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"ok": true, "path": res.Path, "version": res.Version})
}

func (m *Module) resolveSessionDriveDir(sessionID, clientDigest string) (string, error) {
	pol, err := m.st.GetPolicy()
	if err != nil {
		return "", err
	}
	if !pol.AllowFileTransfer {
		return "", fmt.Errorf("%w: 本机安全策略已关闭文件传输能力", domain.ErrPolicyDenied)
	}
	ls, ok := m.sessions.Get(sessionID)
	if !ok {
		return "", domain.ErrSessionExpired
	}
	ls.mu.Lock()
	owner := ls.Meta.ClientDigest
	state := ls.Meta.State
	ro := ls.Meta.ReadOnly
	driveDir := ls.driveDir
	ls.mu.Unlock()
	if owner != "" && owner != clientDigest {
		return "", domain.ErrAuthRequired
	}
	if state == domain.SessionEnded || state == domain.SessionFailed {
		return "", domain.ErrSessionExpired
	}
	if ro {
		return "", fmt.Errorf("%w: 只读模式下已禁用虚拟盘写入与访问", domain.ErrPolicyDenied)
	}
	if driveDir == "" {
		return "", fmt.Errorf("%w: 当前会话未启用 RDP 虚拟盘（请检查网关虚拟盘设置或改用 SFTP）", domain.ErrPolicyDenied)
	}
	return driveDir, nil
}

func safeDriveFilePath(driveDir, name string) (string, error) {
	clean := filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if clean == "" || clean == "." || clean == ".." || clean == "/" {
		return "", fmt.Errorf("%w: 非法文件名", domain.ErrInvalidInput)
	}
	full := filepath.Join(driveDir, clean)
	rel, err := filepath.Rel(driveDir, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%w: 路径越界", domain.ErrInvalidInput)
	}
	return full, nil
}

func (m *Module) handleDriveList(w http.ResponseWriter, r *http.Request) {
	driveDir, err := m.resolveSessionDriveDir(chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	entries, err := os.ReadDir(driveDir)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	type driveItem struct {
		Name    string    `json:"name"`
		Size    int64     `json:"size"`
		ModTime time.Time `json:"mod_time"`
		IsDir   bool      `json:"is_dir"`
	}
	out := make([]driveItem, 0, len(entries))
	for _, e := range entries {
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		out = append(out, driveItem{
			Name:    e.Name(),
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
			IsDir:   e.IsDir(),
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": out, "drive_name": "DashbordDrive"})
}

func (m *Module) handleDriveUpload(w http.ResponseWriter, r *http.Request) {
	driveDir, err := m.resolveSessionDriveDir(chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err))
		return
	}
	var uploaded []string
	for {
		part, pErr := mr.NextPart()
		if pErr == io.EOF {
			break
		}
		if pErr != nil {
			writeAPIError(w, pErr)
			return
		}
		if part.FileName() == "" {
			_ = part.Close()
			continue
		}
		full, fErr := safeDriveFilePath(driveDir, part.FileName())
		if fErr != nil {
			_ = part.Close()
			writeAPIError(w, fErr)
			return
		}
		tmp := full + ".uploading"
		f, cErr := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if cErr != nil {
			_ = part.Close()
			writeAPIError(w, cErr)
			return
		}
		_, cpErr := io.Copy(f, part)
		_ = f.Close()
		_ = part.Close()
		if cpErr != nil {
			_ = os.Remove(tmp)
			writeAPIError(w, cpErr)
			return
		}
		if rErr := os.Rename(tmp, full); rErr != nil {
			_ = os.Remove(tmp)
			writeAPIError(w, rErr)
			return
		}
		uploaded = append(uploaded, filepath.Base(full))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "uploaded": uploaded})
}

func (m *Module) handleDriveDownload(w http.ResponseWriter, r *http.Request) {
	driveDir, err := m.resolveSessionDriveDir(chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	full, err := safeDriveFilePath(driveDir, r.URL.Query().Get("name"))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		writeAPIError(w, sql.ErrNoRows)
		return
	}
	defer f.Close()
	name := filepath.Base(full)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", name, url.PathEscape(name)))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (m *Module) handleDriveDelete(w http.ResponseWriter, r *http.Request) {
	driveDir, err := m.resolveSessionDriveDir(chi.URLParam(r, "id"), readClientInstanceDigest(r))
	if err != nil {
		writeAPIError(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeAPIError(w, fmt.Errorf("%w: 请求格式错误", domain.ErrInvalidInput))
		return
	}
	full, err := safeDriveFilePath(driveDir, body.Name)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeAPIError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleGetGatewayTask(w http.ResponseWriter, r *http.Request) {
	st, ok := m.GetGatewayTask(chi.URLParam(r, "taskId"))
	if !ok {
		writeAPIError(w, sql.ErrNoRows)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (m *Module) handleCancelGatewayTask(w http.ResponseWriter, r *http.Request) {
	ok := m.CancelGatewayTask(chi.URLParam(r, "taskId"))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": ok})
}

func profileDomain(p *domain.ConnectionProfile) string {
	if p == nil {
		return ""
	}
	return p.Domain
}

func profileTmux(p *domain.ConnectionProfile) string {
	if p == nil {
		return ""
	}
	return p.TmuxSessionName
}

func trustFingerprint(t *domain.TrustRecord) string {
	if t == nil {
		return ""
	}
	return t.Fingerprint
}

func appendUnique(list []string, item string) []string {
	for _, x := range list {
		if x == item {
			return list
		}
	}
	return append(list, item)
}

var _ = (*model.Host)(nil)
