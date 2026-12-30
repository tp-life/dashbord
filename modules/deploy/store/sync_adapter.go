// 机器同步适配器只处理机器自有的便携字段，部署实例独立交付，不能因主机墓碑被删除。
package deploystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	deploymodel "dashbord/modules/deploy/model"
	hostmodel "dashbord/modules/hostkit/model"
)

// HostsAdapter 同步机器、初始化脚本和快捷偏好，只保存托管密钥标识。
// 探活指标、本机路径覆盖和磁盘私钥不进入快照；内联凭据受本机同步授权控制。
type HostsAdapter struct {
	HostSyncCatalog
	st *Store
}

// NewHostsAdapter 接收 st（*Store，部署仓储），返回机器适配器，装配时不读写数据，无错误。
func NewHostsAdapter(st *Store) *HostsAdapter {
	return &HostsAdapter{st: st}
}

// Module 无参数，返回机器同步通道标识，无错误。
func (a *HostsAdapter) Module() string { return SyncModHosts }

// hostPayload 仅包含跨设备可用的主机字段，HasSecrets 区分主动清空和没有传递凭据。
type hostPayload struct {
	Name              string    `json:"name"`
	GroupName         string    `json:"group_name"`
	Host              string    `json:"host"`
	Port              int       `json:"port"`
	Username          string    `json:"username"`
	AuthType          string    `json:"auth_type"`
	KeyPath           string    `json:"key_path"`
	SSHKeyID          string    `json:"ssh_key_id"`
	UseSSHPassForSudo bool      `json:"use_ssh_pass_for_sudo"`
	JumpHostID        string    `json:"jump_host_id"`
	ViaProxy          bool      `json:"via_proxy"`
	HostKeyFP         string    `json:"host_key_fp"`
	Password          string    `json:"password,omitempty"`
	KeyContent        string    `json:"key_content,omitempty"`
	SudoPassword      string    `json:"sudo_password,omitempty"`
	HasSecrets        bool      `json:"has_secrets,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// initScriptPayload 排除设备时间戳，使同一内置脚本在两端产生相同摘要。
type initScriptPayload struct {
	Name             string `json:"name"`
	Description      string `json:"description"`
	Category         string `json:"category"`
	Script           string `json:"script"`
	Platforms        string `json:"platforms"`
	PinnedToHostMenu bool   `json:"pinned_to_host_menu"`
	ExecMode         string `json:"exec_mode"`
	SortOrder        int    `json:"sort_order"`
}

// row 接收 id（string，脚本稳定标识），返回不含本机时间的脚本，无外部错误。
func (p initScriptPayload) row(id string) InitScript {
	return InitScript{ID: id, Name: p.Name, Description: p.Description, Category: p.Category, Script: p.Script,
		Platforms: p.Platforms, PinnedToHostMenu: p.PinnedToHostMenu, ExecMode: p.ExecMode, SortOrder: p.SortOrder}
}

// normalizeKeyPath 接收 p（string，密钥路径），返回主目录相对路径。无法确定主目录时保留原值，不读取磁盘内容。
func normalizeKeyPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	cleanHome := filepath.Clean(home)
	cleanP := filepath.Clean(p)
	if cleanP == cleanHome {
		return "~"
	}
	if strings.HasPrefix(cleanP, cleanHome+string(filepath.Separator)) {
		rel := strings.TrimPrefix(cleanP, cleanHome+string(filepath.Separator))
		return "~/" + filepath.ToSlash(rel)
	}
	return p
}

// ExportAll 接收 ctx（context.Context，取消信号）和 opts（syncer.ExportOpts，导出权限）。
// 返回便携档案或取消、待补登、读取错误。普通同步与备份都不能把待补登的删除当成稳定快照。
func (a *HostsAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := a.st.requireRemovalReceipts("host"); err != nil {
		return nil, err
	}
	var out []syncer.ChangeRecord

	// 全量导出保留原来的跳板优先次序；档案和单项路径共用相同的凭据裁剪规则。
	hosts, err := a.st.portableHosts(opts.IncludeCredentials)
	if err != nil {
		return nil, err
	}
	for _, h := range topoSortHosts(hosts) {
		out = append(out, hostRecord(h, opts.IncludeCredentials))
	}

	// 脚本与钉选顺序沿用原协议，不传运行时间。
	scripts, err := a.st.ListInitScripts()
	if err != nil {
		return nil, err
	}
	for _, sc := range scripts {
		p := initScriptPayload{
			Name:             sc.Name,
			Description:      sc.Description,
			Category:         sc.Category,
			Script:           sc.Script,
			Platforms:        hostmodel.NormalizePlatforms(sc.Platforms),
			PinnedToHostMenu: sc.PinnedToHostMenu,
			ExecMode:         sc.ExecMode,
			SortOrder:        sc.SortOrder,
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "init_script",
			EntityID:   sc.ID,
			Hash:       h,
			Payload:    raw,
		})
	}

	// 设置解密失败时不能用缺项或默认值生成看似可恢复的安全副本。
	prefs, err := a.st.GetHostActionsPrefs()
	if err != nil {
		return nil, err
	}
	norm := deploymodel.NormalizeHostActionsPrefs(prefs)
	raw, _ := json.Marshal(norm)
	h, _ := syncer.CanonicalHash(norm)
	out = append(out, syncer.ChangeRecord{
		EntityType: "host_actions_prefs",
		EntityID:   "default",
		Hash:       h,
		Payload:    raw,
	})
	if err := a.st.requireRemovalReceipts("host"); err != nil {
		return nil, err
	}
	return out, nil
}

// topoSortHosts 接收 hosts（[]deploymodel.Host，机器集合），返回跳板优先顺序，引用缺失或循环时不报错。
func topoSortHosts(hosts []deploymodel.Host) []deploymodel.Host {
	byID := map[string]deploymodel.Host{}
	for _, h := range hosts {
		byID[h.ID] = h
	}
	visited := map[string]bool{}
	out := make([]deploymodel.Host, 0, len(hosts))
	var visit func(id string)
	// 接收 id（string，待访问机器），无返回值和错误。先标记再递归，避免旧数据循环引用造成无限递归。
	visit = func(id string) {
		if visited[id] {
			return
		}
		h, ok := byID[id]
		if !ok {
			return
		}
		visited[id] = true
		if h.JumpHostID != "" && !visited[h.JumpHostID] {
			visit(h.JumpHostID)
		}
		out = append(out, h)
	}
	for _, h := range hosts {
		visit(h.ID)
	}
	return out
}

// hostRecordByID 接收 id（string，机器标识）与 include（bool，凭据授权），返回单条同步记录或查询错误。
// 不存在时返回空记录。按主键独立读取，避免一台机器的密文损坏阻断另一台的冲突比对。
func (s *Store) hostRecordByID(id string, include bool) (*syncer.ChangeRecord, error) {
	h, err := s.scanPortableHost(s.db.QueryRow(portableHostSelect+" WHERE id=?2", include, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec := hostRecord(h, include)
	return &rec, nil
}

// ExportEntity 接收 ctx（上下文）、entityType 和 entityID（实体类型及标识）、opts（凭据权限）。
// 返回单条同步记录。主机缺席时返回空，待办、读取与取消错误均向上游传递。
func (a *HostsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType == "host" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := a.st.requireRemovalReceipts("host"); err != nil {
			return nil, err
		}
		return a.st.hostRecordByID(entityID, opts.IncludeCredentials)
	}
	all, err := a.ExportAll(ctx, opts)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].EntityType == entityType && all[i].EntityID == entityID {
			return &all[i], nil
		}
	}
	return nil, nil
}

// ApplyRemote 接收上下文、rec（同步记录）、base（本地同步基线）和 opts（合入选项）。
// 返回裁决结果或载荷错误。主机读写失败时延后推进游标，合入不复发本地变更。
func (a *HostsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "host":
		if err := a.st.requireRemovalReceipts("host"); err != nil {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		// 虚拟本机与空标识从来不属于机器通道，永久无效的目标不能阻塞后续日志。
		if strings.TrimSpace(rec.EntityID) == "" || IsLocalHostID(rec.EntityID) {
			return syncer.ApplyResult{}, nil
		}
		var p hostPayload
		if rec.Deleted {
			// 删除决定只需要稳定标识，旧端夹带的正文不能进入冲突副本。
			rec.Payload = nil
		} else {
			var err error
			p, err = decodeHostPayload(rec.Payload, opts.IncludeCredentials)
			if err != nil {
				return syncer.ApplyResult{Deferred: true}, nil
			}
			// 冲突记录也可能持久保存远端正文。将无权接收的秘密和托管私钥在裁决前剔除。
			rec.Payload, rec.Hash = syncer.MarshalAndHash(p)
		}
		result, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModHosts, EntityType: "host", Rec: rec, Base: base, Opts: opts,
			// 无参数，按稳定标识读取本机档案；返回存在性、摘要、正文、标签和查询错误，不解析运行时私钥。
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				local, err := a.st.hostRecordByID(rec.EntityID, opts.IncludeCredentials)
				if err != nil || local == nil {
					return false, "", nil, "", err
				}
				var label hostPayload
				if err = json.Unmarshal(local.Payload, &label); err != nil {
					return false, "", nil, "", err
				}
				return true, local.Hash, local.Payload, label.label(), nil
			},
			RemoteLabel: p.label,
			// 无参数，应用经过权限裁剪的档案并返回成功标志和写入错误，不重新登记。
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertHost(p.row(rec.EntityID), p.HasSecrets)
				return err == nil, err
			},
			// 无参数，按当前记录移除主机并返回事务错误，保留其他同步通道的引用。
			DeleteLocal: func() error { return a.st.SyncDeleteHost(rec.EntityID) },
		})
		// 内核在收到非空错误时跳过结果，不能同时返回错误和 Deferred。
		// 已解码记录的存储错误保留当前位置，下次同步重试，不向日志暴露机器资料。
		if err != nil {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		return result, nil

	case "init_script":
		var p initScriptPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		result, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModHosts, EntityType: "init_script", Rec: rec, Base: base, Opts: opts,
			// 无参数，返回存在性、摘要、正文、标签和查询错误，读取失败不能按缺失处理。
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				scripts, err := a.st.ListInitScripts()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, sc := range scripts {
					if sc.ID == rec.EntityID {
						lp := initScriptPayload{
							Name: sc.Name, Description: sc.Description, Category: sc.Category, Script: sc.Script,
							Platforms: hostmodel.NormalizePlatforms(sc.Platforms), PinnedToHostMenu: sc.PinnedToHostMenu,
							ExecMode: sc.ExecMode, SortOrder: sc.SortOrder,
						}
						raw, h := syncer.MarshalAndHash(lp)
						return true, h, raw, sc.Name, nil
					}
				}
				return false, "", nil, "", nil
			},
			// 无参数，返回不含凭据的冲突标题，无错误。
			RemoteLabel: func() string { return p.Name },
			// 无参数，保存远端裁决结果，返回成功标志和写入错误。
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertInitScript(p.row(rec.EntityID))
				return err == nil, err
			},
			// 无参数，仅删除自定义脚本，返回数据库错误。
			DeleteLocal: func() error { return a.st.SyncDeleteInitScript(rec.EntityID) },
		})
		if err != nil {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		return result, nil

	case "host_actions_prefs":
		if rec.Deleted {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p deploymodel.HostActionsPrefs
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		result, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModHosts, EntityType: "host_actions_prefs", Rec: rec, Base: base, Opts: opts,
			// 无参数，返回存在性、摘要、正文、标签和查询错误，读取失败不能按缺失处理。
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				prefs, err := a.st.GetHostActionsPrefs()
				if err != nil {
					return false, "", nil, "机器快捷操作偏好", err
				}
				norm := deploymodel.NormalizeHostActionsPrefs(prefs)
				raw, h := syncer.MarshalAndHash(norm)
				return true, h, raw, "机器快捷操作偏好", nil
			},
			// 无参数，返回不含凭据的冲突标题，无错误。
			RemoteLabel: func() string { return "机器快捷操作偏好" },
			// 无参数，保存远端裁决结果，返回成功标志和写入错误。
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveHostActionsPrefs(p)
				return err == nil, err
			},
		})
		if err != nil {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		return result, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

// ApplyConflictPayload 接收上下文、实体类型和标识（string）、选中载荷（json.RawMessage）、删除标志（bool）与合入选项。
// 返回解码或写入错误。用户主动选用删除结果时，必须先成功移除主机再登记本次裁决。
func (a *HostsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "host":
		if err := a.st.requireRemovalReceipts("host"); err != nil {
			return err
		}
		if deleted {
			// 本机选择冲突中的删除结果需要出站，但没有获得清理其他本机绑定或重放业务事件的权限。
			return a.st.removeHost(entityID, removeConflict)
		}
		p, err := decodeHostPayload(payload, opts.IncludeCredentials)
		if err != nil {
			return err
		}
		if err = a.st.SyncUpsertHost(p.row(entityID), p.HasSecrets); err != nil {
			return err
		}
		return a.st.wb.RecordSyncChange(SyncModHosts, "host", entityID, false)
	case "init_script":
		if deleted {
			if err := a.st.SyncDeleteInitScript(entityID); err != nil {
				return err
			}
			return a.st.wb.RecordSyncChange(SyncModHosts, "init_script", entityID, true)
		}
		var p initScriptPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertInitScript(p.row(entityID)); err != nil {
			return err
		}
		return a.st.wb.RecordSyncChange(SyncModHosts, "init_script", entityID, false)
	case "host_actions_prefs":
		var p deploymodel.HostActionsPrefs
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncSaveHostActionsPrefs(p); err != nil {
			return err
		}
		return a.st.wb.RecordSyncChange(SyncModHosts, "host_actions_prefs", "default", false)
	}
	return nil
}
