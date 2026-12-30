// 学习模块的恢复预览只输出类别、计数与固定提示。保护副本和归档原文不离开宿主恢复请求。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/tp-life/workbench/syncer"
)

// restoreRow 是宿主恢复协议的单行计数。本机被移除的条目不属于输入，在提示区单独说明。
type restoreRow struct {
	Label   string `json:"label"`
	Add     int    `json:"add"`
	Replace int    `json:"replace"`
	Same    int    `json:"same"`
	Keep    int    `json:"keep"`
	Skip    int    `json:"skip"`
}

// restoreDetails 只携带去标识化统计，不包含标题、代码、身份或正文摘要。
type restoreDetails struct {
	Rows     []*restoreRow `json:"rows"`
	Blockers []string      `json:"blockers"`
	Notices  []string      `json:"notices"`
}

type restoreKey = [2]string

// restoreGroup 接收学习实体类型（字符串），返回固定展示分组。未知类型由完整性校验拒绝，不能直接作为页面标签。
func restoreGroup(kind string) string {
	switch kind {
	case "archive":
		return "归档清单"
	case "goal", "revision", "study_day", "plan_revision", "session", "resume":
		return "目标、日计划与专注"
	case doubtKind, "card", "deck", "card_review", "review_void", "relearn", "review_policy", "review_break", "card_receipt":
		return "卡片与复习"
	case "material", "material_batch", "relation", "share_receipt":
		return "资料、关系与分享"
	case "interview", "interview_msg":
		return "模拟面试"
	case "tutor_memory", "tutor_budget", "tutor_reminder":
		return "导师与记忆"
	case "report", "report_edit", "growth_removed":
		return "报告与成长"
	case "navigation", "settings":
		return "学习设置"
	case "lab_revision", researchEntity, libraryEntity, subjectEntity, languageEntity:
		return "专项学习与内容库"
	default:
		return "题目、作答与训练"
	}
}

// protectedRecords 接收经过校验的本机快照，返回普通归档不能覆盖的稳定键集合。解码失败时拒绝替换。
// 子项可能排在卡片之前，因此先收集卡片，再按实际所属卡片保护评分、撤销和重练。
func protectedRecords(local []syncer.ChangeRecord) (map[restoreKey]bool, error) {
	protected := map[restoreKey]bool{}
	for _, r := range local {
		k := restoreKey{r.EntityType, r.EntityID}
		switch r.EntityType {
		case "interview", "interview_msg":
			protected[k] = true
		case libraryEntity:
			e, err := decodeLibrary(r)
			if err != nil {
				return nil, err
			}
			protected[k] = e.Private()
		case "card":
			var ref struct {
				Source string `json:"source_kind"`
			}
			if err := json.Unmarshal(r.Payload, &ref); err != nil {
				return nil, err
			}
			protected[k] = ref.Source == "interview"
		}
	}
	for _, r := range local {
		switch r.EntityType {
		case doubtKind, "card_review", "review_void", "relearn":
			var ref struct {
				Card string `json:"card_id"`
			}
			if err := json.Unmarshal(r.Payload, &ref); err != nil {
				return nil, err
			}
			protected[restoreKey{r.EntityType, r.EntityID}] = protected[restoreKey{"card", ref.Card}]
		}
	}
	return protected, nil
}

// restorePlan 接收来源与保护记录、是否覆盖面试及是否保留本机独有项，返回脱敏说明与实际写入集合。
// 来源先单独验证，不能用本机偶然存在的父记录掩盖残缺归档。保留本机独有项时再次校验并集，拒绝不相容版本。
func restorePlan(source, local []syncer.ChangeRecord, private, retain bool) (restoreDetails, []syncer.ChangeRecord, error) {
	var detail restoreDetails
	protected, err := protectedRecords(local)
	if err != nil {
		return detail, nil, err
	}
	originals := map[restoreKey]string{}
	for _, r := range local {
		if r.EntityType != "archive" {
			originals[restoreKey{r.EntityType, r.EntityID}] = r.Hash
		}
	}
	groups := map[string]*restoreRow{}
	// row 接收类别字符串，返回本次请求内的计数器，无外部写入或错误。
	row := func(kind string) *restoreRow {
		label := restoreGroup(kind)
		if groups[label] == nil {
			groups[label] = &restoreRow{Label: label}
			detail.Rows = append(detail.Rows, groups[label])
		}
		return groups[label]
	}
	records := make([]syncer.ChangeRecord, 0, len(source))
	for _, r := range source {
		current := row(r.EntityType)
		if r.EntityType == "archive" || r.Deleted {
			current.Skip++
			continue
		}
		k := restoreKey{r.EntityType, r.EntityID}
		if !private && protected[k] {
			return detail, nil, errors.New("来源与本机受保护记录的编号冲突")
		}
		switch h, ok := originals[k]; {
		case !ok:
			current.Add++
		case h == r.Hash:
			current.Same++
		default:
			current.Replace++
		}
		delete(originals, k)
		records = append(records, r)
	}
	removed := map[string]int{}
	for _, r := range local {
		k := restoreKey{r.EntityType, r.EntityID}
		if _, ok := originals[k]; !ok {
			continue
		}
		// 记忆有自己的擦除和禁止规则，普通归档也不替换私密集合，交给原有写入路径原地保留。
		if r.EntityType == "tutor_memory" || !private && protected[k] {
			row(r.EntityType).Keep++
			continue
		}
		if retain {
			row(r.EntityType).Keep++
			records = append(records, r)
			continue
		}
		removed[restoreGroup(r.EntityType)]++
		row(r.EntityType)
	}
	// 使用稳定顺序，用户复核同一份来源时不因映射遍历次序不同而误判发生变化。
	sort.Slice(detail.Rows, func(i, j int) bool { return detail.Rows[i].Label < detail.Rows[j].Label })
	for _, group := range detail.Rows {
		if n := removed[group.Label]; n > 0 {
			detail.Notices = append(detail.Notices, fmt.Sprintf("%s中有 %d 条仅本机存在的记录会移除。", group.Label, n))
		}
	}
	if !private {
		detail.Notices = append(detail.Notices, "来源未覆盖面试，保留本机面试、派生卡片和私密内容。")
	}
	detail.Notices = append(detail.Notices, "恢复将取消未完成的拆解和报告任务，清除临时许可。长期记忆保留删除和禁止规则，使用前需重新授权。")
	if retain {
		if _, err = validateSnapshot(records); err != nil {
			return detail, nil, err
		}
	}
	return detail, records, nil
}

// PreviewRestoreV1 接收宿主请求、归档记录、本机保护记录与凭据开关，返回脱敏协议或取消、存储错误。
// 学习没有可迁移凭据。任何来源不完整、孤立引用或版本冲突均阻断签发确认，避免向页面回传原始错误。
func (a *PracticeAdapter) PreviewRestoreV1(ctx context.Context, source, local []syncer.ChangeRecord, _ bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, prior, err := a.PendingRestoreV1(ctx)
	if err != nil {
		return nil, err
	}
	guard := a.restoreRequest(ctx)
	private, err := validateSnapshot(source)
	var detail restoreDetails
	if err == nil {
		_, err = validateSnapshot(local)
	}
	if err == nil {
		detail, _, err = restorePlan(source, local, private, prior != "" || guard != nil && guard.local)
	}
	if err != nil {
		detail = restoreDetails{Rows: []*restoreRow{{Label: "学习归档", Skip: len(source)}}, Blockers: []string{"归档不完整、版本不兼容或与保留记录冲突，请升级客户端或更换恢复时间点。"}}
	}
	var pending int
	// 预览只读，不持有跨用户交互的锁。真正写入时在同一事务重新检查队列和保护记录。
	if err = a.st.db().QueryRow("SELECT count(*) FROM practice_pending").Scan(&pending); err != nil {
		return nil, err
	}
	if pending > 0 {
		detail.Blockers = append(detail.Blockers, "本机尚有学习修改等待登记，请完成登记后重新核对。")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(detail)
}
