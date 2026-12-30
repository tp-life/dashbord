// 项目正文与回收批次可由不同设备独立改变。同步只合并项目原行，不把子项快照当作恢复或删除指令。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"dashbord/modules/projects/domain/profile"
	"dashbord/modules/projects/domain/script"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// mergeProjectBatch 接收 local、remote（已按凭据权限规范的正文）、base（共同基线摘要）和 useRemote（内核选择）。
// 返回合成消息、是否能消除正文冲突和错误。失去共同基线时保留内核的冲突副本，生命周期单独按代数裁决。
func mergeProjectBatch(local, remote projectPayload, base string, useRemote bool) (projectPayload, bool, error) {
	independent := false
	newest := lifecycle.LatestProject(local.Recycle, remote.Recycle)
	if newest != nil && base != "" {
		// 将正文与对侧批次重新组合。若恰好复现共同基线，说明一端只改了批次，不能覆盖另一端的配置修改。
		left, right := local, remote
		left.Recycle, right.Recycle = remote.Recycle, local.Recycle
		a, err := syncer.CanonicalHash(left)
		if err != nil {
			return projectPayload{}, false, err
		}
		b, err := syncer.CanonicalHash(right)
		if err != nil {
			return projectPayload{}, false, err
		}
		if a == base {
			useRemote, independent = true, true
		} else if b == base {
			useRemote, independent = false, true
		}
	}
	chosen := local
	if useRemote {
		chosen = remote
	}
	chosen.Recycle = newest
	return chosen, independent, nil
}

// retainRecycled 接收 rec（远端旧墓碑）、base（同步基线）、opts（设备选项）、payload（已脱敏本机内容）和 label（标题）。
// 返回保留本机对象的合入结果，无错误。旧墓碑未经过当前批次的清理预检，已处理的墓碑也不重复产生冲突。
func retainRecycled(rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts, payload json.RawMessage, label string) syncer.ApplyResult {
	if base != nil && base.BaseHLC != "" && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
		return syncer.ApplyResult{}
	}
	conflict := syncer.NewConflictRecord(syncer.ConflictBuildParams{
		Module: SyncModProjects, EntityType: rec.EntityType, EntityID: rec.EntityID,
		Kind: "delete_vs_edit", Winner: "local", Label: label, LocalPayload: payload,
		LocalHLC: syncer.EffectiveLocalHLC(base, opts.LocalDeviceID), RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
	})
	return syncer.ApplyResult{NeedsPush: true, NewHash: "deleted", NewHLC: rec.HLC, Conflict: conflict}
}

// applyProjectVersion 接收 ctx（同步上下文）、rec（远端消息）、remote（脱敏正文）、base（本机基线）、opts（同步权限）和 patch（旧端文本范围）。
// 返回合入回执或错误。把基线判断和正文写入放在同一个 SQLite 事务中，不能在读写间覆盖本机刚完成的恢复。
func (a *ProjectsAdapter) applyProjectVersion(ctx context.Context, rec syncer.ChangeRecord, remote projectPayload, base *wbstore.SyncState, opts syncer.ApplyOpts, patch legacyPatch) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	if err := remote.Columns.Validate(); err != nil {
		return zero, err
	}
	if !profile.ValidStage(remote.Stage) {
		return zero, profile.ErrStage
	}
	if err := remote.Recycle.Validate(); err != nil {
		return zero, err
	}
	if rec.Hash == "" && !rec.Deleted {
		rec.Payload, rec.Hash = syncer.MarshalAndHash(remote)
	}
	tx, err := a.st.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	// 冷启动先合入删除证明，再读取压缩的旧项目。只清空已确认永久移除的组，保留乱序到达的未知组。
	// 规范化后再进行冲突比较，防止旧引用复活或每次同步重复回传解绑。
	if !rec.Deleted && remote.GroupID != "" {
		gone, err := retiredPlan(tx, "group", remote.GroupID)
		if err != nil {
			return zero, err
		}
		if gone {
			remote.GroupID = ""
			rec.Payload, rec.Hash = syncer.MarshalAndHash(remote)
		}
	}
	row, err := a.st.scanProjectSyncRow(tx.QueryRow("SELECT "+projectSyncCols+" FROM projects_items WHERE id=?", rec.EntityID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return zero, err
	}
	var local projectPayload
	var prior syncer.ChangeRecord
	if row != nil {
		local = toProjectPayload(*row, opts.IncludeCredentials)
		prior, err = encodeProjectRecord("project", rec.EntityID, local)
		if err != nil {
			return zero, err
		}
	}
	// 无账本的全新设备可以直接接收旧项目。本机存在阶段或组关联且旧格式缺少目标时保守合并，
	// 避免重建同步账本时将旧版缺字段误认为解绑。带完整字段证明的明确解绑不走旧版路径。
	if base == nil && (row == nil || (local.GroupID == "" || remote.GroupID != "") && (local.Stage == "" || remote.Stage != "") && (local.Columns == nil || remote.Columns != nil)) {
		patch = nil
	}
	if rec.Deleted && row != nil && (local.Recycle != nil || outdatedRemoval(rec, base)) {
		return retainRecycled(rec, base, opts, prior.Payload, local.Name), nil
	}
	// 旧端可能原样携带上次同步留下的 parent，不能据此把本次无前序的修改升级为直接后继。
	if patch == nil {
		if err := recoverFieldParent(&rec, base); err != nil {
			return zero, err
		}
	}
	var useRemote, remove bool
	res, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: "project", Rec: rec, Base: base, Opts: opts,
		// 无参数，返回事务中的本机存在性、摘要、正文、名称及空错误。
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			return row != nil, prior.Hash, prior.Payload, local.Name, nil
		},
		// 无参数，返回脱敏名称，无错误。
		RemoteLabel: func() string { return remote.Name },
		// 无参数，仅记录内核选择，返回成功与空错误，稍后合并生命周期。
		ApplyRemote: func() (bool, error) { useRemote = true; return true, nil },
		// 无参数，标记旧墓碑，返回空错误。删除前仍需在同一事务内确认子项已处理。
		DeleteLocal: func() error { remove = true; return nil },
	})
	if err != nil {
		return zero, err
	}
	if remove {
		// 父墓碑可能先到。仅允许移除没有任何子项且从未回收的旧记录，删除与子项复核不能分属两个事务。
		var children bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_tasks WHERE project_id=?1)
   OR EXISTS(SELECT 1 FROM projects_milestones WHERE project_id=?1)
   OR EXISTS(SELECT 1 FROM projects_iterations WHERE project_id=?1)
   OR EXISTS(SELECT 1 FROM projects_requirements WHERE project_id=?1)
   OR EXISTS(SELECT 1 FROM projects_workflows WHERE project_id=?1)
 OR EXISTS(SELECT 1 FROM projects_run_profiles WHERE project_id=?1)
   OR EXISTS(SELECT 1 FROM projects_release_plans WHERE project_id=?1)`, rec.EntityID).Scan(&children); err != nil {
			return zero, err
		}
		if children {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		if _, err = tx.Exec("DELETE FROM projects_items WHERE id=? AND lifecycle_json=''", rec.EntityID); err != nil {
			return zero, err
		}
		if err = verifyRemoved(tx, "project", rec.EntityID); err != nil {
			return zero, err
		}
		if err = tx.Commit(); err != nil {
			return zero, err
		}
		a.st.aiRuns.cancel(rec.EntityID)
		a.st.notifyDeleted(rec.EntityID, true)
		return res, nil
	}
	if rec.Deleted || (!res.Applied && !res.NeedsPush) {
		return res, nil
	}
	raw, err := fieldMerge(prior, rec, base, opts, local.Name, patch, &res)
	if err != nil {
		return zero, err
	}
	chosen := remote
	if raw != nil {
		// 用空对象解码，避免远端已经清除的可选字段残留。批次和成员必须来自同一代。
		chosen = projectPayload{}
		if err = json.Unmarshal(raw, &chosen); err != nil {
			return zero, err
		}
		chosen.Recycle = lifecycle.LatestProject(local.Recycle, remote.Recycle)
	} else if row != nil {
		var hash string
		if base != nil && base.BaseHLC != "" && (rec.BaseHLC == "" || base.BaseHLC == rec.BaseHLC) {
			hash = base.BaseHash
		}
		var independent bool
		chosen, independent, err = mergeProjectBatch(local, remote, hash, useRemote)
		if err != nil {
			return zero, err
		}
		if independent {
			res.Conflict = nil
		}
	}
	// 只核对实际选中的命令组。旧端只改其他字段且合并仍保留本机命令时，允许独立改动到达。
	// 在原事务中判断，拦截旧端抹去稳定标识的整组写回，不影响明确选择历史快照的恢复操作。
	// 先恢复旧端未携带的规则再计算规范摘要，避免数据库实际保留了限制而账本记录成空值。
	// 资料只按标识与子项版本合并，不能跟随任一端的项目正文胜负。先合并再计算摘要以避免回环。
	chosen.Knowledge = local.Knowledge.Merge(remote.Knowledge)
	// 模板按内容标识独立合并，不能由项目正文的整条胜负决定。先合并再计算账本摘要，避免收敛后反复上传。
	chosen.BriefTemplates = local.BriefTemplates.Merge(remote.BriefTemplates)
	if chosen.AIPolicy == "" {
		chosen.AIPolicy = local.AIPolicy
	}
	if raw == nil && res.Conflict != nil && (local.AIPolicy == "disabled" || remote.AIPolicy == "disabled") {
		chosen.AIPolicy = "disabled"
	}
	if err := script.CheckUpgrade(scriptIdentities(local.Scripts), scriptIdentities(chosen.Scripts)); err != nil {
		return zero, err
	}
	merged, err := syncer.CanonicalHash(chosen)
	if err != nil {
		return zero, err
	}
	if merged != prior.Hash {
		// 只有批次变化时避免把脱敏后的本机配置反写进原行。事务内复核待登记标志，保留凭据、路径和缓存。
		local.Recycle = chosen.Recycle
		hash, err := syncer.CanonicalHash(local)
		if err != nil {
			return zero, err
		}
		if row != nil && hash == merged {
			raw, err := json.Marshal(chosen.Recycle)
			if err != nil {
				return zero, err
			}
			result, err := tx.Exec("UPDATE projects_items SET lifecycle_json=?,updated_at=? WHERE id=? AND recycle_pending_at IS NULL", string(raw), time.Now().UTC(), rec.EntityID)
			if err != nil {
				return zero, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return zero, errRecyclePending
			}
		} else if _, err = a.st.upsertProject(tx, fromProjectPayload(rec.EntityID, chosen), opts.IncludeCredentials && chosen.HasSecrets); err != nil {
			return zero, err
		}
		if err = tx.Commit(); err != nil {
			return zero, err
		}
		// 仅在提交后取消旧授权，避免同步事务失败却打断用户操作。
		if chosen.AIPolicy != local.AIPolicy || chosen.Recycle != nil {
			a.st.aiRuns.cancel(rec.EntityID)
		}
		res.Applied, res.NotifyChange = true, true
	}
	res.NewHash, res.NeedsPush = rec.Hash, merged != rec.Hash
	return res, nil
}
