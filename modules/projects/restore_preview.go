// 模块恢复预览只将适配器载荷转换为领域可比较的事实。只读导出，不调用写入器、创建事务或推进同步游标。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

// deploymentComparisonV1 由部署所有者实现。预览只能取得弱引用、无凭据摘要及是否带凭据，不能解释实例私有字段。
type deploymentComparisonV1 interface {
	RestoreComparisonV1(context.Context, syncer.ChangeRecord) (string, string, bool, error)
}

// restoreItems 接收 ctx（预览上下文）和 records（来源或本机导出），返回领域事实或格式、归属、内容摘要错误。
// 预览与写入使用同一组版本及字段规则。任何不认识的类型都停止处理，不以忽略未知记录的方式缩小恢复范围。
func (a *ProjectsAdapter) restoreItems(ctx context.Context, records []syncer.ChangeRecord) ([]recovery.Item, error) {
	items := make([]recovery.Item, 0, len(records))
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := checkSnapshotRecord(r); err != nil {
			return nil, err
		}
		it := recovery.Item{Key: recovery.Key{Kind: r.EntityType, ID: r.EntityID}, Skip: r.Deleted || r.EntityType == "git_account"}
		if it.Skip {
			items = append(items, it)
			continue
		}
		hash, err := syncer.CanonicalHash(r.Payload)
		if err != nil || hash != r.Hash {
			return nil, errors.New("项目记录内容与摘要不一致")
		}
		it.Full, it.Public = hash, hash
		switch r.EntityType {
		case "group":
			if _, err := decodePlan("group", r.EntityID, r.Payload); err != nil {
				return nil, err
			}
		case "project":
			var p projectPayload
			if decodePortable(r.Payload, &p) != nil || strings.TrimSpace(p.Name) == "" || p.Recycle.Validate() != nil || p.Columns.Validate() != nil {
				return nil, errors.New("项目内容或回收批次无效")
			}
			// 预览和实际写入采用同一身份规则，不让重复脚本在恢复时覆盖同一组本机凭据。
			if _, err := scriptProjection(r.EntityID, p.Scripts); err != nil {
				return nil, err
			}
			it.Group = p.GroupID
			it.Slug = normalizeSlug(p.Slug, p.Name)
			it.Credentials = p.HasSecrets
			it.Public, err = syncer.CanonicalHash(toProjectPayload(fromProjectPayload(r.EntityID, p), false))
		case "iteration", "requirement":
			p, decodeErr := decodePlan(r.EntityType, r.EntityID, r.Payload)
			if decodeErr != nil {
				return nil, decodeErr
			}
			it.Project = p.project
		case "milestone":
			var m projectMilestonePayload
			if decodePortable(r.Payload, &m) != nil || m.ProjectID == "" || strings.TrimSpace(m.Title) == "" || m.Lifecycle.Validate() != nil {
				return nil, errors.New("里程碑内容或回收版本无效")
			}
			it.Project = m.ProjectID
		case projectDeletionKind:
			d, decodeErr := decodeProjectDeletion(r.Payload, r.EntityID)
			if decodeErr != nil {
				return nil, decodeErr
			}
			it.Project = d.Project
			for _, member := range d.Members {
				it.Retired = append(it.Retired, recovery.Key{Kind: member[0], ID: member[1]})
			}
		case groupDeletionKind, taskDeletionKind, iterationDeletionKind, requirementDeletionKind, milestoneDeletionKind:
			d, decodeErr := decodeDeletion(r.Payload, strings.TrimSuffix(r.EntityType, "_deletion"), r.EntityID)
			if decodeErr != nil {
				return nil, decodeErr
			}
			it.Project = d.Project
		case "task":
			t, decodeErr := snapshotTask(r)
			if decodeErr != nil {
				return nil, decodeErr
			}
			it.Iteration = t.IterationID
			it.Project, it.Milestone, it.Number, it.ParentTask = t.ProjectID, t.MilestoneID, t.Number, t.ParentID
		case "run_profile", "workflow":
			version, decodeErr := decodeRunProfile(r.EntityType, r.EntityID, r.Payload)
			if decodeErr != nil {
				return nil, decodeErr
			}
			it.Project = version.ProjectID
		case "release_plan":
			plan, decodeErr := decodeReleasePlan(r.EntityID, r.Payload)
			if decodeErr != nil {
				return nil, decodeErr
			}
			it.Project = plan.ProjectID
		case "deployment", "deploy_environment":
			owner, ok := a.st.hooks.DeploymentSync.(deploymentComparisonV1)
			if !ok {
				// 只保留通过信封摘要校验的身份，禁止推测实例归属或凭据。整模块报告阻止提交，
				// 用户可另外选择项目自有内容。已有部署基线仍由 requireKnownPartitions 保护。
				it.Unavailable = true
				break
			}
			it.Project, it.Public, it.Credentials, err = owner.RestoreComparisonV1(ctx, r)
		default:
			return nil, errors.New("不支持的项目恢复类型，请升级后重试")
		}
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, nil
}

// PreviewRestoreV1 接收 ctx（请求上下文）、source 和 local（两组同步记录）及 allow（凭据授权）。
// 返回只含计数和解释的协议 JSON 或校验错误。未解决冲突会使恢复后续基线不确定，必须先处理。
func (a *ProjectsAdapter) PreviewRestoreV1(ctx context.Context, source, local []syncer.ChangeRecord, allow bool) ([]byte, error) {
	src, err := a.restoreItems(ctx, source)
	if err != nil {
		return nil, err
	}
	dst, err := a.restoreItems(ctx, local)
	if err != nil {
		return nil, err
	}
	compare := recovery.Compare
	session, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if session != nil && session.selection != nil {
		compare = recovery.CompareSelection
	}
	report, err := compare(src, dst, allow)
	if err != nil {
		return nil, err
	}
	// 只查本模块的账本，数据库调用之间不持有写锁。提交前由宿主使用同一批保护记录重新计算。
	count, err := a.st.restoreConflictCount(ctx, session)
	if errors.Is(err, errConflictIndexIncomplete) {
		report.Blockers = append(report.Blockers, errConflictIndexIncomplete.Error())
	} else if err != nil {
		return nil, errors.New("无法核对项目同步冲突")
	} else if count > 0 {
		report.Blockers = append(report.Blockers, fmt.Sprintf("请先处理 %d 个项目同步冲突。", count))
	}
	pending, err := a.st.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		return nil, errors.New("无法核对项目待同步修改")
	}
	if len(pending) > 0 {
		report.Notices = append(report.Notices, fmt.Sprintf("本机还有 %d 条待同步修改，恢复会覆盖同一标识的历史字段。", len(pending)))
	}
	// 业务副本不含同步账本。单条只读查询区分业务中断与内核可能已开始清理的状态，避免承诺离线恢复能解除所有暂停。
	var uncertain bool
	if err := a.st.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM projects_restore_pending WHERE ledger_pending=1)").Scan(&uncertain); err != nil {
		return nil, errRestorePending
	}
	if uncertain {
		report.Notices = append(report.Notices, "上次远端恢复的同步进度尚未核实。从本机副本恢复只能还原内容，需完成远端恢复才能重新同步。")
	}
	return json.Marshal(report)
}
