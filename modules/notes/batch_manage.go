// 笔记批量管理的领域规则。每篇笔记仍独立同步，批次仅描述本次确认的范围和意图。
package notes

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// NoteBatch 指定操作与确认时的页面版本。移动和回收包含全部活动后代，空字符串表示顶层。
type NoteBatch struct {
	Action   string               `json:"action"`
	Versions map[string]time.Time `json:"versions"`
	Tags     []string             `json:"tags,omitempty"`
	ParentID *string              `json:"parent_id,omitempty"`
}

// NoteBatchResult 仅统计实际修改的页面。回收批次可整体恢复，投递失败时另行提示本机已保存。
type NoteBatchResult struct {
	Changed      int    `json:"changed"`
	BatchID      string `json:"batch_id,omitempty"`
	SyncFailures int    `json:"sync_failures,omitempty"`
}

var errBatchStale = errors.New("笔记或子页面已变化，请刷新后重新选择")

// validate 校验 b（NoteBatch，用户意图），返回规范化标签（[]string）与错误。
// 空选、缺少目标、未知操作和可能被截断的标签均拒绝，避免误移动到顶层或静默丢标签。
func (b NoteBatch) validate() ([]string, error) {
	if len(b.Versions) == 0 {
		return nil, errors.New("请先选择笔记")
	}
	switch b.Action {
	case "pin", "unpin", "trash":
	case "move":
		if b.ParentID == nil {
			return nil, errors.New("请指定移动目标")
		}
		if _, ok := b.Versions[*b.ParentID]; ok {
			return nil, errors.New("不能移动到自己或子页面下")
		}
	case "add_tags", "remove_tags":
		if len(b.Tags) == 0 || len(b.Tags) > maxNoteTags {
			return nil, errors.New("请填写 1 到 20 个标签")
		}
		for _, raw := range b.Tags {
			if len([]rune(strings.TrimSpace(raw))) > 40 || len(NormalizeNoteTags([]string{raw})) == 0 {
				return nil, errors.New("标签不能为空或超过 40 个字符")
			}
		}
		return NormalizeNoteTags(b.Tags), nil
	default:
		return nil, errors.New("不支持的笔记批量操作")
	}
	return nil, nil
}

// batchTags 将 tags（[]string，已规范化标签）按 add（bool，是否添加）应用于已有标签 old（[]string）。
// 返回新集合与错误。忽略大小写，超限时整批拒绝，避免排序截断挤掉原标签。
func batchTags(old, tags []string, add bool) ([]string, error) {
	next := slices.Clone(old)
	for _, tag := range tags {
		found := -1
		for i, t := range next {
			if strings.EqualFold(t, tag) {
				found = i
				break
			}
		}
		if add && found < 0 {
			next = append(next, tag)
		}
		if !add && found >= 0 {
			next = slices.Delete(next, found, found+1)
		}
	}
	if len(next) > maxNoteTags {
		return nil, errors.New("添加后有笔记超过 20 个标签，请减少标签或调整选择")
	}
	slices.Sort(next)
	return next, nil
}

// batchPath 沿 id（string，起始页面）检查 pages（map[string]Note，事务中的祖先投影）。
// 返回路径深度、有效 AI 排除状态及错误。遇到缺失、锁定、过深或成环的路径时拒绝整批处理。
func batchPath(pages map[string]Note, id string) (depth int, excluded bool, err error) {
	for id != "" {
		n, ok := pages[id]
		if !ok {
			return 0, false, errBatchStale
		}
		if n.Locked {
			return 0, false, errors.New("批量管理不处理加密笔记或加密目录，请单独处理")
		}
		depth++
		if depth > 65 {
			return 0, false, errors.New("页面层级过深或存在循环")
		}
		excluded = excluded || n.AIExclude
		id = n.ParentID
	}
	return depth, excluded, nil
}

// plan 根据 pages（map[string]Note，含祖先和目标）、tags（[]string，规范化参数）生成变更。
// 返回需要写入的页面、是否需要清理整棵子树的摘要及错误。版本冲突或保护范围不安全时不产生任何写入。
func (b NoteBatch) plan(pages map[string]Note, tags []string) ([]Note, bool, error) {
	var targetDepth int
	var targetExcluded bool
	var err error
	if b.Action == "move" {
		targetDepth, targetExcluded, err = batchPath(pages, *b.ParentID)
		if err != nil {
			return nil, false, err
		}
	}
	var changes []Note
	for id, version := range b.Versions {
		n, ok := pages[id]
		if !ok || !n.UpdatedAt.Equal(version) {
			return nil, false, errBatchStale
		}
		_, excluded, err := batchPath(pages, id)
		if err != nil {
			return nil, false, err
		}
		switch b.Action {
		case "move":
			// 父子同时选中时只搬最上层。用最长相对路径限制移动后的深度，防止超出继承保护的检查范围。
			relative := 1
			for p := n.ParentID; p != ""; p = pages[p].ParentID {
				if _, included := b.Versions[p]; !included {
					break
				}
				relative++
			}
			if targetDepth+relative > 65 {
				return nil, false, errors.New("移动后的页面层级过深")
			}
			if relative > 1 || n.ParentID == *b.ParentID {
				continue
			}
			if excluded && !n.AIExclude && !targetExcluded {
				return nil, false, errors.New("移动会解除上级的 AI 隐藏保护，请单独处理")
			}
			n.ParentID = *b.ParentID
		case "pin", "unpin":
			if n.Pinned == (b.Action == "pin") {
				continue
			}
			n.Pinned = !n.Pinned
		case "add_tags", "remove_tags":
			next, err := batchTags(n.Tags, tags, b.Action == "add_tags")
			if err != nil {
				return nil, false, err
			}
			if slices.Equal(n.Tags, next) {
				continue
			}
			n.Tags = next
		case "trash":
			// 回收时间和批次号由仓储统一分配，保留原目录以便整批恢复。
		}
		changes = append(changes, n)
	}
	// 目录追加顺序按原先的手动顺序、创建时间和稳定标识确定，不依赖映射遍历顺序。
	slices.SortFunc(changes, compareBatchNotes)
	return changes, b.Action == "trash" || targetExcluded, nil
}

// compareBatchNotes 比较 a、b（Note，待处理页面），返回负数、零或正数表示先后关系，无异常。
func compareBatchNotes(a, b Note) int {
	if a.SortOrder < b.SortOrder {
		return -1
	}
	if a.SortOrder > b.SortOrder {
		return 1
	}
	if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
		return cmp
	}
	return strings.Compare(a.ID, b.ID)
}
