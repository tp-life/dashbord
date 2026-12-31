// 项目局部恢复适配器负责生成可搜索的名称清单，以及把领域选出的身份映射回原协议记录。
// 所选数据仍由本模块的恢复事务处理，不调用整模块回滚，也不向宿主提供任务、部署等业务类型。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

// restoreOption 只供主动打开选择器时展示。引用由稳定身份生成，不包含正文、凭据字段、目录或载荷摘要。
type restoreOption struct {
	Ref    string `json:"ref"`
	Label  string `json:"label"`
	Parent string `json:"parent,omitempty"`
}

// optionRef 接收 k（记录身份），返回按类型隔离的选择标识，无错误。引用只用于定位，不能替代确认令牌。
func optionRef(k recovery.Key) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(k.Kind+"\x00"+k.ID)))
}

// optionTitle 接收 r（已核对的记录）及 item（对应领域事实），返回用于区分同名目标的短标题。
// 无效类型返回空字符串。只解析名称和标题，不回传业务载荷或错误中的原文。
func optionTitle(r syncer.ChangeRecord, item recovery.Item) string {
	var header struct {
		Name  string `json:"name"`
		Slug  string `json:"slug"`
		Title string `json:"title"`
	}
	if json.Unmarshal(r.Payload, &header) != nil {
		return ""
	}
	switch item.Kind {
	case "group":
		return "项目组 · " + header.Name + " (" + item.ID + ")"
	case "project":
		return "项目 · " + header.Name + " (" + normalizeSlug(header.Slug, header.Name) + ")"
	case "iteration":
		return "迭代 · " + header.Title
	case "requirement":
		return "需求 · " + header.Title
	case "milestone":
		return "里程碑 · " + header.Title
	case "task":
		return fmt.Sprintf("任务 #%d · %s", item.Number, header.Title)
	}
	return ""
}

// RestoreOptionsV1 接收 ctx（请求上下文）、rows（来源记录）、query（检索词）、offset 和 limit（分页位置与条数）。
// 返回候选页的 JSON 或格式错误。只在当前请求内检索，保持原件顺序，同名任务用项目和编号区分。
func (a *ProjectsAdapter) RestoreOptionsV1(ctx context.Context, rows []syncer.ChangeRecord, query string, offset, limit int) ([]byte, error) {
	if offset < 0 || limit < 1 || limit > 50 {
		return nil, errors.New("恢复选项分页无效")
	}
	items, err := a.restoreItems(ctx, rows)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for i, it := range items {
		if it.Kind == "project" && !it.Skip {
			names[it.ID] = optionTitle(rows[i], it)
		}
	}
	page := struct {
		Items []restoreOption `json:"items"`
		More  bool            `json:"more"`
	}{Items: []restoreOption{}}
	query = strings.ToLower(strings.TrimSpace(query))
	for i, it := range items {
		if it.Skip || (it.Kind != "group" && it.Kind != "project" && it.Kind != "task" && it.Kind != "iteration" && it.Kind != "requirement" && it.Kind != "milestone") {
			continue
		}
		label, parent := optionTitle(rows[i], it), names[it.Project]
		if query != "" && !strings.Contains(strings.ToLower(label+" "+parent), query) {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		if len(page.Items) == limit {
			page.More = true
			break
		}
		page.Items = append(page.Items, restoreOption{optionRef(it.Key), label, parent})
	}
	return json.Marshal(page)
}

// keepLocalHistory 接收 row（来源）与 old（同一身份的现存记录），返回保留本机生命周期和创建时间的记录或编码错误。
// 局部恢复正文不能隐式撤销回收、降低批次版本，或改写创建时间。不可变计划仍由原校验规则拒绝差异。
func keepLocalHistory(row, old syncer.ChangeRecord) (syncer.ChangeRecord, error) {
	if old.EntityID == "" || row.EntityType == "release_plan" || row.EntityType == "run_profile" || row.EntityType == "workflow" || isPlanDeletion(row.EntityType) {
		return row, nil
	}
	if row.EntityType == "task" {
		desired, err := decodePlan("task", row.EntityID, row.Payload)
		if err != nil {
			return row, err
		}
		live, err := decodePlan("task", old.EntityID, old.Payload)
		if err != nil {
			return row, err
		}
		if desired.project != live.project {
			return row, errTaskConflict
		}
		// 选择旧检查清单也是一次新编辑。保留创建时间和回收历史，避免旧版本复活已被用户移除的检查项。
		desired.task.Checks, err = live.task.Checks.Reapply(desired.task.Checks)
		if err != nil {
			return row, err
		}
		// 回滚选用快照中的有效边，但移除也需生成更高版本。已发生的人工推进记录不随正文回滚消失。
		// 不认识议题的旧快照没有清空标签的能力。已有来源的快照可以显式恢复当时的空集。
		if desired.task.Issue == nil {
			desired.task.IssueLabels = live.task.IssueLabels
		}
		desired.task.Issue = live.task.Issue.Merge(desired.task.Issue)
		desired.task.PreviousNumbers = live.task.PreviousNumbers.Merge(desired.task.PreviousNumbers)
		desired.task.Deliveries = live.task.Deliveries.Merge(desired.task.Deliveries)
		desired.task.Development, err = live.task.Development.Restore(desired.task.Development)
		if err != nil {
			return row, err
		}
		desired.task.Requires, err = live.task.Requires.Restore(desired.task.Requires)
		if err != nil {
			return row, err
		}
		desired.task.History, err = live.task.History.Merge(desired.task.History)
		if err != nil {
			return row, err
		}
		desired.task.CreatedAt = live.task.CreatedAt
		return desired.record(live.life)
	}
	if row.EntityType == "requirement" {
		desired, err := decodePlan(row.EntityType, row.EntityID, row.Payload)
		if err != nil {
			return row, err
		}
		live, err := decodePlan(old.EntityType, old.EntityID, old.Payload)
		if err != nil {
			return row, err
		}
		if live.project != desired.project {
			return row, errRequirementConflict
		}
		// 局部恢复是用户的新操作。先取两侧最高关系版本，再把关系调整到快照选择，避免下一轮同步撤销恢复。
		restored, err := live.requirement.Links.Restore(desired.requirement.Links)
		if err != nil {
			return row, err
		}
		desired.requirement.Links = restored
		return desired.record(live.life)
	}
	var next, current map[string]json.RawMessage
	if json.Unmarshal(row.Payload, &next) != nil || json.Unmarshal(old.Payload, &current) != nil || next == nil || current == nil {
		return row, errors.New("无法核对局部恢复记录的历史")
	}
	// 历史客户端可能改变字段名大小写。结构解码按大小写折叠匹配，而映射删除仅按原键匹配。
	// 先移除来源中所有等价拼写，再按标准字段名写回本机历史，避免局部恢复暗中改变回收状态。
	for _, field := range []string{"recycle", "lifecycle", "created_at"} {
		for key := range next {
			if strings.EqualFold(key, field) {
				delete(next, key)
			}
		}
		for key, value := range current {
			if strings.EqualFold(key, field) {
				next[field] = value
				break
			}
		}
	}
	return encodeProjectRecord(row.EntityType, row.EntityID, next)
}

// SelectRestoreV1 接收 ctx（单次请求）、rows 和 local（来源与保护记录）、ref（选择标识）。
// 返回局部写入记录、确认提示及依赖或权限错误。保护和并发复核仍覆盖全模块，实际写入和登记只处理选中范围。
func (a *ProjectsAdapter) SelectRestoreV1(ctx context.Context, rows, local []syncer.ChangeRecord, ref string) ([]syncer.ChangeRecord, []string, error) {
	session, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if session == nil || session.selection != nil || session.checkpoint != "" || ref == "" {
		return nil, nil, errRestorePending
	}
	src, err := a.restoreItems(ctx, rows)
	if err != nil {
		return nil, nil, err
	}
	dst, err := a.restoreItems(ctx, local)
	if err != nil {
		return nil, nil, err
	}
	var root recovery.Key
	var title string
	for i, it := range src {
		if !it.Skip && optionRef(it.Key) == ref {
			root = it.Key
			title = optionTitle(rows[i], it)
			break
		}
	}
	plan, err := recovery.Select(root, src, dst)
	if err != nil {
		return nil, nil, err
	}
	current := make(map[recovery.Key]syncer.ChangeRecord, len(dst))
	for i, it := range dst {
		current[it.Key] = local[i]
	}
	var selected []syncer.ChangeRecord
	hashes := make(map[recovery.Key]string, len(plan.Write))
	var parents []string
	for i, it := range src {
		// 只展示单项需要沿用或补齐的项目、里程碑和父任务。沿用本机父项时显示当前名称，避免同名任务或项目改名导致误认。
		if root.Kind != "project" && it.Key != root {
			if plan.Reuse[it.Key] {
				parents = append(parents, "沿用本机"+optionTitle(current[it.Key], it))
			} else if plan.Write[it.Key] {
				parents = append(parents, "从备份补齐"+optionTitle(rows[i], it))
			}
		}
		if !plan.Write[it.Key] {
			continue
		}
		row, err := keepLocalHistory(rows[i], current[it.Key])
		if err != nil {
			return nil, nil, err
		}
		// 保留本机回收历史会改变正文，必须绑定合成结果，不能沿用备份中原行的摘要。
		hashes[it.Key] = row.Hash
		selected = append(selected, row)
	}
	// 只读核对上一次恢复范围。不能用一次无关的局部恢复顺带确认之前未登记的其他记录。
	// 写入前还会在同一事务重查，避免两次尝试之间的状态变化越过预览。
	if err := a.st.requireSelectionScope(ctx, plan); err != nil {
		return nil, nil, err
	}
	session.selection = &plan
	session.selectedHashes = hashes
	notices := []string{"已选择" + title + "。保留已有记录的回收状态，回收中的内容仍可在回收站查看。"}
	if root.Kind == "group" {
		notices = append(notices, "仅恢复组资料，不会改写任何项目的当前分组。")
	} else if root.Kind == "project" && plan.Unresolved {
		notices = append(notices, "包含该项目的需求、里程碑、任务和版本计划。部署模块不可用，无法核对关联数量，所有实例均不参与写入。")
	} else if root.Kind == "project" {
		notices = append(notices, fmt.Sprintf("包含该项目的需求、里程碑、任务和版本计划。来源中关联的 %d 个部署实例不参与写入。", plan.External))
	} else {
		notices = append(notices, strings.Join(parents, "，")+"。不会覆盖本机已有的父项及其他任务。")
	}
	return selected, notices, nil
}

// requireSelectionScope 接收 ctx（请求上下文）和 plan（选中集合）。返回遗留恢复范围冲突或查询错误。
// 单条查询无需额外写锁。前次补齐的父项现在可以复用，仍需允许同一选择重试出站登记。
func (s *Store) requireSelectionScope(ctx context.Context, plan recovery.Selection) error {
	_, _, err := restoreScope(s.db.QueryRowContext(ctx, pendingScopeSQL), &plan)
	return err
}
