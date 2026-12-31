// 项目组、任务与里程碑使用原标识同步。回收是独立的生命周期变化，不能被另一端的标题修改或旧端的缺省字段覆盖。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/lifecycle"
	"dashbord/modules/projects/domain/organization"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// planVersion 封装一条规范化的计划消息。每条只携带项目组、任务或里程碑的一种正文，状态可以独立比较。
type planVersion struct {
	kind, id, project, title string
	life                     *lifecycle.State
	iteration                iterationPayload
	requirement              requirementPayload
	task                     projectTaskPayload
	milestone                projectMilestonePayload
	group                    organization.Group
}

// decodePlan 接收 kind、id（类型和原标识）与 raw（便携消息），返回已校验的版本或错误。
// 未识别的生命周期不得当作活动记录导入。错误不包含用户正文。
func decodePlan(kind, id string, raw json.RawMessage) (planVersion, error) {
	p := planVersion{kind: kind, id: id}
	switch kind {
	case "group":
		// 项目组本身没有父项目。只复用正文与生命周期的合并规则，不把组当作某个项目的子项。
		if id == "" || decodePortable(raw, &p.group) != nil || p.group.Validate() != nil {
			return p, errors.New("项目组格式或回收状态无效")
		}
		p.life, p.title = p.group.Life, p.group.Name
		return p, nil
	case "task":
		if decodePortable(raw, &p.task) != nil {
			return p, errors.New("任务格式错误")
		}
		// 在比较版本前拒绝未知类型，即使旧正文获胜也不能吞掉未来版本的字段。
		if err := board.ValidateOutcome(p.task.Status, p.task.EndReason); err != nil {
			return p, err
		}
		if err := p.task.Location.Validate(); err != nil {
			return p, err
		}
		if err := p.task.Work.Validate(id); err != nil {
			return p, err
		}
		if _, err := p.task.TaskType.Resolve(""); err != nil {
			return p, err
		}
		p.life, p.project, p.title = p.task.Lifecycle, p.task.ProjectID, p.task.Title
	case "iteration":
		if decodePortable(raw, &p.iteration) != nil || p.iteration.validate(id) != nil {
			return p, errors.New("迭代时间或关闭清单无效")
		}
		p.life, p.project, p.title = p.iteration.Life, p.iteration.ProjectID, p.iteration.Title
	case "requirement":
		if decodePortable(raw, &p.requirement) != nil || p.requirement.validate() != nil {
			return p, errors.New("需求格式、关联或回收版本无效")
		}
		p.life, p.project, p.title = p.requirement.Life, p.requirement.ProjectID, p.requirement.Title
	case "milestone":
		if decodePortable(raw, &p.milestone) != nil {
			return p, errors.New("里程碑格式错误")
		}
		if err := board.ValidateWeight(p.milestone.Weight); err != nil {
			return p, err
		}
		p.life, p.project, p.title = p.milestone.Lifecycle, p.milestone.ProjectID, p.milestone.Title
	default:
		return p, errors.New("未知计划类型")
	}
	if p.project == "" || p.id == "" {
		return p, errors.New("计划缺少项目或实体标识")
	}
	return p, p.life.Validate()
}

// record 接收 state（待组合的生命周期），返回规范化记录和编码错误。值接收者避免改写参与冲突比较的原版。
func (p planVersion) record(state *lifecycle.State) (syncer.ChangeRecord, error) {
	if p.kind == "iteration" {
		p.iteration.Life = state
		return encodeProjectRecord(p.kind, p.id, p.iteration)
	}
	if p.kind == "requirement" {
		p.requirement.Life = state
		return encodeProjectRecord(p.kind, p.id, p.requirement)
	}
	if p.kind == "group" {
		p.group.Life = state
		return encodeProjectRecord(p.kind, p.id, p.group)
	}
	if p.kind == "task" {
		p.task.Lifecycle = state
		return encodeProjectRecord(p.kind, p.id, p.task)
	}
	p.milestone.Lifecycle = state
	return encodeProjectRecord(p.kind, p.id, p.milestone)
}

// write 将选中版本写入 tx（所有者事务），返回关联、状态或写入错误。仅由调用方决定是否登记出站。
func (p planVersion) write(tx *sql.Tx) error {
	return p.writeAgainst(tx, nil)
}

// writeAgainst 接收 tx（当前写事务）和 local（本事务内由 localPlan 读到的旧版本），返回校验或存储错误。
// 仅在读取后未写入该任务的路径复用旧版本。恢复等调用没有这一保证，仍交由编号分配器读取当前行。
func (p planVersion) writeAgainst(tx *sql.Tx, local *planVersion) error {
	if p.kind == "iteration" {
		p.iteration.Life = p.life
		return putIteration(tx, iterationRecord{ID: p.id, UpdatedAt: time.Now().UTC(), iterationPayload: p.iteration}, false)
	}
	if p.kind == "requirement" {
		p.requirement.Life = p.life
		return putRequirement(tx, requirementRecord{ID: p.id, UpdatedAt: time.Now().UTC(), requirementPayload: p.requirement}, false)
	}
	if p.kind == "group" {
		p.group.Life = p.life
		return upsertProjectGroup(tx, p.id, p.group)
	}
	if p.kind == "task" {
		t := fromTaskPayload(p.id, p.task)
		t.life = p.life
		var prior *Task
		if local != nil {
			if local.kind != "task" || local.id != p.id || local.project != t.ProjectID {
				return errTaskConflict
			}
			current := fromTaskPayload(local.id, local.task)
			prior = &current
		}
		_, err := upsertTaskAgainst(tx, t, false, prior)
		return err
	}
	m := fromMilestonePayload(p.id, p.milestone)
	m.life = p.life
	return upsertMilestone(tx, m)
}

// localPlan 在 tx（同步事务）中按 kind、id（类型及标识）加载原始归属和生命周期。
// 返回规范化本地版本或读取错误，缺失以空指针表示。与后续合入共享快照，避免覆盖刚提交的本地操作。
func localPlan(tx *sql.Tx, kind, id string) (*planVersion, error) {
	p := &planVersion{kind: kind, id: id}
	var err error
	if kind == "group" {
		var g projectGroup
		g, err = scanProjectGroup(tx.QueryRow(groupSelect+" WHERE id=?", id))
		p.group, p.life, p.title = g.Group, g.Life, g.Name
	} else if kind == "iteration" {
		var item iterationRecord
		item, err = scanIteration(tx.QueryRow(iterationSelect+" WHERE id=?", id))
		p.iteration, p.life, p.project, p.title = item.iterationPayload, item.Life, item.ProjectID, item.Title
	} else if kind == "requirement" {
		var r requirementRecord
		r, err = scanRequirement(tx.QueryRow(requirementSelect+" WHERE id=?", id))
		p.requirement, p.life, p.project, p.title = r.requirementPayload, r.Life, r.ProjectID, r.Title
	} else if kind == "task" {
		var t Task
		t, err = scanTask(tx.QueryRow(taskSelect(true)+" WHERE id=?", id))
		p.task, p.life, p.project, p.title = toTaskPayload(t), t.life, t.ProjectID, t.Title
	} else {
		var m Milestone
		m, err = scanMilestone(tx.QueryRow(milestoneSelect(true)+" WHERE id=?", id))
		p.milestone, p.life, p.project, p.title = toMilestonePayload(m), m.life, m.ProjectID, m.Title
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// combinePlan 接收 local、remote（两个版本）、base（共同基线）与 useRemote（内核对正文的选择）。
// 返回合成版本、是否只需合并独立改动及错误。将生命周期互换后与基线比较，避免把独立修改上报为正文冲突。
func combinePlan(local *planVersion, remote planVersion, base *wbstore.SyncState, useRemote bool) (planVersion, bool, error) {
	if local == nil {
		return remote, false, nil
	}
	if local.project != remote.project {
		return planVersion{}, false, errors.New("计划项目归属冲突")
	}
	independent := false
	if base != nil && base.BaseHash != "" && (local.life != nil || remote.life != nil) {
		left, err := local.record(remote.life)
		if err != nil {
			return planVersion{}, false, err
		}
		right, err := remote.record(local.life)
		if err != nil {
			return planVersion{}, false, err
		}
		// 一端只改变回收状态时，保留另一端的正文。双方都改正文时仍保留内核生成的冲突副本。
		if left.Hash == base.BaseHash {
			useRemote, independent = true, true
		} else if right.Hash == base.BaseHash {
			useRemote, independent = false, true
		}
	}
	chosen := *local
	if useRemote {
		chosen = remote
	}
	chosen.life = lifecycle.Latest(local.life, remote.life)
	return chosen, independent, nil
}

// applyPlan 处理 ctx（同步上下文）、rec（远端记录）、base（基线）、opts（设备与授权）和 patch（旧端文本范围），返回合入结果或错误。
// 用内核判断正文冲突，在同一个项目事务里合入独立生命周期。父项目未到时仅延后本记录，不产生出站回环。
func (a *ProjectsAdapter) applyPlan(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts, patch legacyPatch) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	var remote planVersion
	var err error
	if !rec.Deleted {
		remote, err = decodePlan(rec.EntityType, rec.EntityID, rec.Payload)
		if err != nil {
			return zero, err
		}
		// 旧记录可能缺少摘要。先补齐规范值，防止相同内容被当成需要回传的本地修订。
		if rec.Hash == "" {
			canonical, err := remote.record(remote.life)
			if err != nil {
				return zero, err
			}
			rec.Hash = canonical.Hash
		}
	}
	tx, err := a.st.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	// 设备重入先合并永久清理基线。旧日志和快照的正文不论逻辑时钟多新，都不能重建该身份。
	// 正式墓碑仍交给内核更新同步状态，本机已经登记但尚未上传的墓碑不能被旧正文清掉。
	if rec.EntityType == "group" || rec.EntityType == "iteration" || rec.EntityType == "requirement" || rec.EntityType == "task" || rec.EntityType == "milestone" {
		retired, err := retiredPlan(tx, rec.EntityType, rec.EntityID)
		if err != nil {
			return zero, err
		}
		if retired {
			if !rec.Deleted || (base != nil && base.LocalDirty) {
				return zero, nil
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
		}
	}
	// 组和需求没有旧版物理删除协议。仅在认证的基线已经合入后才能接受墓碑，顺序颠倒时保留游标等待下一轮。
	if (rec.EntityType == "group" || rec.EntityType == "iteration" || rec.EntityType == "requirement") && rec.Deleted {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	// 冷启动的旧快照可能仍引用已清理的里程碑。只抹去已认证失效的关联，保留任务回收批次和内容。
	// 先规范化再比较，防止旧关联使任务永远等待里程碑或向其他设备回传相同解绑。
	if !rec.Deleted && rec.EntityType == "task" && remote.task.MilestoneID != "" {
		retired, err := retiredPlan(tx, "milestone", remote.task.MilestoneID)
		if err != nil {
			return zero, err
		}
		if retired {
			remote.task.MilestoneID = ""
			normalized, err := remote.record(remote.life)
			if err != nil {
				return zero, err
			}
			rec.Payload, rec.Hash = normalized.Payload, normalized.Hash
		}
	}
	local, err := localPlan(tx, rec.EntityType, rec.EntityID)
	if err != nil {
		return zero, err
	}
	// 首次接收时没有账本。本机已保存的权重、取消原因、类型与工作明细需要防止旧端缺省字段覆盖。
	// 具有完整字段摘要的新客户端显式改回通用时，legacyInput 已经返回空补丁。
	if rec.EntityType == "milestone" && base == nil && (local == nil || local.milestone.Weight == nil) {
		patch = nil
	}
	if rec.EntityType == "task" && base == nil && (local == nil || (local.task.EndReason == "" && local.task.ColumnID == "" && local.task.Work.Empty() && (local.task.TaskType == "" || remote.task.TaskType != ""))) {
		patch = nil
	}
	var prior syncer.ChangeRecord
	var label string
	if local != nil {
		prior, err = local.record(local.life)
		if err != nil {
			return zero, err
		}
		label = local.title
	}
	// 旧通道没有生命周期版本，无法证明墓碑经过本批次的永久清理预检。保留本机数据并产生可核对的冲突。
	if rec.Deleted && local != nil {
		protected, err := protectedParent(tx, rec.EntityType, rec.EntityID)
		if err != nil {
			return zero, err
		}
		if local.life != nil || protected || outdatedRemoval(rec, base) {
			return retainRecycled(rec, base, opts, prior.Payload, label), nil
		}
	}
	// 旧端可能原样携带上次同步留下的 parent，不能据此把本次无前序的修改升级为直接后继。
	if patch == nil {
		if err := recoverFieldParent(&rec, base); err != nil {
			return zero, err
		}
	}
	// 旧设备升级时，原库里的完成时间可能比已发布的秒级摘要精确。只给整条胜负判定
	// 和重放确认使用比较副本。字段合并、删除保护和生命周期核对仍读取原始账本。
	comparison := base
	if patch == nil && local != nil && rec.EntityType == "task" && !rec.Deleted && rec.BaseHLC != "" {
		comparison, err = local.completionReplayBase(base, prior.Hash)
		if err != nil {
			return zero, err
		}
	}
	var useRemote, remove bool
	res, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: rec.EntityType, Rec: rec, Base: comparison, Opts: opts,
		// 无参数，返回事务中已读取的本机记录及标签，无额外数据库调用或异常。
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			return local != nil, prior.Hash, prior.Payload, label, nil
		},
		// 无参数，返回远端展示名称，无错误。
		RemoteLabel: func() string { return remote.title },
		// 无参数，记录正文选择，返回成功及空错误。实际写入在合并生命周期后执行。
		ApplyRemote: func() (bool, error) { useRemote = true; return true, nil },
		// 无参数，记录已确认的旧协议删除，无错误。只适用于从未回收的历史对象。
		DeleteLocal: func() error { remove = true; return nil },
	})
	if err != nil {
		return zero, err
	}
	if remove {
		if rec.EntityType == "milestone" {
			if _, err = detachMilestone(tx, rec.EntityID, time.Now().UTC()); err != nil {
				return zero, err
			}
		}
		table, err := recycleTable(rec.EntityType)
		if err != nil {
			return zero, err
		}
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE id=?", rec.EntityID); err != nil {
			return zero, err
		}
		if err = verifyRemoved(tx, rec.EntityType, rec.EntityID); err != nil {
			return zero, err
		}
		return res, tx.Commit()
	}
	if rec.Deleted || (!res.Applied && !res.NeedsPush) {
		return res, nil
	}
	// 有共同字段基线时先合并正文，回收代数始终由生命周期规则选择。旧记录继续按完整正文与批次核对。
	raw, err := fieldMerge(prior, rec, base, opts, label, patch, &res)
	if err != nil {
		return zero, err
	}
	var chosen planVersion
	var independent bool
	if raw != nil {
		chosen, err = decodePlan(rec.EntityType, rec.EntityID, raw)
		if err != nil {
			return zero, err
		}
		chosen.life = lifecycle.Latest(local.life, remote.life)
	} else {
		// 双方已经各自推送时，本机当前版本并非共同祖先。不能用互换回收批次的办法误消除正文冲突。
		ancestor := base
		if base != nil && (base.BaseHLC == "" || (rec.BaseHLC != "" && base.BaseHLC != rec.BaseHLC)) {
			ancestor = nil
		}
		chosen, independent, err = combinePlan(local, remote, ancestor, useRemote)
		if err != nil {
			return zero, err
		}
	}
	// 缺少共同字段基线时仍保留双方关联版本。只允许同一项目内的相同需求合并。
	if local != nil && rec.EntityType == "iteration" && local.project != remote.project {
		return zero, errIterationConflict
	}
	if local != nil && rec.EntityType == "requirement" {
		if local.project != remote.project {
			return zero, errors.New("需求所属项目冲突")
		}
		chosen.requirement.Links = local.requirement.Links.Merge(remote.requirement.Links)
	}
	// 旧基线没有子项摘要时，正文仍按内核决议处理。不能让整条记录的先后顺序抹掉另一台设备新增的子项。
	if local != nil && rec.EntityType == "task" && local.project != remote.project {
		return zero, errors.New("任务所属项目冲突")
	}
	if local != nil && rec.EntityType == "task" && raw == nil {
		// 旧端提供的整条正文缺少来源时，不能把旧端缺省解释成清空已关联任务的本地标签。
		if chosen.task.Issue == nil {
			if local.task.Issue != nil {
				chosen.task.IssueLabels = local.task.IssueLabels
			} else {
				chosen.task.IssueLabels = remote.task.IssueLabels
			}
		}
		chosen.task.Issue = local.task.Issue.Merge(remote.task.Issue)
		chosen.task.PreviousNumbers = local.task.PreviousNumbers.Merge(remote.task.PreviousNumbers)
		chosen.task.Deliveries = local.task.Deliveries.Merge(remote.task.Deliveries)
		chosen.task.Development = local.task.Development.Merge(remote.task.Development)
		chosen.task.Requires = local.task.Requires.Merge(remote.task.Requires)
		chosen.task.History, err = local.task.History.Merge(remote.task.History)
		if err != nil {
			return zero, err
		}
		a, b, _ := local.task.Checks.Merge(remote.task.Checks)
		chosen.task.Checks = a
		if useRemote {
			chosen.task.Checks = b
		}
	}
	merged, err := chosen.record(chosen.life)
	if err != nil {
		return zero, err
	}
	if local == nil || merged.Hash != prior.Hash {
		if err = chosen.writeAgainst(tx, local); errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{Deferred: true}, nil
		} else if err != nil {
			return zero, err
		}
		// 同步落库时可能因本机已有同号任务而调整展示号。比较实际保存的便携版本，不能把来项原号当作写入结果。
		if rec.EntityType == "task" {
			stored, readErr := localPlan(tx, "task", rec.EntityID)
			if readErr != nil {
				return zero, readErr
			}
			if stored == nil {
				return zero, errTaskConflict
			}
			merged, err = stored.record(stored.life)
			if err != nil {
				return zero, err
			}
		}
		if err = tx.Commit(); err != nil {
			return zero, err
		}
		res.Applied, res.NotifyChange = true, true
	}
	// 合并结果不等于远端时，保留远端摘要为基线，内核在本轮推送差异。写入合并结果本身不会登记本机事件。
	if independent {
		res.Conflict = nil
	}
	res.NeedsPush = merged.Hash != rec.Hash
	res.NewHash = rec.Hash
	if patch == nil && base != nil && !base.Deleted && base.BaseHLC != "" && prior.Hash != "" && merged.Hash == prior.Hash {
		reconcilePlanReplay(prior, rec, comparison, &res)
	}
	return res, nil
}

// completionReplayBase 接收 base（*wbstore.SyncState，可能为空的旧账本）和 hash（string，本机完整任务摘要）。
// 返回仅供本轮版本比较使用的基线或规范化错误。值接收者只修改任务副本，不写数据库或出站队列。
func (p planVersion) completionReplayBase(base *wbstore.SyncState, hash string) (*wbstore.SyncState, error) {
	if base == nil || base.LocalDirty || base.Deleted || base.BaseHLC == "" || base.BaseHash == "" ||
		hash == "" || hash == base.BaseHash || p.task.DoneAt == nil || p.task.DoneAt.Nanosecond() == 0 {
		return base, nil
	}
	// 旧程序在本机保存完整时刻，但上传时截到秒。只还原这一处旧格式，再核对包括
	// 分类、工作明细和回收状态在内的整条摘要。任何其他差异仍须按未同步修改处理。
	p.task.DoneAt = syncer.TruncTimePtr(p.task.DoneAt)
	legacy, err := syncer.CanonicalHash(p.task)
	if err != nil {
		return nil, err
	}
	if legacy != base.BaseHash {
		return base, nil
	}
	// 不把旧分支的冲突备份登记为新编辑，否则同轮随后到达的人工决议会被临时时钟挡住。
	// 仅替换比较摘要，不截断实际完成时间，避免影响同一秒内的排程释放和恢复。
	clean := *base
	clean.BaseHash = hash
	return &clean, nil
}

// reconcilePlanReplay 接收 prior、rec（本机和已核验字段的远端记录）、base（同步账本）和 res（回执指针）。
// 仅在合入没有改变本机正文及生命周期时调整回执，无返回值或额外读写。保留冲突双方供用户核对。
func reconcilePlanReplay(prior, rec syncer.ChangeRecord, base *wbstore.SyncState, res *syncer.ApplyResult) {
	// 升级设备先读到与旧端同时编辑的早期分支。已发布的本机版本若原样胜出，不能再登记一次本机写入。
	// 否则内核会把旧分支的摘要与较新的本机时钟配对，后续直接基于本机版本的决议会被误判成离线竞争。
	if !base.LocalDirty && base.BaseHash == prior.Hash && !res.Applied && res.Conflict != nil && res.Conflict.Kind == "edit_conflict" &&
		rec.BaseHLC != "" && rec.BaseHLC != base.BaseHLC && syncer.CompareHLC(rec.HLC, base.BaseHLC) < 0 {
		res.NeedsPush = false
		return
	}
	// 空白设备逐条重放时，旧端补丁留下的临时合并结果可能已由另一台设备原样发布。
	// 仅当完整正文相同且直接承接当前基线时，用这次发布的时钟确认收敛。保留本次拉取才生成的
	// 临时时钟会让同批下一条人工决议失去直接前序，被当作过期版本挡住。
	if base.LocalDirty && base.BaseHash != prior.Hash && prior.Hash == rec.Hash && rec.BaseHLC == base.BaseHLC &&
		syncer.CompareHLC(rec.HLC, base.BaseHLC) > 0 {
		res.NewHLC = rec.HLC
	}
}

// recycleConflict 接收 ctx、kind、id（请求上下文、类型、标识），返回冲突决议结果或错误。
// 选择删除时只回收，已有回收批次不重建。已不存在的旧记录沿用原墓碑确认流程。
func (s *Store) recycleConflict(ctx context.Context, kind, id string) error {
	table, err := recycleTable(kind)
	if err != nil {
		return err
	}
	var expected removalVersion
	var raw string
	err = s.db.QueryRowContext(ctx, "SELECT project_id,updated_at,lifecycle_json FROM "+table+" WHERE id=?", id).Scan(&expected.project, &expected.updated, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return s.removeOwned(kind, id, conflictRemoval)
	}
	if err != nil {
		return err
	}
	state, err := readLifecycle(raw)
	if err != nil {
		return err
	}
	if state != nil {
		// 旧冲突没有恢复批次，无法证明选择删除时用户看过恢复后的内容。要求从看板重新确认。
		if state.RecycledAt == nil {
			return errRemovalConflict
		}
		return s.RecordSyncChange(SyncModProjects, kind, id, false)
	}
	return s.changeRecycle(ctx, kind, id, expected, "")
}

// resolvePlanContent 接收 ctx、kind、id 及 payload（用户选择的正文），返回校验、事务或出站错误。
// 冲突中心只选择正文，恢复必须由回收站核对批次。同一事务保护本机最新生命周期。
func (s *Store) resolvePlanContent(ctx context.Context, kind, id string, payload json.RawMessage) error {
	selected, err := decodePlan(kind, id, payload)
	if err != nil {
		return err
	}
	// 冲突写入同样使用同步落库方法。若本机回收登记尚未完成，先保留回执，避免正文更新清掉补登记标记。
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	if err = s.recoverEntityReceipt(kind, id); err != nil {
		return errPreviousReceipt
	}
	if err = s.requireRemovalReceipts(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := localPlan(tx, kind, id)
	if err != nil {
		return err
	}
	if current != nil {
		if current.project != selected.project {
			return errRemovalConflict
		}
		selected.life = current.life
		if kind == "task" {
			if err = prepareWorkResolution(tx, current, &selected); err != nil {
				return err
			}
		}
		// 人工选择正文不构成撤销后续任务关联的授权，继续沿用每个任务已确认的最高版本。
		if kind == "requirement" {
			selected.requirement.Links = current.requirement.Links.Merge(selected.requirement.Links)
		}
	}
	if err = selected.writeAgainst(tx, current); err != nil {
		return err
	}
	return s.commitConflictContent(tx, kind, id)
}
