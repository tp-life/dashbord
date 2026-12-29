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
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Minutes   int      `json:"minutes"`
	Requires  []string `json:"requires"`
	Concept   string   `json:"concept"`
	ConceptID string   `json:"concept_id,omitempty"`
	Source    string   `json:"source"`
}

// Goal 保存目标承诺。自评只指示学习起点，手动勾选的验收条件不能转化为掌握证据。
type Goal struct {
	Title      string   `json:"title"`
	Subject    string   `json:"subject"`
	Minutes    int      `json:"minutes"`
	Deadline   string   `json:"deadline"`
	Assessment string   `json:"assessment"`
	Criteria   string   `json:"criteria"`
	Accepted   []string `json:"accepted"`
	Status     string   `json:"status"`
	Template   string   `json:"template"`
	Nodes      []Node   `json:"nodes"`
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
	return validateRoute(g.Nodes)
}

// validateRoute 接收 nodes（按显示顺序排列的节点），返回首个结构错误或完整循环路径。
// 先索引全部标识再遍历，允许前置条件排在当前节点之后；限制规模也限制递归深度。
func validateRoute(nodes []Node) error {
	if len(nodes) < 1 || len(nodes) > 200 {
		return errors.New("请安排 1 至 200 个路线节点")
	}
	index := map[string]Node{}
	for _, n := range nodes {
		if n.ID == "" || index[n.ID].ID != "" || strings.TrimSpace(n.Title) == "" || n.Minutes < 1 || n.Minutes > 1440 {
			return errors.New("节点标识必须唯一，标题不能为空，时长须在 1 到 1440 分钟之间")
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
	ID       string `json:"id"`
	GoalID   string `json:"goal_id"`
	Sequence int64  `json:"sequence"`
	Before   *Goal  `json:"before,omitempty"`
	After    Goal   `json:"after"`
}

// Projection 只用于展示和乐观并发检查。待决修订保留在历史中，不能直接取代有效路线。
type Projection struct {
	ID        string     `json:"id"`
	Goal      Goal       `json:"goal"`
	Version   string     `json:"version"`
	Conflicts []string   `json:"conflicts"`
	History   []Revision `json:"history"`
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

// mergeRoute 接收当前路线、修订前后节点切片及冲突标记，返回合并后的路线。它不修改历史切片。
// 顺序、增删与内容分别比较。并发更改不同节点可以共存，删除与编辑同一节点时保留分支供人处理。
func mergeRoute(current, before, after []Node, conflict *bool) []Node {
	// split 接收按展示顺序排列的节点，返回顺序和按永久标识建立的索引。调用方已经校验唯一性。
	split := func(route []Node) ([]string, map[string]Node) {
		ids := make([]string, 0, len(route))
		nodes := make(map[string]Node, len(route))
		for _, n := range route {
			ids = append(ids, n.ID)
			nodes[n.ID] = n
		}
		return ids, nodes
	}
	order, local := split(current)
	oldOrder, old := split(before)
	nextOrder, next := split(after)
	mergeValue(&order, oldOrder, nextOrder, conflict)
	for id, b := range old {
		c, kept := local[id]
		v, edited := next[id]
		if !edited && kept && !reflect.DeepEqual(b, c) || !kept && edited && !reflect.DeepEqual(b, v) {
			*conflict = true
		}
	}
	result := make([]Node, 0, len(order))
	for _, id := range order {
		c, kept := local[id]
		b, existing := old[id]
		v, edited := next[id]
		if !kept {
			c = v
		} else if !existing && edited && !reflect.DeepEqual(c, v) {
			*conflict = true
		} else if existing && edited {
			mergeValue(&c.Title, b.Title, v.Title, conflict)
			mergeValue(&c.Minutes, b.Minutes, v.Minutes, conflict)
			mergeValue(&c.Requires, b.Requires, v.Requires, conflict)
			// 标识和本地名称是同一引用，不能分别裁决后把名称配给另一个知识点。
			ref := [2]string{c.ConceptID, c.Concept}
			mergeValue(&ref, [2]string{b.ConceptID, b.Concept}, [2]string{v.ConceptID, v.Concept}, conflict)
			c.ConceptID, c.Concept = ref[0], ref[1]
			mergeValue(&c.Source, b.Source, v.Source, conflict)
		}
		result = append(result, c)
	}
	return result
}

// Replay 接收按逻辑序号、操作号排序的同一目标修订，返回当前投影。首版迟到时返回空投影，等待下一轮合并。
// 仅应用相对原稿真的修改过的字段；同字段争用或依赖成环时保留整份分支供用户比较。
func Replay(history []Revision) Projection {
	if len(history) == 0 || history[0].Before != nil {
		return Projection{}
	}
	p := Projection{ID: history[0].GoalID, Goal: history[0].After, History: history, Conflicts: []string{}}
	for _, r := range history[1:] {
		if r.Before == nil {
			continue
		}
		next := p.Goal
		b, v := *r.Before, r.After
		conflict := false
		mergeValue(&next.Title, b.Title, v.Title, &conflict)
		mergeValue(&next.Subject, b.Subject, v.Subject, &conflict)
		mergeValue(&next.Minutes, b.Minutes, v.Minutes, &conflict)
		mergeValue(&next.Deadline, b.Deadline, v.Deadline, &conflict)
		mergeValue(&next.Assessment, b.Assessment, v.Assessment, &conflict)
		mergeValue(&next.Criteria, b.Criteria, v.Criteria, &conflict)
		mergeValue(&next.Accepted, b.Accepted, v.Accepted, &conflict)
		mergeValue(&next.Status, b.Status, v.Status, &conflict)
		next.Nodes = mergeRoute(next.Nodes, b.Nodes, v.Nodes, &conflict)
		if conflict || next.Validate() != nil {
			p.Conflicts = append(p.Conflicts, r.ID)
			continue
		}
		p.Goal = next
	}
	return p
}
