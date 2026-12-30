// 任务是独立聚合。父级是可撤销的弱引用，检查项是只在本任务内有意义的带版本子项。
package board

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"dashbord/modules/projects/domain/issue"
	"dashbord/modules/projects/domain/tasknumber"
)

// Work 记录计划信息。估算单位为点，零表示尚未估算。验收文字不由状态或提交推导。
type Work struct {
	// 甘特图以明确的预览命令更新范围，普通任务表单不修改跨项目顺延的结果。
	PlanSpan *Span `json:"plan_span,omitempty"`
	// 议题身份与上次共同版本只由在线核验写入。标签是独立的可编辑用户字段，未确认前不写回平台。
	Issue       *issue.Binding `json:"issue,omitempty"`
	IssueLabels []string       `json:"issue_labels,omitempty"`
	// 旧号只由仓储处理编号碰撞时追加，表单不能借此抢占其他任务的编号。
	PreviousNumbers tasknumber.History `json:"previous_numbers,omitempty"`
	// 已采纳的提交不能随重开撤销。独立研发关联使用自己的版本，仓库扫描和未确认建议均不写入。
	Deliveries  Deliveries  `json:"deliveries,omitempty"`
	Development Development `json:"development,omitempty"`
	// 转入时由受信能力写入，旧端编辑和原待办删除均不得清空来源。
	SourceTodo  string  `json:"source_todo,omitempty"`
	Timing      *Timing `json:"timing,omitempty"`
	IterationID string  `json:"iteration_id,omitempty"`
	Constraints
	ParentID   string    `json:"parent_task_id,omitempty"`
	Estimate   int       `json:"estimate,omitempty"`
	Acceptance string    `json:"acceptance,omitempty"`
	Checks     Checklist `json:"checklist,omitempty"`
}

// Check 的位置相同时按稳定标识排序。删除只保留版本，避免旧设备重放复活已移除的正文。
type Check struct {
	Text     string `json:"text,omitempty"`
	Done     bool   `json:"done,omitempty"`
	Position int    `json:"position,omitempty"`
	Revision uint32 `json:"revision"`
	Deleted  bool   `json:"deleted,omitempty"`
}

// Checklist 的键由创建端一次生成。修改文字、排序和勾选都不能改变身份。
type Checklist map[string]Check

// Empty 无参数，返回是否可沿用旧任务的空载荷，无错误。已有移除历史仍需同步。
func (w Work) Empty() bool {
	return w.PlanSpan == nil && w.Issue == nil && len(w.IssueLabels) == 0 && len(w.PreviousNumbers) == 0 && len(w.Deliveries) == 0 && len(w.Development) == 0 && w.SourceTodo == "" && w.Timing == nil && w.IterationID == "" && !w.Blocked && !w.Waiting && len(w.Requires) == 0 && len(w.History) == 0 && w.ParentID == "" && w.Estimate == 0 && w.Acceptance == "" && len(w.Checks) == 0
}

// Validate 接收 id（所属任务标识），返回文本、版本、估算或自引用错误。父级归属在完整快照中另行验证。
func (w Work) Validate(id string) error {
	if err := w.PlanSpan.Validate(); err != nil {
		return err
	}
	if err := w.Issue.Validate(id); err != nil {
		return err
	}
	if err := issue.ValidateLabels(w.IssueLabels); err != nil {
		return err
	}
	if err := w.PreviousNumbers.Validate(); err != nil {
		return err
	}
	if err := w.Deliveries.Validate(); err != nil {
		return err
	}
	if err := validateDevelopment(w.Development); err != nil {
		return err
	}
	if err := w.Timing.Validate(); err != nil {
		return err
	}
	if len(w.SourceTodo) > 256 || strings.TrimSpace(w.SourceTodo) != w.SourceTodo {
		return errors.New("待办来源标识无效")
	}
	if len(w.IterationID) > 256 || strings.TrimSpace(w.IterationID) != w.IterationID {
		return errors.New("迭代标识无效")
	}
	if err := w.Constraints.Validate(id); err != nil {
		return err
	}
	if w.ParentID != "" && (w.ParentID == id || strings.TrimSpace(w.ParentID) != w.ParentID || len(w.ParentID) > 256) {
		return errors.New("父任务标识无效或指向自身")
	}
	if w.Estimate < 0 || w.Estimate > 1000000 || utf8.RuneCountInString(w.Acceptance) > 20000 {
		return errors.New("请核对估算点数与验收结果长度")
	}
	for key, item := range w.Checks {
		if key == "" || strings.TrimSpace(key) != key || len(key) > 128 || item.Revision == 0 {
			return errors.New("检查项标识或版本无效")
		}
		if item.Deleted {
			if item.Text != "" || item.Done || item.Position != 0 {
				return errors.New("已删除检查项不能带有正文")
			}
			continue
		}
		if strings.TrimSpace(item.Text) == "" || utf8.RuneCountInString(item.Text) > 500 || item.Position < 0 || item.Position > 2147483647 {
			return errors.New("请核对检查项顺序并填写不超过 500 字的内容")
		}
	}
	return nil
}

// CheckParent 接收 parent（拟设父标识）、self（自身标识）、available（同项目可见）、nested（目标已有父级）及 hasChildren（自己已有子项）。
// 返回非法层级错误。解除父级始终可行，允许修复离线合入后产生的失效引用。
func CheckParent(parent, self string, available, nested, hasChildren bool) error {
	if parent == "" {
		return nil
	}
	if parent == self || !available {
		return errors.New("只能选择同一项目内的其他可见任务作为父任务")
	}
	if nested || hasChildren {
		return errors.New("只支持一级子任务，请先解除原父子关系")
	}
	return nil
}

// Edit 接收 previous（当前记录）、id（任务标识），返回按表单变更过的完整版本或校验错误。
// 表单仅声明可见内容，不能伪造时钟。缺少的旧项转成移除记录，已删除的标识不接受表单复用。
func (w Work) Edit(previous Work, id string) (Work, error) {
	// 只从持久化版本继承依赖和人工例外，关系编辑通过独立命令接收。
	timing, err := w.Timing.Edit(previous.Timing)
	if err != nil {
		return Work{}, err
	}
	w.Timing = timing
	w.SourceTodo = previous.SourceTodo
	w.PlanSpan = previous.PlanSpan
	w.Issue = previous.Issue
	if w.IssueLabels == nil || w.Issue == nil {
		w.IssueLabels = previous.IssueLabels
	} else {
		w.IssueLabels = issue.Labels(w.IssueLabels)
	}
	w.PreviousNumbers = previous.PreviousNumbers
	w.Deliveries = previous.Deliveries
	w.Development = previous.Development
	w.IterationID = previous.IterationID
	w.Constraints = previous.Constraints
	next := make(Checklist, len(w.Checks))
	for key, item := range w.Checks {
		if item.Deleted {
			continue
		}
		prior := previous.Checks[key]
		if prior.Deleted {
			return Work{}, errors.New("检查项已删除，请重新添加")
		}
		item.Text = strings.TrimSpace(item.Text)
		item.Revision = prior.Revision
		if item != prior || item.Revision == 0 {
			item.Revision++
		}
		next[key] = item
	}
	for key, prior := range previous.Checks {
		if _, ok := next[key]; ok {
			continue
		}
		if !prior.Deleted {
			prior = Check{Deleted: true, Revision: prior.Revision + 1}
		}
		next[key] = prior
	}
	w.Checks = next
	// 版本溢出后为零，统一由校验拒绝，不允许回绕重用旧时钟。
	return w, w.Validate(id)
}

// Same 接收 other（另一份表单或已保存工作明细），返回可编辑意图是否相同，不比较版本，无异常。
// 仅用于同操作回执核对，不能据此省略同步记录中的移除标记。
func (w Work) Same(other Work) bool {
	if !slices.Equal(w.IssueLabels, other.IssueLabels) || !w.Development.SameSelection(other.Development) || w.SourceTodo != other.SourceTodo || !w.Timing.Same(other.Timing) || w.IterationID != other.IterationID || !w.Constraints.Same(other.Constraints) || w.ParentID != other.ParentID || w.Estimate != other.Estimate || w.Acceptance != other.Acceptance {
		return false
	}
	for _, pair := range [][2]Checklist{{w.Checks, other.Checks}, {other.Checks, w.Checks}} {
		for id, item := range pair[0] {
			if item.Deleted {
				continue
			}
			prior, ok := pair[1][id]
			item.Revision = prior.Revision
			if !ok || item != prior {
				return false
			}
		}
	}
	return true
}

// Merge 接收 remote（另一设备的完整检查项集合），返回本机与远端两份候选及是否存在同版本竞争，无异常。
// 两份候选包含全部独立修改。同项在相同版本改成不同内容时保留两版，交由用户决定，避免选择正文时抹去新项。
func (checks Checklist) Merge(remote Checklist) (Checklist, Checklist, bool) {
	left := make(Checklist, len(checks)+len(remote))
	maps.Copy(left, checks)
	for id, item := range remote {
		if item.Revision > left[id].Revision {
			left[id] = item
		}
	}
	right := maps.Clone(left)
	conflict := false
	for id, item := range remote {
		if own := left[id]; own.Revision == item.Revision && own != item {
			conflict = true
			right[id] = item
		}
	}
	return left, right, conflict
}

// Reapply 接收 desired（用户明确选择的版本），返回保持本机时钟单调的新版本或溢出错误。
// 局部恢复允许恢复曾删除的检查项。未包含的新项必须显式移除，否则下一轮合并会重新出现。
func (checks Checklist) Reapply(desired Checklist) (Checklist, error) {
	out, _, _ := checks.Merge(desired)
	for id, current := range out {
		next, ok := desired[id]
		if !ok {
			next = Check{Deleted: true}
		}
		next.Revision = current.Revision
		if next != current {
			next.Revision++
			if next.Revision == 0 {
				return nil, errors.New("检查项版本已耗尽")
			}
		}
		out[id] = next
	}
	return out, nil
}

// ErrUnfinished 表示需要在详情核对当前清单，不能作为服务器故障自动重发。
var ErrUnfinished = errors.New("存在未确认的未完事项")

// Pending 表示本次例外确认涉及的一个未完事项。子任务携带编辑版本，检查项携带用户看到的草稿文本。
type Pending struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Text    string `json:"text"`
	Version string `json:"version,omitempty"`
}

// Confirm 接收 children（当前未完成子任务）、confirmed（用户确认过的清单），返回缺少授权或清单变化错误。
// 两边按值逐项比较，不依赖显示顺序。例外只允许完成当前任务，不会更改任何子任务或检查项。
func (checks Checklist) Confirm(children, confirmed []Pending) error {
	pending := slices.Clone(children)
	for id, item := range checks {
		if !item.Deleted && !item.Done {
			pending = append(pending, Pending{Kind: "check", ID: id, Text: item.Text})
		}
	}
	// 即使最后一项已被另一个窗口回收或改派，旧清单也不能继续代表用户看到的范围。
	// 没有未完事项且未提交例外时，快捷完成仍可直接通过。
	if len(pending) == 0 && len(confirmed) == 0 {
		return nil
	}
	seen := make(map[Pending]bool, len(confirmed))
	for _, item := range confirmed {
		seen[item] = true
	}
	for _, item := range pending {
		if !seen[item] {
			return fmt.Errorf("%w，请打开任务详情核对并确认例外：%s", ErrUnfinished, item.Text)
		}
	}
	if len(confirmed) != len(pending) {
		return fmt.Errorf("%w，清单已变化，请重新核对", ErrUnfinished)
	}
	return nil
}

// Decide 接收 left、right（发生争议时的两个候选清单），返回为争议项推进版本的选择，版本耗尽时返回错误。
// 即使用户选择保留当前项，也要让决议高于两个同版本候选。之后另行编辑过的项由合入时的较高版本保护。
func (checks Checklist) Decide(left, right Checklist) (Checklist, error) {
	next := maps.Clone(checks)
	for id, item := range checks {
		a, b := left[id], right[id]
		if a == b || a.Revision != b.Revision || item.Revision != a.Revision {
			continue
		}
		item.Revision++
		if item.Revision == 0 {
			return nil, errors.New("检查项版本已耗尽")
		}
		next[id] = item
	}
	return next, nil
}
