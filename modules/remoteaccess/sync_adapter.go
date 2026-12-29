package remoteaccess

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/remoteaccess/domain"
)

// SyncAdapter 实现 remote_access 独立同步模块的多端增量同步、离线并发合并与快照/整机备份恢复。
//
// 同步范围（方案 §5.1 / §5.2）：
//   - 同步实体：device、profile（敏感密文受 opts.IncludeCredentials 控制）、default、group、member、command（敏感模板受凭据开关控制）。
//   - 明确排除：ra_policy_local（中转开关/授权/配额）、ra_trust_local（主机指纹/本机密钥路径）、
//     ra_gateway_local（本机网关）、ra_history_local（连接审计流水）、运行态会话与缓存。
type SyncAdapter struct {
	st *Store
}

// NewSyncAdapter 创建远程访问同步适配器。
func NewSyncAdapter(st *Store) *SyncAdapter {
	return &SyncAdapter{st: st}
}

func (a *SyncAdapter) Module() string { return SyncModRemoteAccess }

type devicePayload struct {
	Identity   domain.DeviceIdentity `json:"identity"`
	Alias      string                `json:"alias,omitempty"`
	Favorite   bool                  `json:"favorite,omitempty"`
	SortOrder  int                   `json:"sort_order,omitempty"`
	Notes      string                `json:"notes,omitempty"`
	SubnetCIDR string                `json:"subnet_cidr,omitempty"`
	OSHint     string                `json:"os_hint,omitempty"`
}

type profilePayload struct {
	ID              string         `json:"id"`
	DeviceID        string         `json:"device_id"`
	Name            string         `json:"name,omitempty"`
	Purpose         string         `json:"purpose"`
	Protocol        string         `json:"protocol"`
	Username        string         `json:"username,omitempty"`
	Domain          string         `json:"domain,omitempty"`
	Port            int            `json:"port"`
	AuthType        string         `json:"auth_type"`
	HostRefID       string         `json:"host_ref_id,omitempty"`
	SSHKeyRefID     string         `json:"ssh_key_ref_id,omitempty"`
	OpenMode        string         `json:"open_mode"`
	UseTmux         bool           `json:"use_tmux,omitempty"`
	TmuxSessionName string         `json:"tmux_session_name,omitempty"`
	ReadOnly        bool           `json:"read_only,omitempty"`
	SaveCredential  bool           `json:"save_credential,omitempty"`
	Preferences     map[string]any `json:"preferences,omitempty"`
	// 以下字段仅在 opts.IncludeCredentials=true 时导出；关闭时全部省略以防泄露且防回环。
	CredentialState string                `json:"credential_state,omitempty"` // present | cleared | ""
	Secret          *domain.ProfileSecret `json:"secret,omitempty"`
}

type defaultPayload struct {
	DeviceID  string `json:"device_id"`
	Purpose   string `json:"purpose"`
	ProfileID string `json:"profile_id"`
}

type groupPayload struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	SortOrder int    `json:"sort_order,omitempty"`
}

type memberPayload struct {
	GroupID   string `json:"group_id"`
	ItemType  string `json:"item_type"`
	ItemID    string `json:"item_id"`
	SortOrder int    `json:"sort_order,omitempty"`
}

type commandPayload struct {
	ID           string                      `json:"id"`
	BuiltinKey   string                      `json:"builtin_key,omitempty"`
	Name         string                      `json:"name"`
	GroupName    string                      `json:"group_name"`
	Template     string                      `json:"template,omitempty"` // 敏感命令关闭凭据同步时省略
	Description  string                      `json:"description,omitempty"`
	OSFilter     string                      `json:"os_filter,omitempty"`
	Favorite     bool                        `json:"favorite,omitempty"`
	SortOrder    int                         `json:"sort_order,omitempty"`
	ReadOnly     bool                        `json:"read_only,omitempty"`
	Sensitive    bool                        `json:"sensitive,omitempty"`
	Placeholders []domain.CommandPlaceholder `json:"placeholders,omitempty"`
}

func (a *SyncAdapter) deviceToPayload(d *domain.RemoteDevice) devicePayload {
	return devicePayload{
		Identity:   d.Identity.Normalize(),
		Alias:      strings.TrimSpace(d.Alias),
		Favorite:   d.Favorite,
		SortOrder:  d.SortOrder,
		Notes:      strings.TrimSpace(d.Notes),
		SubnetCIDR: strings.TrimSpace(d.SubnetCIDR),
		OSHint:     strings.TrimSpace(d.OSHint),
	}
}

func (a *SyncAdapter) profileToPayload(p *domain.ConnectionProfile, opts syncer.ExportOpts) profilePayload {
	pl := profilePayload{
		ID:              p.ID,
		DeviceID:        p.DeviceID,
		Name:            strings.TrimSpace(p.Name),
		Purpose:         p.Purpose,
		Protocol:        p.Protocol,
		Username:        strings.TrimSpace(p.Username),
		Domain:          strings.TrimSpace(p.Domain),
		Port:            p.Port,
		AuthType:        p.AuthType,
		HostRefID:       strings.TrimSpace(p.HostRefID),
		SSHKeyRefID:     strings.TrimSpace(p.SSHKeyRefID),
		OpenMode:        p.OpenMode,
		UseTmux:         p.UseTmux,
		TmuxSessionName: strings.TrimSpace(p.TmuxSessionName),
		ReadOnly:        p.ReadOnly,
		SaveCredential:  p.SaveCredential,
		Preferences:     normalizePrefs(p.Preferences),
	}
	if opts.IncludeCredentials {
		sec, cleared, err := a.st.GetProfileSecret(p.ID)
		if err == nil {
			if cleared {
				pl.CredentialState = "cleared"
			} else if sec != nil && (sec.Password != "" || sec.KeyContent != "" || sec.KeyPassphrase != "") {
				pl.CredentialState = "present"
				pl.Secret = &domain.ProfileSecret{
					CredentialType: sec.CredentialType,
					Password:       sec.Password,
					KeyContent:     sec.KeyContent,
					KeyPassphrase:  sec.KeyPassphrase,
				}
			}
		}
	}
	return pl
}

func normalizePrefs(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		// 剔除可能意外混入的本机路径或运行态字段。
		if k == "local_key_path" || k == "last_ip" || k == "runtime_token" {
			continue
		}
		if v != nil {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *SyncAdapter) commandToPayload(c *domain.QuickCommand, opts syncer.ExportOpts) commandPayload {
	pl := commandPayload{
		ID:           c.ID,
		BuiltinKey:   strings.TrimSpace(c.BuiltinKey),
		Name:         strings.TrimSpace(c.Name),
		GroupName:    strings.TrimSpace(c.GroupName),
		Description:  strings.TrimSpace(c.Description),
		OSFilter:     strings.TrimSpace(c.OSFilter),
		Favorite:     c.Favorite,
		SortOrder:    c.SortOrder,
		ReadOnly:     c.ReadOnly,
		Sensitive:    c.Sensitive,
		Placeholders: c.Placeholders,
	}
	if !c.Sensitive || opts.IncludeCredentials {
		pl.Template = c.Template
	}
	return pl
}

// ExportAll 导出全部可同步实体，保证稳定顺序和规范化载荷（二次同步上传 0 字节）。
func (a *SyncAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	a.st.FlushPendingSync()
	var out []syncer.ChangeRecord

	if devs, err := a.st.ListDevices(); err == nil {
		sort.Slice(devs, func(i, j int) bool { return devs[i].ID < devs[j].ID })
		for _, d := range devs {
			raw, hash := syncer.MarshalAndHash(a.deviceToPayload(d))
			out = append(out, syncer.ChangeRecord{EntityType: EntityDevice, EntityID: d.ID, Hash: hash, Payload: raw})
		}
	} else {
		return nil, err
	}

	if profs, err := a.st.ListProfiles(""); err == nil {
		sort.Slice(profs, func(i, j int) bool { return profs[i].ID < profs[j].ID })
		for _, p := range profs {
			raw, hash := syncer.MarshalAndHash(a.profileToPayload(p, opts))
			out = append(out, syncer.ChangeRecord{EntityType: EntityProfile, EntityID: p.ID, Hash: hash, Payload: raw})
		}
	} else {
		return nil, err
	}

	if grps, err := a.st.ListGroups(""); err == nil {
		sort.Slice(grps, func(i, j int) bool { return grps[i].ID < grps[j].ID })
		for _, g := range grps {
			raw, hash := syncer.MarshalAndHash(groupPayload{ID: g.ID, Kind: g.Kind, Name: strings.TrimSpace(g.Name), SortOrder: g.SortOrder})
			out = append(out, syncer.ChangeRecord{EntityType: EntityGroup, EntityID: g.ID, Hash: hash, Payload: raw})
		}
	} else {
		return nil, err
	}

	if cmds, err := a.st.ListStoredCommands(); err == nil {
		sort.Slice(cmds, func(i, j int) bool { return cmds[i].ID < cmds[j].ID })
		for _, c := range cmds {
			raw, hash := syncer.MarshalAndHash(a.commandToPayload(c, opts))
			out = append(out, syncer.ChangeRecord{EntityType: EntityCommand, EntityID: c.ID, Hash: hash, Payload: raw})
		}
	} else {
		return nil, err
	}

	if mems, err := a.st.ListMembers(""); err == nil {
		sort.Slice(mems, func(i, j int) bool { return mems[i].ID < mems[j].ID })
		for _, m := range mems {
			raw, hash := syncer.MarshalAndHash(memberPayload{GroupID: m.GroupID, ItemType: m.ItemType, ItemID: m.ItemID, SortOrder: m.SortOrder})
			out = append(out, syncer.ChangeRecord{EntityType: EntityMember, EntityID: m.ID, Hash: hash, Payload: raw})
		}
	} else {
		return nil, err
	}

	if defs, err := a.st.ListDefaults(); err == nil {
		sort.Slice(defs, func(i, j int) bool { return defs[i].ID < defs[j].ID })
		for _, df := range defs {
			raw, hash := syncer.MarshalAndHash(defaultPayload{DeviceID: df.DeviceID, Purpose: df.Purpose, ProfileID: df.ProfileID})
			out = append(out, syncer.ChangeRecord{EntityType: EntityDefault, EntityID: df.ID, Hash: hash, Payload: raw})
		}
	} else {
		return nil, err
	}
	// 全量比较和单条推送必须携带相同的字段基线，避免快照覆盖已有时钟。
	for i := range out {
		if err := a.stampFields(&out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// exportPayload 从本模块仓储读取单条规范化记录，使用只读查询，无需额外写锁。
// 参数 ctx 为上下文，entityType、entityID 为字符串标识，opts 为导出选项。
// 返回记录指针，已删除返回空，存储失败返回错误。
// ExportEntity 导出单条实体（供增量 outbox 推送使用）。
func (a *SyncAdapter) exportPayload(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case EntityDevice:
		d, err := a.st.GetDevice(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		raw, hash := syncer.MarshalAndHash(a.deviceToPayload(d))
		return &syncer.ChangeRecord{EntityType: entityType, EntityID: d.ID, Hash: hash, Payload: raw}, nil
	case EntityProfile:
		p, err := a.st.GetProfile(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		raw, hash := syncer.MarshalAndHash(a.profileToPayload(p, opts))
		return &syncer.ChangeRecord{EntityType: entityType, EntityID: p.ID, Hash: hash, Payload: raw}, nil
	case EntityDefault:
		df, err := a.st.GetDefaultByID(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		raw, hash := syncer.MarshalAndHash(defaultPayload{DeviceID: df.DeviceID, Purpose: df.Purpose, ProfileID: df.ProfileID})
		return &syncer.ChangeRecord{EntityType: entityType, EntityID: df.ID, Hash: hash, Payload: raw}, nil
	case EntityGroup:
		g, err := a.st.GetGroup(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		raw, hash := syncer.MarshalAndHash(groupPayload{ID: g.ID, Kind: g.Kind, Name: strings.TrimSpace(g.Name), SortOrder: g.SortOrder})
		return &syncer.ChangeRecord{EntityType: entityType, EntityID: g.ID, Hash: hash, Payload: raw}, nil
	case EntityMember:
		m, err := a.st.GetMember(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		raw, hash := syncer.MarshalAndHash(memberPayload{GroupID: m.GroupID, ItemType: m.ItemType, ItemID: m.ItemID, SortOrder: m.SortOrder})
		return &syncer.ChangeRecord{EntityType: entityType, EntityID: m.ID, Hash: hash, Payload: raw}, nil
	case EntityCommand:
		c, err := a.st.GetStoredCommand(entityID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		raw, hash := syncer.MarshalAndHash(a.commandToPayload(c, opts))
		return &syncer.ChangeRecord{EntityType: entityType, EntityID: c.ID, Hash: hash, Payload: raw}, nil
	default:
		return nil, nil
	}
}

// applyRecord 将远端同步记录合入本机数据库，严格不触发本地 outbox。
// 支持离线并发字段/成员级合并；身份、凭据及删除对编辑冲突生成确定性冲突记录并封存凭据以阻止自动登录。
func (a *SyncAdapter) applyRecord(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	expOpts := syncer.ExportOpts{IncludeCredentials: opts.IncludeCredentials}
	localRec, err := a.ExportEntity(ctx, rec.EntityType, rec.EntityID, expOpts)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	localExists := localRec != nil
	var localRaw json.RawMessage
	var localHash string
	if localExists {
		localRaw = localRec.Payload
		localHash = localRec.Hash
	}

	if rec.Deleted {
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   localExists,
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
			SupportsMerge: false,
		})
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			return syncer.ApplyResult{Applied: true, NewHash: "", NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal, syncer.DecisionApplyRemote:
			// 若本地存在未推送编辑而远端执行了删除，保留冲突记录以便用户显式处理。
			var conf *wbstore.SyncConflict
			if base != nil && base.LocalDirty && localExists {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModRemoteAccess, EntityType: rec.EntityType, EntityID: rec.EntityID,
					Kind: "delete_vs_edit", Winner: "remote", Label: "远程访问 " + rec.EntityType + " 删除冲突",
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			if err := a.syncDeleteEntity(rec.EntityType, rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "", NewHLC: dec.BestHLC, Conflict: conf, NotifyChange: localExists}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if localExists {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModRemoteAccess, EntityType: rec.EntityType, EntityID: rec.EntityID,
					Kind: "delete_vs_edit", Winner: "local", Label: "远程访问 " + rec.EntityType + " 删除冲突",
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NeedsPush: true, NewHash: localHash, NewHLC: dec.BestHLC, Conflict: conf}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil
	}

	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec:           rec,
		Base:          base,
		LocalExists:   localExists,
		LocalHash:     localHash,
		LocalDeviceID: opts.LocalDeviceID,
		SupportsMerge: true,
	})
	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil
	case syncer.DecisionConverge:
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: dec.BestHLC}, nil
	case syncer.DecisionApplyRemote:
		var conf *wbstore.SyncConflict
		sealCred := false
		if dec.Conflict {
			// 本地离线删除 vs 远端编辑冲突：保留显式冲突记录，且对连接档案封存凭据阻断自动登录。
			kind := dec.ConflictKind
			if kind == "" {
				kind = "delete_vs_edit"
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModRemoteAccess, EntityType: rec.EntityType, EntityID: rec.EntityID,
				Kind: kind, Winner: "remote", Label: "远程访问 " + rec.EntityType + " 删除与编辑冲突",
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
			if rec.EntityType == EntityProfile {
				sealCred = true
			}
		}
		if err := a.syncApplyPayload(rec.EntityType, rec.EntityID, rec.Payload, opts.IncludeCredentials, sealCred); err != nil {
			return syncer.ApplyResult{}, err
		}
		newHash := rec.Hash
		if updated, err := a.ExportEntity(ctx, rec.EntityType, rec.EntityID, expOpts); err == nil && updated != nil {
			newHash = updated.Hash
		}
		return syncer.ApplyResult{Applied: true, NewHash: newHash, NewHLC: dec.BestHLC, Conflict: conf, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		return a.mergeConflict(ctx, rec, base, localRaw, localHash, dec, opts)
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func secretsEqual(a, b *domain.ProfileSecret) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.CredentialType == b.CredentialType &&
		a.Password == b.Password &&
		a.KeyContent == b.KeyContent &&
		a.KeyPassphrase == b.KeyPassphrase
}

// mergeConflict 依照共同基线逐字段裁决并以同步专用方法落库，不重新登记本地变更。
// 参数 ctx 为上下文，rec 为远端记录，base 为同步基线，localRaw、localHash 为本机载荷与摘要，dec 为冲突判定，opts 为凭据选项。
// 返回合并结果，仓储写入或载荷解析失败时返回错误。
func (a *SyncAdapter) mergeConflict(
	ctx context.Context,
	rec syncer.ChangeRecord,
	base *wbstore.SyncState,
	localRaw json.RawMessage,
	localHash string,
	dec syncer.Decision,
	opts syncer.ApplyOpts,
) (syncer.ApplyResult, error) {
	expOpts := syncer.ExportOpts{IncludeCredentials: opts.IncludeCredentials}
	remoteWins := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
	winner := "local"
	if remoteWins {
		winner = "remote"
	}

	fields := newMergeFields(base, rec, localRaw, dec.LocalHLC)
	fieldHLCs := fields.clocks

	// 按实体分别执行字段级合并；涉及档案身份或凭据冲突时封存该档案凭据并生成显式冲突。
	switch rec.EntityType {
	case EntityDevice:
		var loc, rem devicePayload
		if json.Unmarshal(localRaw, &loc) == nil && json.Unmarshal(rec.Payload, &rem) == nil {
			merged := loc
			if remoteWins {
				merged.Identity = rem.Identity
			}
			// 零值也可能是用户明确清空，不能用非空优先覆盖删除、取消收藏或排序归零。
			for _, key := range mergeKeys(EntityDevice) {
				useRemote, _ := fields.choose(key)
				if !useRemote {
					continue
				}
				switch key {
				case "alias":
					merged.Alias = rem.Alias
				case "favorite":
					merged.Favorite = rem.Favorite
				case "sort_order":
					merged.SortOrder = rem.SortOrder
				case "notes":
					merged.Notes = rem.Notes
				case "subnet_cidr":
					merged.SubnetCIDR = rem.SubnetCIDR
				case "os_hint":
					merged.OSHint = rem.OSHint
				}
			}
			raw, _ := json.Marshal(merged)
			if err := a.syncApplyPayload(EntityDevice, rec.EntityID, raw, opts.IncludeCredentials, false); err != nil {
				return syncer.ApplyResult{}, err
			}
			updated, _ := a.ExportEntity(ctx, EntityDevice, rec.EntityID, expOpts)
			newHash := rec.Hash
			if updated != nil {
				newHash = updated.Hash
			}
			var conf *wbstore.SyncConflict
			if fields.conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModRemoteAccess, EntityType: EntityDevice, EntityID: rec.EntityID,
					Kind: "field_conflict", Winner: winner, Label: "远程访问设备字段冲突 " + merged.Alias,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{
				Applied: true, NeedsPush: newHash != rec.Hash, NewHash: newHash, NewHLC: dec.BestHLC,
				NewFieldHLCs: fieldHLCs, Conflict: conf, NotifyChange: true,
			}, nil
		}

	case EntityGroup:
		var loc, rem groupPayload
		if json.Unmarshal(localRaw, &loc) == nil && json.Unmarshal(rec.Payload, &rem) == nil {
			merged := loc
			if loc.Name != rem.Name {
				useRem, winH := fields.choose("name")
				if useRem {
					merged.Name = rem.Name
				}
				fieldHLCs["name"] = winH
			}
			if loc.SortOrder != rem.SortOrder {
				useRem, winH := fields.choose("sort_order")
				if useRem {
					merged.SortOrder = rem.SortOrder
				}
				fieldHLCs["sort_order"] = winH
			}
			raw, _ := json.Marshal(merged)
			if err := a.syncApplyPayload(EntityGroup, rec.EntityID, raw, opts.IncludeCredentials, false); err != nil {
				return syncer.ApplyResult{}, err
			}
			updated, _ := a.ExportEntity(ctx, EntityGroup, rec.EntityID, expOpts)
			newHash := rec.Hash
			if updated != nil {
				newHash = updated.Hash
			}
			return syncer.ApplyResult{
				Applied: true, NeedsPush: newHash != rec.Hash, NewHash: newHash, NewHLC: dec.BestHLC,
				NewFieldHLCs: fieldHLCs, NotifyChange: true,
			}, nil
		}

	case EntityCommand:
		var loc, rem commandPayload
		if json.Unmarshal(localRaw, &loc) == nil && json.Unmarshal(rec.Payload, &rem) == nil {
			merged := loc
			tplConflict := false
			if loc.Name != rem.Name {
				useRem, winH := fields.choose("name")
				if useRem {
					merged.Name = rem.Name
				}
				fieldHLCs["name"] = winH
			}
			if loc.GroupName != rem.GroupName {
				useRem, winH := fields.choose("group_name")
				if useRem {
					merged.GroupName = rem.GroupName
				}
				fieldHLCs["group_name"] = winH
			}
			if loc.Description != rem.Description {
				useRem, winH := fields.choose("description")
				if useRem {
					merged.Description = rem.Description
				}
				fieldHLCs["description"] = winH
			}
			if loc.Favorite != rem.Favorite {
				useRem, winH := fields.choose("favorite")
				if useRem {
					merged.Favorite = rem.Favorite
				}
				fieldHLCs["favorite"] = winH
			}
			if loc.SortOrder != rem.SortOrder {
				useRem, winH := fields.choose("sort_order")
				if useRem {
					merged.SortOrder = rem.SortOrder
				}
				fieldHLCs["sort_order"] = winH
			}
			if loc.Template != rem.Template {
				tplConflict = true
				useRem, winH := fields.choose("template")
				if useRem {
					merged.Template = rem.Template
					merged.Placeholders = rem.Placeholders
					merged.Sensitive = rem.Sensitive
				}
				fieldHLCs["template"] = winH
			}
			raw, _ := json.Marshal(merged)
			if err := a.syncApplyPayload(EntityCommand, rec.EntityID, raw, opts.IncludeCredentials, false); err != nil {
				return syncer.ApplyResult{}, err
			}
			updated, _ := a.ExportEntity(ctx, EntityCommand, rec.EntityID, expOpts)
			newHash := rec.Hash
			if updated != nil {
				newHash = updated.Hash
			}
			var conf *wbstore.SyncConflict
			if tplConflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModRemoteAccess, EntityType: EntityCommand, EntityID: rec.EntityID,
					Kind: "field_conflict", Winner: winner, Label: "远程访问快捷命令冲突 " + merged.Name,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{
				Applied: true, NeedsPush: newHash != rec.Hash, NewHash: newHash, NewHLC: dec.BestHLC,
				NewFieldHLCs: fieldHLCs, Conflict: conf, NotifyChange: true,
			}, nil
		}

	case EntityProfile:
		var loc, rem profilePayload
		if json.Unmarshal(localRaw, &loc) == nil && json.Unmarshal(rec.Payload, &rem) == nil {
			credChanged := loc.CredentialState != rem.CredentialState ||
				(opts.IncludeCredentials && !secretsEqual(loc.Secret, rem.Secret))
			credOrIdentConflict := loc.DeviceID != rem.DeviceID || loc.Protocol != rem.Protocol ||
				loc.Username != rem.Username || loc.Domain != rem.Domain ||
				loc.AuthType != rem.AuthType || loc.HostRefID != rem.HostRefID ||
				loc.SSHKeyRefID != rem.SSHKeyRefID || loc.Port != rem.Port || credChanged

			if credOrIdentConflict {
				conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModRemoteAccess, EntityType: EntityProfile, EntityID: rec.EntityID,
					Kind: "credential_conflict", Winner: winner, Label: "远程访问档案凭据/身份冲突 " + rem.Name,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
				if remoteWins {
					if err := a.syncApplyPayload(EntityProfile, rec.EntityID, rec.Payload, opts.IncludeCredentials, true); err != nil {
						return syncer.ApplyResult{}, err
					}
					newHash := rec.Hash
					if updated, err := a.ExportEntity(ctx, EntityProfile, rec.EntityID, expOpts); err == nil && updated != nil {
						newHash = updated.Hash
					}
					return syncer.ApplyResult{Applied: true, NewHash: newHash, NewHLC: dec.BestHLC, Conflict: conf, NotifyChange: true}, nil
				}
				// 仅封存发生冲突的当前档案，避免误封存同设备的其他协议档案。
				_ = a.st.SealProfileCredential(loc.ID)
				return syncer.ApplyResult{Applied: true, NeedsPush: true, NewHash: localHash, NewHLC: dec.BestHLC, Conflict: conf}, nil
			}

			// 无凭据/身份冲突时按字段合并非敏感属性（名称、tmux、只读、打开方式、单档案显示偏好）。
			merged := loc
			if loc.Name != rem.Name {
				useRem, winH := fields.choose("name")
				if useRem {
					merged.Name = rem.Name
				}
				fieldHLCs["name"] = winH
			}
			if loc.OpenMode != rem.OpenMode {
				useRem, winH := fields.choose("open_mode")
				if useRem {
					merged.OpenMode = rem.OpenMode
				}
				fieldHLCs["open_mode"] = winH
			}
			if loc.UseTmux != rem.UseTmux {
				useRem, winH := fields.choose("use_tmux")
				if useRem {
					merged.UseTmux = rem.UseTmux
				}
				fieldHLCs["use_tmux"] = winH
			}
			if loc.TmuxSessionName != rem.TmuxSessionName {
				useRem, winH := fields.choose("tmux_session_name")
				if useRem {
					merged.TmuxSessionName = rem.TmuxSessionName
				}
				fieldHLCs["tmux_session_name"] = winH
			}
			if loc.ReadOnly != rem.ReadOnly {
				useRem, winH := fields.choose("read_only")
				if useRem {
					merged.ReadOnly = rem.ReadOnly
				}
				fieldHLCs["read_only"] = winH
			}
			if len(rem.Preferences) > 0 || len(loc.Preferences) > 0 {
				mp := map[string]any{}
				for k, v := range loc.Preferences {
					mp[k] = v
				}
				for k, v := range rem.Preferences {
					if _, exists := mp[k]; !exists || remoteWins {
						mp[k] = v
					}
				}
				merged.Preferences = normalizePrefs(mp)
			}
			raw, _ := json.Marshal(merged)
			if err := a.syncApplyPayload(EntityProfile, rec.EntityID, raw, opts.IncludeCredentials, false); err != nil {
				return syncer.ApplyResult{}, err
			}
			updated, _ := a.ExportEntity(ctx, EntityProfile, rec.EntityID, expOpts)
			newHash := rec.Hash
			if updated != nil {
				newHash = updated.Hash
			}
			return syncer.ApplyResult{
				Applied: true, NeedsPush: newHash != rec.Hash, NewHash: newHash, NewHLC: dec.BestHLC,
				NewFieldHLCs: fieldHLCs, NotifyChange: true,
			}, nil
		}
	}

	conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
		Module: SyncModRemoteAccess, EntityType: rec.EntityType, EntityID: rec.EntityID,
		Kind: "field_conflict", Winner: winner, Label: "远程访问 " + rec.EntityType,
		LocalPayload: localRaw, RemotePayload: rec.Payload,
		LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
	})
	if remoteWins {
		if err := a.syncApplyPayload(rec.EntityType, rec.EntityID, rec.Payload, opts.IncludeCredentials, false); err != nil {
			return syncer.ApplyResult{}, err
		}
		newHash := rec.Hash
		if updated, err := a.ExportEntity(ctx, rec.EntityType, rec.EntityID, expOpts); err == nil && updated != nil {
			newHash = updated.Hash
		}
		return syncer.ApplyResult{Applied: true, NewHash: newHash, NewHLC: dec.BestHLC, Conflict: conf, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{Applied: true, NeedsPush: true, NewHash: localHash, NewHLC: dec.BestHLC, Conflict: conf}, nil
}

func (a *SyncAdapter) syncDeleteEntity(entityType, entityID string) error {
	switch entityType {
	case EntityDevice:
		return a.st.SyncDeleteDevice(entityID)
	case EntityProfile:
		return a.st.SyncDeleteProfile(entityID)
	case EntityDefault:
		return a.st.SyncDeleteDefault(entityID)
	case EntityGroup:
		return a.st.SyncDeleteGroup(entityID)
	case EntityMember:
		return a.st.SyncDeleteMember(entityID)
	case EntityCommand:
		return a.st.SyncDeleteCommand(entityID)
	default:
		return nil
	}
}

func (a *SyncAdapter) syncApplyPayload(entityType, entityID string, payload json.RawMessage, includeCreds bool, sealCred bool) error {
	return a.syncApplyPayloadExec(a.st.db, entityType, entityID, payload, includeCreds, sealCred)
}

func (a *SyncAdapter) syncApplyPayloadExec(ex sqlExecer, entityType, entityID string, payload json.RawMessage, includeCreds bool, sealCred bool) error {
	switch entityType {
	case EntityDevice:
		var pl devicePayload
		if err := json.Unmarshal(payload, &pl); err != nil {
			return err
		}
		return a.st.syncUpsertDeviceExec(ex, &domain.RemoteDevice{
			ID:         entityID,
			Identity:   pl.Identity,
			Alias:      pl.Alias,
			Favorite:   pl.Favorite,
			SortOrder:  pl.SortOrder,
			Notes:      pl.Notes,
			SubnetCIDR: pl.SubnetCIDR,
			OSHint:     pl.OSHint,
		})
	case EntityProfile:
		var pl profilePayload
		if err := json.Unmarshal(payload, &pl); err != nil {
			return err
		}
		if pl.ID == "" {
			pl.ID = entityID
		}
		p := &domain.ConnectionProfile{
			ID:               pl.ID,
			DeviceID:         pl.DeviceID,
			Name:             pl.Name,
			Purpose:          pl.Purpose,
			Protocol:         pl.Protocol,
			Username:         pl.Username,
			Domain:           pl.Domain,
			Port:             pl.Port,
			AuthType:         pl.AuthType,
			HostRefID:        pl.HostRefID,
			SSHKeyRefID:      pl.SSHKeyRefID,
			OpenMode:         pl.OpenMode,
			UseTmux:          pl.UseTmux,
			TmuxSessionName:  pl.TmuxSessionName,
			ReadOnly:         pl.ReadOnly,
			SaveCredential:   pl.SaveCredential,
			CredentialSealed: sealCred,
			Preferences:      normalizePrefs(pl.Preferences),
		}
		explicitClear := pl.CredentialState == "cleared"
		return a.st.syncUpsertProfileExec(ex, p, pl.Secret, includeCreds, explicitClear)
	case EntityDefault:
		var pl defaultPayload
		if err := json.Unmarshal(payload, &pl); err != nil {
			return err
		}
		return a.st.syncUpsertDefaultExec(ex, &domain.DefaultProfileBinding{
			ID:        entityID,
			DeviceID:  pl.DeviceID,
			Purpose:   pl.Purpose,
			ProfileID: pl.ProfileID,
		})
	case EntityGroup:
		var pl groupPayload
		if err := json.Unmarshal(payload, &pl); err != nil {
			return err
		}
		if pl.ID == "" {
			pl.ID = entityID
		}
		return a.st.syncUpsertGroupExec(ex, &domain.DeviceGroup{
			ID:        pl.ID,
			Kind:      pl.Kind,
			Name:      pl.Name,
			SortOrder: pl.SortOrder,
		})
	case EntityMember:
		var pl memberPayload
		if err := json.Unmarshal(payload, &pl); err != nil {
			return err
		}
		return a.st.syncUpsertMemberExec(ex, &domain.GroupMember{
			ID:        entityID,
			GroupID:   pl.GroupID,
			ItemType:  pl.ItemType,
			ItemID:    pl.ItemID,
			SortOrder: pl.SortOrder,
		})
	case EntityCommand:
		var pl commandPayload
		if err := json.Unmarshal(payload, &pl); err != nil {
			return err
		}
		if pl.ID == "" {
			pl.ID = entityID
		}
		// 凭据同步关闭时，敏感命令绝不接受远端模板覆盖本机已有模板；并在当前事务 ex 内查询，避免死锁。
		tpl := pl.Template
		if pl.Sensitive && !includeCreds {
			var existingTpl string
			if qErr := ex.QueryRow(`SELECT template FROM remote_access_commands WHERE id = ?`, pl.ID).Scan(&existingTpl); qErr == nil {
				tpl = existingTpl
			} else {
				tpl = ""
			}
		}
		return a.st.syncUpsertCommandExec(ex, &domain.QuickCommand{
			ID:           pl.ID,
			BuiltinKey:   pl.BuiltinKey,
			Name:         pl.Name,
			GroupName:    pl.GroupName,
			Template:     tpl,
			Description:  pl.Description,
			OSFilter:     pl.OSFilter,
			Favorite:     pl.Favorite,
			SortOrder:    pl.SortOrder,
			ReadOnly:     pl.ReadOnly,
			Sensitive:    pl.Sensitive,
			Placeholders: pl.Placeholders,
		})
	default:
		return nil
	}
}

// ApplyConflictPayload 供用户在冲突面板手动采纳本地或远端版本。
func (a *SyncAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	if deleted {
		switch entityType {
		case EntityDevice:
			return a.st.DeleteDevice(entityID)
		case EntityProfile:
			return a.st.DeleteProfile(entityID)
		case EntityDefault:
			if df, err := a.st.GetDefaultByID(entityID); err == nil {
				_, err = a.st.SetDefaultProfile(df.DeviceID, df.Purpose, "")
				return err
			}
			return nil
		case EntityGroup:
			return a.st.DeleteGroup(entityID)
		case EntityMember:
			return a.st.DeleteMember(entityID)
		case EntityCommand:
			return a.st.DeleteCommand(entityID)
		}
		return nil
	}
	tx, err := a.st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := a.syncApplyPayloadExec(tx, entityType, entityID, payload, opts.IncludeCredentials, false); err != nil {
		return err
	}
	if err := recordPendingTx(tx, syncIntent{entityType: entityType, entityID: entityID, deleted: false}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.st.FlushPendingSync()
	return nil
}

// RestoreSnapshot 按设备 -> 档案 -> 分组 -> 命令 -> 成员 -> 默认引用的确定顺序在单一事务中恢复快照，
// 同时清理快照之外的后建同步记录（绝不修改本机中转策略/指纹/网关/历史，也不触发本地 outbox，关闭凭据同步时保留快照内档案的本机密文）。
func (a *SyncAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	order := map[string]int{
		EntityDevice:  1,
		EntityProfile: 2,
		EntityGroup:   3,
		EntityCommand: 4,
		EntityMember:  5,
		EntityDefault: 6,
	}
	keepIDs := map[string]map[string]bool{
		EntityDevice:  {},
		EntityProfile: {},
		EntityGroup:   {},
		EntityCommand: {},
		EntityMember:  {},
		EntityDefault: {},
	}
	sorted := make([]syncer.ChangeRecord, 0, len(records))
	for _, r := range records {
		if r.Deleted {
			continue
		}
		if _, ok := order[r.EntityType]; ok {
			sorted = append(sorted, r)
			keepIDs[r.EntityType][r.EntityID] = true
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		oi, oj := order[sorted[i].EntityType], order[sorted[j].EntityType]
		if oi != oj {
			return oi < oj
		}
		return sorted[i].EntityID < sorted[j].EntityID
	})

	tx, err := a.st.db.Begin()
	if err != nil {
		return syncer.RestoreResult{}, err
	}
	defer tx.Rollback()

	var res syncer.RestoreResult
	for _, rec := range sorted {
		if err := a.syncApplyPayloadExec(tx, rec.EntityType, rec.EntityID, rec.Payload, opts.IncludeCredentials, false); err != nil {
			return syncer.RestoreResult{}, err
		}
		res.Restored++
	}

	// 删除快照中不存在的后建同步实体，保证时间点回滚后不会将多余数据反推给对端。
	pruneTable := func(table, idCol string, keep map[string]bool) error {
		if len(keep) == 0 {
			_, err := tx.Exec("DELETE FROM " + table)
			return err
		}
		placeholders := make([]string, 0, len(keep))
		args := make([]any, 0, len(keep))
		for id := range keep {
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		_, err := tx.Exec("DELETE FROM "+table+" WHERE "+idCol+" NOT IN ("+strings.Join(placeholders, ",")+")", args...)
		return err
	}
	if err := pruneTable("remote_access_defaults", "id", keepIDs[EntityDefault]); err != nil {
		return syncer.RestoreResult{}, err
	}
	if err := pruneTable("remote_access_members", "id", keepIDs[EntityMember]); err != nil {
		return syncer.RestoreResult{}, err
	}
	if err := pruneTable("remote_access_commands", "id", keepIDs[EntityCommand]); err != nil {
		return syncer.RestoreResult{}, err
	}
	if err := pruneTable("remote_access_groups", "id", keepIDs[EntityGroup]); err != nil {
		return syncer.RestoreResult{}, err
	}
	if err := pruneTable("remote_access_profile_secrets", "profile_id", keepIDs[EntityProfile]); err != nil {
		return syncer.RestoreResult{}, err
	}
	if err := pruneTable("remote_access_profiles", "id", keepIDs[EntityProfile]); err != nil {
		return syncer.RestoreResult{}, err
	}
	if err := pruneTable("remote_access_devices", "id", keepIDs[EntityDevice]); err != nil {
		return syncer.RestoreResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return syncer.RestoreResult{}, err
	}
	return res, nil
}
