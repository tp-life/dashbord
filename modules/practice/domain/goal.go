// Package domain 定义学习目标、验收条件和路线图。仅使用值对象，时间、身份及版本由调用方提供。
package domain

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Node 以永久标识连接前置节点，顺序只决定显示。概念标识可在不同路线复用，不共享达标状态。
type Node struct {
	Record     *GoalRecord `json:"record,omitempty"`
	SkipReason string      `json:"skip_reason,omitempty"`
	Chapter    string      `json:"chapter,omitempty"`
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	Minutes    int         `json:"minutes"`
	Requires   []string    `json:"requires"`
	Concept    string      `json:"concept"`
	ConceptID  string      `json:"concept_id,omitempty"`
	Source     string      `json:"source"`
}

// Goal 保存目标承诺。自评只指示学习起点，手动勾选的验收条件不能转化为掌握证据。
type Goal struct {
	// 目标专属的专注偏好随本目标修订同步和备份。旧目标省略字段，日计划沿用原自由专注行为。
	FocusMode  string         `json:"focus_mode,omitempty"`
	Stages     []RouteStage   `json:"stages,omitempty"`
	Chapters   []RouteChapter `json:"chapters,omitempty"`
	Title      string         `json:"title"`
	Subject    string         `json:"subject"`
	Minutes    int            `json:"minutes"`
	Deadline   string         `json:"deadline"`
	Assessment string         `json:"assessment"`
	Criteria   string         `json:"criteria"`
	Accepted   []string       `json:"accepted"`
	Status     string         `json:"status"`
	Template   string         `json:"template"`
	Nodes      []Node         `json:"nodes"`
}

// Validate 校验接收者 Goal，无额外参数。成功返回 nil，非法预算、状态、验收或路线返回可展示的原因。
func (g Goal) Validate() error {
	if strings.TrimSpace(g.Title) == "" || strings.TrimSpace(g.Subject) == "" || strings.TrimSpace(g.Criteria) == "" {
		return errors.New("请填写目标、学科和验收条件")
	}
	if utf8.RuneCountInString(g.Title) > 120 || len(g.Criteria) > 8192 || g.Minutes < 1 || g.Minutes > 1440 {
		return errors.New("标题最多 120 字，每日时间须在 1 到 1440 分钟之间，验收条件不能超过 8 KB")
	}
	if g.Deadline != "" {
		if _, err := time.Parse("2006-01-02", g.Deadline); err != nil {
			return errors.New("截止日期无效")
		}
	}
	if g.FocusMode != "" && !validFocusMode(g.FocusMode) {
		return errors.New("请选择有效的专注偏好")
	}
	switch g.Assessment {
	case "", "beginner", "familiar", "experienced":
	default:
		return errors.New("请选择有效的起点或跳过自评")
	}
	switch g.Status {
	case "active", "paused", "archived", "completed", "trashed":
	default:
		return errors.New("目标状态无效")
	}
	criteria := map[string]bool{}
	for _, line := range strings.Split(g.Criteria, "\n") {
		if item := strings.TrimSpace(line); item != "" {
			criteria[item] = false
		}
	}
	for _, item := range g.Accepted {
		if _, ok := criteria[item]; !ok {
			return errors.New("验收条件已修改，请重新核对")
		}
		criteria[item] = true
	}
	if g.Status == "completed" {
		for _, ok := range criteria {
			if !ok {
				return errors.New("请逐项核对验收条件后再完成目标")
			}
		}
	}
	if err := g.validateOutline(); err != nil {
		return err
	}
	return validateRoute(g.Nodes)
}

// validateRoute 接收 nodes（按显示顺序排列的节点），返回首个结构错误或完整循环路径。
// 先索引全部标识再遍历，允许前置条件排在当前节点之后；限制规模也限制递归深度。
func validateRoute(nodes []Node) error {
	if len(nodes) < 1 || len(nodes) > 200 {
		return errors.New("请安排 1 至 200 个路线节点")
	}
	index := map[string]Node{}
	linked := map[GoalRecord]bool{}
	for _, n := range nodes {
		if n.ID == "" || index[n.ID].ID != "" || strings.TrimSpace(n.Title) == "" || n.Minutes < 1 || n.Minutes > 1440 {
			return errors.New("节点标识必须唯一，标题不能为空，时长须在 1 到 1440 分钟之间")
		}
		// 历史关联是复盘入口，同一份作答不能在同一目标内展开成多份独立记录。
		if ref := n.Record; ref != nil {
			if err := ref.Validate(); err != nil {
				return err
			}
			if linked[*ref] {
				return errors.New("同一条历史记录只能关联本目标的一个步骤")
			}
			linked[*ref] = true
		}
		// 跳过是可撤销的排课选择，不生成学习会话或掌握证据。空串表示重新纳入，空白说明不能冒充理由。
		if n.SkipReason != "" && (strings.TrimSpace(n.SkipReason) == "" || utf8.RuneCountInString(n.SkipReason) > 240) {
			return errors.New("请填写 1 至 240 字的跳过原因，恢复学习时请清空原因")
		}
		// 旧记录只有本地名称时保持独立，不按名称自动合并。共享标识必须同时带有可显示的本地称呼。
		if n.ConceptID != "" && (strings.TrimSpace(n.Concept) == "" || len(n.ConceptID) > 128 || strings.TrimSpace(n.ConceptID) != n.ConceptID) {
			return errors.New("复用知识点时需要有效的标识和名称")
		}
		index[n.ID] = n
	}
	done := map[string]bool{}
	var path []string
	var visit func(string) error
	// visit 接收节点标识（string），返回缺项或环路错误。仅当前路径上的重复才是环，共享前置节点合法。
	visit = func(id string) error {
		if done[id] {
			return nil
		}
		n, ok := index[id]
		if !ok {
			return errors.New("前置节点不存在，请移除失效的依赖")
		}
		if i := slices.Index(path, id); i >= 0 {
			var names []string
			for _, key := range path[i:] {
				names = append(names, index[key].Title)
			}
			return fmt.Errorf("路线存在循环依赖：%s", strings.Join(append(names, n.Title), " → "))
		}
		path = append(path, id)
		for _, parent := range n.Requires {
			if err := visit(parent); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		done[id] = true
		return nil
	}
	for _, n := range nodes {
		if err := visit(n.ID); err != nil {
			return err
		}
	}
	return nil
}

// Revision 描述一个不可变操作。首版的操作号等于目标标识，后续操作单独同步，原稿始终可找回。
type Revision struct {
	// 导入修订的前像就是该条路线的保护点。普通修订不带交换元数据，保持已同步版本的摘要不变。
	RouteImport *RouteReceipt `json:"route_import,omitempty"`
	RouteUndo   string        `json:"route_undo,omitempty"`
	// 首版保存选择摘要与关联回执号，撤销修订只记录动作。资料仍独占当前关联，旧目标省略这些字段以保持原摘要。
	MaterialBatch []string `json:"material_batch,omitempty"`
	UndoBatch     bool     `json:"undo_batch,omitempty"`
	MaterialKey   string   `json:"material_key,omitempty"`
	Resolves      string   `json:"resolves,omitempty"`
	ID            string   `json:"id"`
	GoalID        string   `json:"goal_id"`
	Sequence      int64    `json:"sequence"`
	Before        *Goal    `json:"before,omitempty"`
	After         Goal     `json:"after"`
}

// Projection 只用于展示和乐观并发检查。待决修订保留在历史中，不能直接取代有效路线。
type Projection struct {
	ConflictReasons map[string]string `json:"conflict_reasons,omitempty"`
	ID              string            `json:"id"`
	Goal            Goal              `json:"goal"`
	Version         string            `json:"version"`
	Conflicts       []string          `json:"conflicts"`
	History         []Revision        `json:"history"`
}

// mergeValue 接收当前字段 dst（*T）、基线 old、修订值 value 与冲突标记。无返回值，不改写已冲突的字段。
// 同一变更可以重复回放。泛型限制三份值类型相同，避免反射赋值在运行时失败。
func mergeValue[T any](dst *T, old, value T, conflict *bool) {
	if reflect.DeepEqual(old, value) {
		return
	}
	if !reflect.DeepEqual(*dst, old) && !reflect.DeepEqual(*dst, value) {
		*conflict = true
		return
	}
	*dst = value
}

// mergeNode 接收节点副本 c、基线 b、修订 v 和冲突标记，按字段更新副本，无返回值。移动章节不改变原有作答或学习进度。
func mergeNode(c *Node, b, v Node, conflict *bool) {
	// 类型与编号必须作为整体合并，不能将一端的卡片类型与另一端的题目编号拼成新引用。
	mergeValue(&c.Record, b.Record, v.Record, conflict)
	mergeValue(&c.SkipReason, b.SkipReason, v.SkipReason, conflict)
	mergeValue(&c.Chapter, b.Chapter, v.Chapter, conflict)
	mergeValue(&c.Title, b.Title, v.Title, conflict)
	mergeValue(&c.Minutes, b.Minutes, v.Minutes, conflict)
	mergeValue(&c.Requires, b.Requires, v.Requires, conflict)
	// 标识和本地名称是同一引用，不能分别裁决后把名称配给另一个知识点。
	ref := [2]string{c.ConceptID, c.Concept}
	mergeValue(&ref, [2]string{b.ConceptID, b.Concept}, [2]string{v.ConceptID, v.Concept}, conflict)
	c.ConceptID, c.Concept = ref[0], ref[1]
	mergeValue(&c.Source, b.Source, v.Source, conflict)
}

// combine 接收打开编辑器时的基线 b 和修改结果 v，返回在当前目标上应用独立改动的副本与冲突标记。
// 同步重放和离线草稿比较使用同一套字段、节点、目录合并规则。调用者在确认前还需校验完整目标。
func (g Goal) combine(b, v Goal) (Goal, bool) {
	next := g
	conflict := false
	mergeValue(&next.Title, b.Title, v.Title, &conflict)
	mergeValue(&next.Subject, b.Subject, v.Subject, &conflict)
	mergeValue(&next.Minutes, b.Minutes, v.Minutes, &conflict)
	mergeValue(&next.Deadline, b.Deadline, v.Deadline, &conflict)
	mergeValue(&next.FocusMode, b.FocusMode, v.FocusMode, &conflict)
	mergeValue(&next.Assessment, b.Assessment, v.Assessment, &conflict)
	mergeValue(&next.Criteria, b.Criteria, v.Criteria, &conflict)
	mergeValue(&next.Accepted, b.Accepted, v.Accepted, &conflict)
	mergeValue(&next.Status, b.Status, v.Status, &conflict)
	next.mergeOutline(b, v, &conflict)
	return next, conflict
}

// CompareDraft 接收当前目标、原始基线 base 和本机草稿 draft，返回可继续编辑的建议或需要人工选择的原因。
// 未确认的草稿没有修订身份，不可借比较恢复已回收的目标、切换目标状态或裁决并发分支。
func (g Goal) CompareDraft(base, draft Goal) (Goal, error) {
	if g.Status != "active" || draft.Status != base.Status || g.Template != base.Template || draft.Template != base.Template {
		return Goal{}, errors.New("目标状态或出处已变化，请先核对当前目标")
	}
	if err := base.Validate(); err != nil {
		return Goal{}, err
	}
	if err := draft.Validate(); err != nil {
		return Goal{}, err
	}
	next, conflict := g.combine(base, draft)
	if conflict {
		return Goal{}, errors.New("相同字段或目录顺序被同时修改，请逐项选择")
	}
	if err := next.Validate(); err != nil {
		return Goal{}, err
	}
	return next, nil
}

// Replay 接收按逻辑序号、操作号排序的同一目标修订，返回当前投影。首版迟到时返回空投影，等待下一轮合并。
// 仅应用相对原稿真的修改过的字段；同字段争用或依赖成环时保留整份分支供用户比较。
func Replay(history []Revision) Projection {
	if len(history) == 0 || history[0].Before != nil {
		return Projection{}
	}
	p := Projection{ID: history[0].GoalID, Goal: history[0].After, History: history, Conflicts: []string{}}
	// 撤销可能早于导入抵达。未能匹配同目标的有效导入时保留记录，等父项到达后再重算，避免先行删除步骤。
	imported := map[string]Revision{}
	if history[0].RouteImport != nil {
		imported[history[0].ID] = history[0]
	}
	for _, r := range history[1:] {
		if r.RouteUndo != "" && !imported[r.RouteUndo].MatchesRouteUndo(r) {
			continue
		}
		if r.Before == nil {
			continue
		}
		next, conflict := p.Goal.combine(*r.Before, r.After)
		if err := next.Validate(); conflict || err != nil {
			if p.ConflictReasons == nil {
				p.ConflictReasons = map[string]string{}
			}
			reason := "两端修改了相同字段或目录顺序，请比较后确认"
			if err != nil {
				reason = err.Error()
			}
			p.ConflictReasons[r.ID] = reason
			p.Conflicts = append(p.Conflicts, r.ID)
			continue
		}
		// 只有通过整条路线校验的显式裁决才能关闭指定分支。重放时迟到的其他分支始终独立保留。
		if r.Resolves != "" {
			if i := slices.Index(p.Conflicts, r.Resolves); i >= 0 {
				p.Conflicts = slices.Delete(p.Conflicts, i, i+1)
				delete(p.ConflictReasons, r.Resolves)
			}
		}
		if r.RouteImport != nil {
			imported[r.ID] = r
		}
		p.Goal = next
	}
	return p
}
