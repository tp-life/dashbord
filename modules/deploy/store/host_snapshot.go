// 机器快照只写部署模块拥有的档案与脚本。快捷偏好通过内核密封设置接口单独保存。
package deploystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/syncer"

	deploymodel "dashbord/modules/deploy/model"
)

// syncRecordWriter 允许单条合入使用数据库，整批恢复使用同一事务，不在事务内重新借用连接。
type syncRecordWriter interface {
	// Exec 接收 query（string，固定写入语句）及 args（...any，绑定参数），返回写入结果及数据库错误。
	Exec(query string, args ...any) (sql.Result, error)
}

// snapshotHost 同时保留主机与当前记录的凭据授权，防止一条记录的授权影响其他主机。
type snapshotHost struct {
	row     HostSyncRow
	secrets bool
}

// hostSnapshot 只在本次恢复中保存已校验的数据，凭据权限逐条判断，兼容混合来源的旧备份。
type hostSnapshot struct {
	hosts   []snapshotHost
	scripts []InitScript
	prefs   *deploymodel.HostActionsPrefs
}

// decodeHostSnapshot 接收 ctx（context.Context，取消信号）、records（[]syncer.ChangeRecord，快照）及 allow（bool，凭据权限）。
// 返回可写入的档案、脚本及偏好。任何受支持记录的格式或标识有误都终止预检，避免前半批提前生效。
func decodeHostSnapshot(ctx context.Context, records []syncer.ChangeRecord, allow bool) (hostSnapshot, error) {
	var data hostSnapshot
	seen := make(map[[2]string]bool, len(records))
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return hostSnapshot{}, err
		}
		// 快照按现存实体合入。旧版 ssh_key 已由凭据所有者管理，不能通过机器通道再次导入。
		if rec.Deleted || rec.EntityType == "ssh_key" {
			continue
		}
		id := strings.TrimSpace(rec.EntityID)
		key := [2]string{rec.EntityType, id}
		if id == "" || id != rec.EntityID || seen[key] {
			return hostSnapshot{}, errors.New("机器快照包含空白或重复标识")
		}
		seen[key] = true
		switch rec.EntityType {
		case "host":
			if IsLocalHostID(id) {
				return hostSnapshot{}, errors.New("机器快照包含虚拟本机")
			}
			p, err := decodeHostPayload(rec.Payload, allow)
			if err != nil {
				return hostSnapshot{}, err
			}
			data.hosts = append(data.hosts, snapshotHost{row: p.row(id), secrets: p.HasSecrets})
		case "init_script":
			var p *initScriptPayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil || p == nil || strings.TrimSpace(p.Name) == "" {
				return hostSnapshot{}, errors.New("机器快照中的初始化脚本格式损坏")
			}
			data.scripts = append(data.scripts, p.row(id))
		case "host_actions_prefs":
			if id != "default" || json.Unmarshal(rec.Payload, &data.prefs) != nil || data.prefs == nil {
				return hostSnapshot{}, errors.New("机器快照中的快捷偏好格式损坏")
			}
		default:
			return hostSnapshot{}, errors.New("当前版本不支持此机器快照记录类型")
		}
	}
	return data, nil
}

// restoreHostRows 接收 ctx（context.Context，恢复范围）和 data（hostSnapshot，预检结果），返回事务或取消错误。
// 锁顺序与本机改绑一致，先取绑定锁再取数据库连接。只在提交成功后由上层统计条数，不发布本机变更。
func (s *Store) restoreHostRows(ctx context.Context, data hostSnapshot) error {
	s.hooks.ManagedKeyMu.Lock()
	defer s.hooks.ManagedKeyMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 在事务内再读待办，覆盖预检和获取绑定锁之间的删除。SQLite 并发写冲突时整批回滚。
	if err = requireRemovalReceiptsFrom(tx, "host"); err != nil {
		return err
	}
	for _, h := range data.hosts {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = s.upsertHost(tx, h.row, h.secrets); err != nil {
			return err
		}
	}
	for _, sc := range data.scripts {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = upsertInitScript(tx, sc); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RestoreSnapshot 接收 ctx（context.Context，取消信号）、records（[]syncer.ChangeRecord，机器快照）与 opts（syncer.ApplyOpts，授权）。
// 返回已提交条数与恢复错误。设置由内核独占，若最后一步失败则保留已提交计数并报告错误，允许按原标识重试。
func (a *HostsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if err := a.st.requireRemovalReceipts("host"); err != nil {
		return res, err
	}
	data, err := decodeHostSnapshot(ctx, records, opts.IncludeCredentials)
	if err != nil {
		return res, err
	}
	if err = a.st.restoreHostRows(ctx, data); err != nil {
		return res, err
	}
	res.Restored = len(data.hosts) + len(data.scripts)
	if data.prefs != nil {
		// 内核自行借用连接，必须在释放事务后写密封偏好，避免单连接下互相等待。
		if err = ctx.Err(); err != nil {
			return res, err
		}
		if err = a.st.SyncSaveHostActionsPrefs(*data.prefs); err != nil {
			return res, err
		}
		res.Restored++
	}
	return res, nil
}
