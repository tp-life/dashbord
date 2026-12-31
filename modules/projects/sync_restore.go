// 本文件处理项目快照恢复。项目自有数据共享事务，外部所有者通过既有端口单独确认。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dashbord/modules/projects/domain/profile"
	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

// snapshotProject 接收 rec（syncer.ChangeRecord，快照中的单个项目），返回项目载荷或字段与版本错误。
// 预览、恢复及补偿共用纯校验。旧版可省略阶段和助手限制，未来版本的未知值不能被当作默认许可。
// 在计算脱敏差异前核对每个子项，避免无效的关系版本、模板或重复命令在用户确认后才被数据库拒绝。
func snapshotProject(rec syncer.ChangeRecord) (projectPayload, error) {
	var p projectPayload
	if decodePortable(rec.Payload, &p) != nil || strings.TrimSpace(p.Name) == "" || !profile.ValidStage(p.Stage) ||
		p.AIPolicy != "" && p.AIPolicy != "review" && p.AIPolicy != "disabled" ||
		p.Recycle.Validate() != nil || p.Columns.Validate() != nil || p.Knowledge.Validate() != nil || p.BriefTemplates.Validate() != nil {
		return projectPayload{}, errors.New("项目内容、使用限制或回收批次无效")
	}
	if _, err := scriptProjection(rec.EntityID, p.Scripts); err != nil {
		return projectPayload{}, err
	}
	return p, nil
}

// snapshotMilestone 接收 rec（syncer.ChangeRecord，快照中的单个里程碑），返回校验后的载荷或格式错误。
// 沿用计划领域的权重和生命周期规则，允许历史快照省略权重，不将明确越界的值改写成默认值。
func snapshotMilestone(rec syncer.ChangeRecord) (projectMilestonePayload, error) {
	version, err := decodePlan("milestone", rec.EntityID, rec.Payload)
	if err != nil || strings.TrimSpace(version.milestone.Title) == "" {
		return projectMilestonePayload{}, errors.New("里程碑内容、权重或回收版本无效")
	}
	return version.milestone, nil
}

// snapshotTask 接收 rec（快照中的单条任务），返回已校验的便携任务或格式、归属、类型与生命周期错误。
// 预览与实际恢复共用纯解析步骤，未知分类不得在预览时通过、写入时降格。此处不查询或锁定数据库。
func snapshotTask(rec syncer.ChangeRecord) (projectTaskPayload, error) {
	version, err := decodePlan("task", rec.EntityID, rec.Payload)
	t := version.task
	if err != nil {
		return projectTaskPayload{}, err
	}
	if strings.TrimSpace(t.Title) == "" || t.Number <= 0 || (t.Status != "" && !validTaskStatus[t.Status]) {
		return projectTaskPayload{}, errors.New("任务数据无效")
	}
	return t, nil
}

// projectRestorePolicy 按适配器实例限定恢复权限，常规同步和其他所有者无法复用本次请求。
type projectRestorePolicy struct{ adapter *ProjectsAdapter }

// WithRestorePolicyV1 接收 ctx（单次恢复上下文）和 allowed（本机是否允许恢复凭据），返回附加权限的上下文，无错误。
// 备份中的凭据标记只能说明原件包含敏感值，不能替本机用户授予覆盖权限。
func (a *ProjectsAdapter) WithRestorePolicyV1(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, projectRestorePolicy{a}, &restoreSession{allowed: allowed})
}

// RestoreSnapshot 在 ctx（context.Context）下按依赖顺序恢复 records（[]syncer.ChangeRecord）。
// opts（syncer.ApplyOpts）提供此次合入的凭据权限。返回已提交数量及 error。
// 引擎仅在返回 nil 错误时重设模块基线，任何缺项、取消或下游不完整回执都必须返回错误。
func (a *ProjectsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	// 同时约束项目自有字段和委托部署所有者的选项，不改变内核传给其他适配器的值。
	session, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if err := a.st.enterProjectWrite(ctx, session, true); err != nil {
		return res, err
	}
	defer a.st.endProjectWrite()
	if session == nil || session.checkpoint == "" {
		if err := a.requireRestoreComplete(ctx); err != nil {
			return res, err
		}
	}
	if session != nil {
		if session.owned == nil {
			return res, errors.New("尚未核对本机项目安全副本")
		}
		opts.IncludeCredentials = opts.IncludeCredentials && session.allowed
	}
	// 一个模块恢复包含项目与部署两个所有者的提交窗口。标志跨越两次提交，清理预检不能在间隙认为恢复结束。
	if !a.st.restoring.CompareAndSwap(false, true) {
		return res, errors.New("项目恢复正在进行")
	}
	defer a.st.restoring.Store(false)
	if err := a.requireKnownPartitions(); err != nil {
		return res, err
	}
	groups := make(map[string][]syncer.ChangeRecord)
	identities := make(snapshotIndex, len(records))
	active := 0
	partial := session != nil && session.selection != nil
	if partial && (session.beforeReset != nil || session.checkpoint == "" || len(records) != len(session.selection.Write)) {
		return res, errRestorePending
	}
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		// 局部授权只能写入确认过的一组正文。重新计算实际摘要并绑定原选择，不能用替换后的摘要扩大范围。
		// 拒绝发生在写事务之前，不会触发补偿、重置同步基线或留下中断标记。
		if err := identities.check(rec, !partial); err != nil {
			if partial {
				return res, errRestorePending
			}
			return res, err
		}
		skip := rec.Deleted || rec.EntityType == "git_account"
		if partial {
			key := recovery.Key{Kind: rec.EntityType, ID: rec.EntityID}
			if skip || !session.selection.Write[key] || rec.Hash != session.selectedHashes[key] {
				return res, errRestorePending
			}
		}
		if !skip {
			active++
			groups[rec.EntityType] = append(groups[rec.EntityType], rec)
		}
	}
	// 环境与实例由同一部署分区在一个事务恢复，项目所有者只传递版本化信封。
	deps := append(groups["deploy_environment"], groups["deployment"]...)
	bridge := a.st.hooks.DeploymentSync
	if len(deps) != 0 && bridge == nil {
		return res, errors.New("快照含部署记录，部署恢复能力不可用")
	}
	// 先确认部署所有者支持条件写入，避免项目提交后才发现无法检查实例版本。
	checked, _ := bridge.(checkedDeploymentRestoreV1)
	if session != nil && len(deps) > 0 && session.deliverDeployments == nil && checked == nil {
		return res, errors.New("部署模块无法核对安全副本，请升级后重试")
	}
	// 预览之后仍可能记录新的冲突。直接调用恢复接口也必须重新核对完整范围，不能以旧预览代替提交条件。
	// 在开启业务事务前读宿主账本，避免单连接自锁。失败时不写入项目、部署或恢复检查点。
	if count, err := a.st.restoreConflictCount(ctx, session); err != nil {
		return res, err
	} else if count > 0 {
		return res, fmt.Errorf("请先处理 %d 个项目同步冲突，再重新预览恢复", count)
	}
	// 写入期间只使用当前事务。即使最后一条任务失败，也不能留下先前已更新的父项目。
	if session != nil || active > len(deps) {
		tx, err := a.st.db.BeginTx(ctx, nil)
		if err != nil {
			return res, err
		}
		defer tx.Rollback()
		if session != nil {
			if err := a.checkRestoreBaseline(ctx, tx, session.owned); err != nil {
				return res, err
			}
		}
		// 先恢复来源明确覆盖的项目归属，再写组清理凭证。仍在使用原组的本机独有项目由触发器保护，整批回滚。
		for _, kind := range []string{projectDeletionKind, taskDeletionKind, milestoneDeletionKind, iterationDeletionKind, requirementDeletionKind, "group", "project", groupDeletionKind, "release_plan", "run_profile", "workflow", "milestone", "iteration", "requirement", "task"} {
			for _, rec := range groups[kind] {
				if err := ctx.Err(); err != nil {
					return res, err
				}
				if err := a.st.restoreRecord(tx, rec, opts.IncludeCredentials); err != nil {
					return res, fmt.Errorf("恢复 %s/%s 失败：%w", kind, rec.EntityID, err)
				}
			}
		}
		// 快照顺序不保证父项在前。等全部行落入同一事务后，逐个复核受影响的上下游，违规时整批回滚。
		// 仅核对本次写入的迭代及引用它的任务。无关项目的遗留数据不应阻止单项恢复。
		// 任务与迭代均可先到，内连接只在两端都存在时判定归属，缺失的目标留待同步。
		for _, rec := range groups["iteration"] {
			var invalid bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM projects_iterations i JOIN projects_tasks t ON t.iteration_id=i.id
 WHERE i.id=? AND i.project_id<>t.project_id)`, rec.EntityID).Scan(&invalid); err != nil {
				return res, err
			}
			if invalid {
				return res, errIterationConflict
			}
		}
		for _, rec := range groups["task"] {
			if err := validateRestoredHierarchy(tx, rec.EntityID); err != nil {
				return res, err
			}
		}
		// 与本模块首批写入原子登记中断标记，避免进程在部署事务或同步账本提交前退出而丢失暂停状态。
		if session != nil && session.checkpoint != "" {
			// 只有实际跨所有者时才需要保留提交版本。先在事务内读回，不能在提交后把其他用户的新编辑当成本批写入。
			if len(deps) > 0 {
				if err := a.captureCommitted(ctx, tx, session); err != nil {
					return res, err
				}
			}
			if err := session.stageRestore(tx, records); err != nil {
				return res, err
			}
		}
		if err := tx.Commit(); err != nil {
			return res, err
		}
		// 恢复可能替换授权、任务和关联笔记，旧会话不能跨越恢复边界。
		a.st.restoreEpoch.Add(1)
		a.st.aiRuns.cancel("")
		res.Restored = active - len(deps)
	}
	if len(deps) == 0 {
		return res, a.confirmRestore(ctx, session)
	}
	// 部署所有者单独开启恢复事务，不能持有 SQLite 写锁调用它，也不能假设跨所有者回滚。
	if err := ctx.Err(); err != nil {
		return a.deploymentFailure(ctx, session, res, 0, len(deps), err)
	}
	var n int
	var err error
	if session != nil && session.deliverDeployments != nil {
		// 部署所有者已预检该版本，只有本次专用交付函数获准进入恢复事务，不向普通接口开放绕行。
		n, err = session.deliverDeployments(ctx, deps, opts)
	} else if session != nil {
		n, err = checked.RestoreCheckedV1(ctx, deps, opts, session.deployments)
	} else {
		n, err = bridge.RestoreSnapshot(ctx, deps, opts)
	}
	if n >= 0 && n <= len(deps) {
		res.Restored += n
		res.Skipped = len(deps) - n
	}
	if err != nil || n != len(deps) {
		return a.deploymentFailure(ctx, session, res, n, len(deps), err)
	}
	return res, a.confirmRestore(ctx, session)
}

// restoreRecord 在 tx（*sql.Tx，调用方事务）还原 rec（syncer.ChangeRecord），不产生出站记录。
// includeCredentials（bool）与载荷标记共同决定是否恢复凭据。返回格式、关联或写入错误。
// 只报告错误类别，避免解析错误把原始配置和敏感字段带入诊断。
func (s *Store) restoreRecord(tx *sql.Tx, rec syncer.ChangeRecord, includeCredentials bool) error {
	switch rec.EntityType {
	case projectDeletionKind:
		// 恢复只能补齐身份保护。若原项目或清单中任一成员仍在使用，触发器会让整个项目事务回滚。
		d, err := decodeProjectDeletion(rec.Payload, rec.EntityID)
		if err != nil {
			return err
		}
		return putProjectDeletion(tx, d)
	case groupDeletionKind, taskDeletionKind, iterationDeletionKind, requirementDeletionKind, milestoneDeletionKind:
		// 备份只补齐本机缺少的保护，不允许靠恢复操作清理现存任务。数据库触发器在同一事务中复核互斥性。
		d, err := decodeDeletion(rec.Payload, strings.TrimSuffix(rec.EntityType, "_deletion"), rec.EntityID)
		if err != nil {
			return err
		}
		return putDeletion(tx, d)
	case "group":
		group, err := decodePlan("group", rec.EntityID, rec.Payload)
		if err != nil {
			return err
		}
		return group.write(tx)
	case "project":
		p, err := snapshotProject(rec)
		if err != nil {
			return err
		}
		// 快照表达期望的有效引用。恢复旧选择也需保留更高的删除版本，避免旧设备重放后再次翻转。
		var previous, templatesJSON string
		err = tx.QueryRow("SELECT knowledge_json,brief_templates_json FROM projects_items WHERE id=?", rec.EntityID).Scan(&previous, &templatesJSON)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			// 显式恢复以快照时的模板为准。把快照后新增的模板记为移除，避免离线设备把它们再次带回。
			templates, e := decodeBriefTemplates(templatesJSON)
			if e != nil {
				return e
			}
			p.BriefTemplates, e = templates.Restore(p.BriefTemplates)
			if e != nil {
				return e
			}
			current, e := decodeKnowledge(previous)
			if e != nil {
				return e
			}
			p.Knowledge, err = current.Restore(p.Knowledge)
			if err != nil {
				return err
			}
		}
		_, err = s.upsertProject(tx, fromProjectPayload(rec.EntityID, p), includeCredentials && p.HasSecrets)
		return err
	case "run_profile", "workflow":
		v, err := decodeRunProfile(rec.EntityType, rec.EntityID, rec.Payload)
		if err != nil {
			return err
		}
		return insertRunProfile(tx, v, false)
	case "release_plan":
		p, err := decodeReleasePlan(rec.EntityID, rec.Payload)
		if err != nil {
			return err
		}
		_, err = insertReleasePlan(tx, p, false)
		return err
	case "iteration", "requirement":
		p, err := decodePlan(rec.EntityType, rec.EntityID, rec.Payload)
		if err != nil {
			return err
		}
		return p.write(tx)
	case "milestone":
		m, err := snapshotMilestone(rec)
		if err != nil {
			return err
		}
		return upsertMilestone(tx, fromMilestonePayload(rec.EntityID, m))
	case "task":
		t, err := snapshotTask(rec)
		if err != nil {
			return err
		}
		_, err = upsertTask(tx, fromTaskPayload(rec.EntityID, t), true)
		return err
	default:
		return errors.New("无法识别的项目记录")
	}
}

// snapshotIndex 在单个来源内核对稳定身份。预览、选择器与实际写入各自重新构建，不能跨来源或跨请求复用。
type snapshotIndex map[recovery.Key]struct{}

// check 接收 rec（syncer.ChangeRecord，来源快照记录）和 allowLegacy（bool，是否兼容无摘要的历史直接恢复）。
// 返回身份、实体类型、字段或摘要错误。先查重再跳过墓碑和旧账号，避免按排列顺序恢复同一身份的不同版本。
// 提供摘要时一律在脱敏和变更生命周期前核对，外部分区只校验信封，不解释其业务字段。
func (index snapshotIndex) check(rec syncer.ChangeRecord, allowLegacy bool) error {
	if err := checkProjectKind(rec.EntityType); err != nil {
		return err
	}
	if strings.TrimSpace(rec.EntityID) == "" {
		return errors.New("恢复记录缺少稳定标识")
	}
	if err := checkFieldVersion(rec); err != nil {
		return err
	}
	key := recovery.Key{Kind: rec.EntityType, ID: rec.EntityID}
	if _, exists := index[key]; exists {
		return fmt.Errorf("项目快照标识重复 %s/%s", rec.EntityType, rec.EntityID)
	}
	index[key] = struct{}{}
	if rec.Deleted || rec.EntityType == "git_account" {
		return nil
	}
	if err := checkPortableFields(rec.EntityType, rec.Payload); err != nil {
		return fmt.Errorf("恢复 %s/%s 失败：%w", rec.EntityType, rec.EntityID, err)
	}
	if allowLegacy && rec.Hash == "" {
		if !json.Valid(rec.Payload) {
			return fmt.Errorf("项目快照格式错误 %s/%s", rec.EntityType, rec.EntityID)
		}
		return nil
	}
	if hash, err := syncer.CanonicalHash(rec.Payload); err != nil || hash != rec.Hash {
		return fmt.Errorf("项目记录内容与摘要不一致 %s/%s", rec.EntityType, rec.EntityID)
	}
	return nil
}
