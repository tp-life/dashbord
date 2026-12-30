// 路线包以单条路线为确认与撤销单位。批量提交共用事务，独立目标的后续学习不会阻止其他条目的安全撤销。
package domain

import (
	"encoding/hex"

	"fmt"
	"reflect"
	"slices"
	"strings"
)

// RouteReceipt 保存模板摘要和追加时的版本。公开文件、原始编号、导出许可与预览均只存在于当前请求。
type RouteReceipt struct {
	Key  string `json:"key"`
	Base string `json:"base,omitempty"`
}

// RouteChoice 允许跳过、独立创建或追加。版本只能来自预检中的目标，追加不替换原有步骤、预算与验收。
type RouteChoice struct {
	Key     string `json:"key"`
	Mode    string `json:"mode"`
	Title   string `json:"title,omitempty"`
	Target  string `json:"target,omitempty"`
	Version string `json:"version,omitempty"`
}

// RouteTarget 按永久编号和版本锁定目标，重名时由用户选择，不根据名称自动建立关联。
type RouteTarget struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Title   string `json:"title"`
	Subject string `json:"subject"`
	Count   int    `json:"count"`
}

// RouteMatch 的名称冲突和内容重复分开报告，已撤销的导入仍保留回执以阻止旧请求复活它。
type RouteMatch struct {
	Duplicate bool          `json:"duplicate"`
	SameName  bool          `json:"same_name"`
	Concepts  []string      `json:"concepts,omitempty"`
	Targets   []RouteTarget `json:"targets"`
}

// InspectRoutes 接收已经校验的公开路线和本库目标，返回与文件同序的候选。只比较可公开值和回执，无持久化或外部错误。
func InspectRoutes(items []PublicRoute, goals []Projection) []RouteMatch {
	keys, titles, concepts := map[string]bool{}, map[string]int{}, map[string]bool{}
	used := map[[2]string]bool{}
	for _, g := range goals {
		key := PublicRouteOf(g.Goal).Key
		keys[key] = true
		used[[2]string{g.ID, key}] = true
		titles[strings.TrimSpace(g.Goal.Title)]++
		for _, r := range g.History {
			if r.RouteImport != nil {
				keys[r.RouteImport.Key] = true
				used[[2]string{g.ID, r.RouteImport.Key}] = true
			}
		}
		for _, n := range g.Goal.Nodes {
			concepts[n.Concept] = true
		}
	}
	for _, item := range items {
		titles[strings.TrimSpace(item.Title)]++
	}
	out := make([]RouteMatch, len(items))
	for i, item := range items {
		m := RouteMatch{Duplicate: keys[item.Key], SameName: titles[strings.TrimSpace(item.Title)] > 1, Targets: []RouteTarget{}}
		for _, s := range item.Steps {
			if s.Concept != "" && concepts[s.Concept] && !slices.Contains(m.Concepts, s.Concept) {
				m.Concepts = append(m.Concepts, s.Concept)
			}
		}
		for _, g := range goals {
			if g.Goal.Status != "active" || len(g.Conflicts) > 0 || used[[2]string{g.ID, item.Key}] || len(g.Goal.Nodes)+len(item.Steps) > 200 || len(g.Goal.Stages)+len(item.Stages) > 200 || len(g.Goal.Chapters)+len(item.Chapters) > 200 {
				continue
			}
			m.Targets = append(m.Targets, RouteTarget{ID: g.ID, Title: g.Goal.Title, Subject: g.Goal.Subject, Version: routeHistoryDigest(g.History), Count: len(g.Goal.Nodes)})
		}
		out[i] = m
	}
	return out
}

// addRoute 接收原目标和独立模板，返回保留原目标所有字段的副本。克隆切片防止写入历史版本共享的底层数组，无外部错误。
func addRoute(g, addition Goal) Goal {
	g.Stages = append(slices.Clone(g.Stages), addition.Stages...)
	g.Chapters = append(slices.Clone(g.Chapters), addition.Chapters...)
	g.Nodes = append(slices.Clone(g.Nodes), addition.Nodes...)
	return g
}

// routeRevision 接收单项、选择和当前候选，返回待写修订、是否已处理或冲突错误。先查不可变操作号，再检查可变版本，允许断线后重发原请求。
func routeRevision(item PublicRoute, c RouteChoice, m RouteMatch, goals []Projection) (Revision, bool, error) {
	var r Revision
	r.RouteImport = &RouteReceipt{Key: item.Key}
	switch c.Mode {
	case "copy":
		name := strings.TrimSpace(c.Title)
		if !validRouteLabel(name, 120) || c.Target != "" || c.Version != "" {
			return r, false, ExchangeIssue("请为独立副本填写 1 至 120 字的标题")
		}
		r.ID = routeID("copy", item.Key, name)
		r.GoalID, r.Sequence = r.ID, 1
		r.After = item.build(r.ID)
		r.After.Title = name
		for _, g := range goals {
			if g.ID == r.ID {
				if reflect.DeepEqual(g.History[0], r) {
					return r, true, nil
				}
				return r, false, ExchangeIssue("副本编号已占用，请更换标题")
			}
		}
		for _, g := range goals {
			if strings.TrimSpace(g.Goal.Title) == name {
				return r, false, ExchangeIssue("已有同名目标，请修改副本标题或跳过")
			}
		}
	case "append":
		if c.Title != "" || c.Target == "" || c.Version == "" {
			return r, false, ExchangeIssue("请选择要追加的目标版本")
		}
		r.GoalID = c.Target
		r.RouteImport.Base = c.Version
		r.ID = routeID("append", item.Key, c.Target, c.Version)
		for _, g := range goals {
			if g.ID != c.Target {
				continue
			}
			for _, h := range g.History {
				if h.ID == r.ID && reflect.DeepEqual(h.RouteImport, r.RouteImport) {
					return h, true, nil
				}
			}
			for _, target := range m.Targets {
				if target.ID != c.Target || target.Version != c.Version {
					continue
				}
				// 版本决定操作号，目标和内容决定成员号。离线两端向不同基线追加同一模板也只能出现一套节点。
				r.Sequence = g.History[len(g.History)-1].Sequence + 1
				r.Before = &g.Goal
				r.After = addRoute(g.Goal, item.build(routeID("members", item.Key, g.ID)))
			}
		}
		if r.Before == nil {
			return r, false, ExchangeIssue("目标已变更、已有该路线或容量不足，请重新预检")
		}
	default:
		return r, false, ExchangeIssue("请选择跳过、新建副本或追加")
	}
	if err := r.After.Validate(); err != nil {
		return r, false, ExchangeIssue(err.Error())
	}
	return r, false, nil
}

// ImportRoutes 接收预检过的包、逐项选择和事务内目标，返回全部新增修订与重试数量。遇到同一目标多次写入或任意一项不合法即整包拒绝。
func (p RoutePack) ImportRoutes(choices []RouteChoice, goals []Projection) ([]Revision, int, error) {
	if len(choices) != len(p.Items) {
		return nil, 0, ExchangeIssue("请逐项核对所有路线")
	}
	matches := InspectRoutes(p.Items, goals)
	var rows []Revision
	targets, names := map[string]bool{}, map[string]bool{}
	repeated := 0
	for i, c := range choices {
		if c.Key != p.Items[i].Key {
			return nil, 0, ExchangeIssue("文件内容与预检不一致，请重新选择")
		}
		if c.Mode == "skip" {
			continue
		}
		r, replayed, err := routeRevision(p.Items[i], c, matches[i], goals)
		if err != nil {
			return nil, 0, ExchangeIssue(fmt.Sprintf("第 %d 条路线，%s", i+1, err))
		}
		if targets[r.GoalID] || c.Mode == "copy" && names[r.After.Title] {
			return nil, 0, ExchangeIssue("同批只能向每个目标追加一次，独立副本也须分别命名")
		}
		targets[r.GoalID] = true
		if c.Mode == "copy" {
			names[r.After.Title] = true
		}
		if replayed {
			repeated++
			continue
		}
		rows = append(rows, r)
	}
	if len(rows)+repeated == 0 {
		return nil, 0, ExchangeIssue("请至少选择一条需要导入的路线")
	}
	return rows, repeated, nil
}

// ValidateRouteReceipt 无参数，返回导入或撤销的形状错误。同步可能先收到子版本，不能要求父记录已抵达或据此发出本地写入。
func (r Revision) ValidateRouteReceipt() error {
	if r.RouteImport == nil && r.RouteUndo == "" {
		return nil
	}
	bad := ExchangeIssue("路线包保护点与修订不一致")
	if r.Resolves != "" || r.UndoBatch || r.MaterialKey != "" || len(r.MaterialBatch) != 0 {
		return bad
	}
	if r.RouteUndo != "" {
		if r.RouteImport != nil || r.Before == nil || len(r.RouteUndo) != 36 || r.ID != routeID("undo", r.GoalID, r.RouteUndo) {
			return bad
		}
		return nil
	}
	receipt := r.RouteImport
	if _, err := hex.DecodeString(receipt.Key); err != nil || len(receipt.Key) != 64 {
		return bad
	}
	if r.Before == nil {
		if receipt.Base != "" || r.ID != routeID("copy", receipt.Key, r.After.Title) || !reflect.DeepEqual(r.After, PublicRouteOf(r.After).build(r.ID)) {
			return bad
		}
		return nil
	}
	if _, err := hex.DecodeString(receipt.Base); err != nil || len(receipt.Base) != 64 || r.ID != routeID("append", receipt.Key, r.GoalID, receipt.Base) || len(r.After.Nodes) <= len(r.Before.Nodes) || len(r.After.Chapters) < len(r.Before.Chapters) || len(r.After.Stages) < len(r.Before.Stages) {
		return bad
	}
	// 同步不能借追加入口覆盖老节点，新增依赖也不能指向老步骤。独立重建新增部分后，完整前缀与后缀都须相等。
	tail := r.After
	tail.Stages = tail.Stages[len(r.Before.Stages):]
	tail.Chapters = tail.Chapters[len(r.Before.Chapters):]
	tail.Nodes = tail.Nodes[len(r.Before.Nodes):]
	restored := PublicRouteOf(tail).build(routeID("members", receipt.Key, r.GoalID))
	if restored.Validate() != nil || !reflect.DeepEqual(r.After, addRoute(*r.Before, restored)) {
		return bad
	}
	return nil
}

// routeHistoryDigest 接收按回放顺序排列的操作列表，返回稳定历史摘要。仅用于校验相邻撤销的事实，不包含本机时间或学习文件。
func routeHistoryDigest(rows []Revision) string {
	ids := []string{RoutePackVersion, "history"}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return stableKey(ids...)
}
