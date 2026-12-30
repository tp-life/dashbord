// 学习导航聚合。用户可独立调整入口位置、分组顺序与展开状态。功能可用性始终由宿主决定，导航偏好不能授予访问权限。
package domain

import (
	"errors"
	"slices"
	"strings"
)

// 导航只持有学习定义的稳定入口号。源码入口是宿主插槽的导航标识，不读取提供方目录、权限或仓库数据。
var navigationGroups = map[string][]string{
	"workspace":    {"today", "goals", "calendar"},
	"knowledge":    {"knowledge", "materials", "cards", "library", "mastery"},
	"training":     {"review", "mistakes", "training", "exam", "problems", "lists"},
	"specialty":    {"lab", "architecture", "interview", "english", "workshop", "subjects", "research", "repos", "recommended"},
	"intelligence": {"tutor", "diagnosis", "memories"},
	"management":   {"stats", "growth", "reports", "share", "settings"},
}

// 学习内部首页的附加区块与工作台首页各自保存。今日主操作、休假提示和故障恢复入口固定显示，不能被偏好隐藏。
var todayBlocks = []string{"advice", "progress", "week", "pending", "problems", "reading"}

// NavigationEdit 只表示用户修改的一项偏好，Base 为编辑时看到的该项修订号，空串表示初始状态。
type NavigationEdit struct {
	Base  string `json:"base"`
	Value string `json:"value"`
}

// NavigationCommand 使用稳定操作号，页面重试时不重新生成。批量修改要么全部生效，要么全部保留在编辑器。
type NavigationCommand struct {
	ID      string                    `json:"id"`
	Changes map[string]NavigationEdit `json:"changes"`
}

// NavigationField 是某个字段在修订中的值对象，逻辑序号仅在该字段内递增，避免无关的频繁折叠提高排序的优先级。
type NavigationField struct {
	Step  int64  `json:"step"`
	Value string `json:"value"`
}

// NavigationRevision 是按操作号追加的实体。恢复默认写入空值，确保离线旧操作不会复活已清除的偏好。
type NavigationRevision struct {
	ID     string                     `json:"id"`
	Fields map[string]NavigationField `json:"fields"`
}

// NavigationState 持有当前有效值及其版本。序号仅供聚合计算，客户端用修订号核对是否仍可保存。
type NavigationState struct {
	Fields map[string]NavigationEdit `json:"fields"`
	steps  map[string]int64
}

// validNavigationValue 接收偏好键及候选字符串，返回能否保存。只接受稳定标识与有限的状态值，拒绝任意文案、搜索词和外部地址。
func validNavigationValue(key, value string) bool {
	kind, name, ok := strings.Cut(key, ".")
	if !ok {
		return false
	}
	// 置顶区可以包含任意已登记入口。未开启的功能不在界面显示，但它的排序不应因另一台设备缺少该功能而丢失。
	// 内部判断接收入口号，返回是否属于任一学习分组。只匹配完整标识，无外部错误。
	known := func(id string) bool {
		for _, items := range navigationGroups {
			if slices.Contains(items, id) {
				return true
			}
		}
		return false
	}
	if kind == "entry" {
		return known(name) && (value == "" || value == "pinned" || value == "hidden")
	}
	// 区块显隐按项合并。排序单独保存，允许旧版本只列出部分区块，新项由界面按默认次序补齐。
	if kind == "today" && name != "order" {
		return slices.Contains(todayBlocks, name) && (value == "" || value == "hidden")
	}
	group, exists := navigationGroups[name]
	if key == "today.order" {
		kind, group, exists = "order", todayBlocks, true
	}
	if name != "pinned" && !exists {
		return false
	}
	switch kind {
	case "fold":
		return value == "" || value == "open" || value == "closed"
	case "order":
		if value == "" {
			return true
		}
		seen := map[string]bool{}
		for _, id := range strings.Split(value, ",") {
			if seen[id] || name == "pinned" && !known(id) || name != "pinned" && !slices.Contains(group, id) {
				return false
			}
			seen[id] = true
		}
		return true
	}
	return false
}

// Validate 无参数，返回导航修订的格式或内容错误。数据库、同步和快照均复用同一验证，不能通过恢复写入未知动作。
func (r NavigationRevision) Validate() error {
	if r.ID == "" || len(r.Fields) == 0 || len(r.Fields) > 64 {
		return errors.New("导航修订缺少编号或有效修改")
	}
	for key, field := range r.Fields {
		if field.Step < 1 || field.Step > 1<<53-1 || !validNavigationValue(key, field.Value) {
			return errors.New("学习导航的入口、顺序或版本无效，请核对客户端版本")
		}
	}
	return nil
}

// ReplayNavigation 接收无序的历史修订，返回逐字段合并的投影，非法记录返回错误。相同层级的离线修改按修订号稳定决胜，不依赖设备时间和接收顺序。
func ReplayNavigation(history []NavigationRevision) (NavigationState, error) {
	state := NavigationState{Fields: map[string]NavigationEdit{}, steps: map[string]int64{}}
	for _, r := range history {
		if err := r.Validate(); err != nil {
			return NavigationState{}, err
		}
		for key, field := range r.Fields {
			if field.Step > state.steps[key] || field.Step == state.steps[key] && r.ID > state.Fields[key].Base {
				state.steps[key] = field.Step
				state.Fields[key] = NavigationEdit{Base: r.ID, Value: field.Value}
			}
		}
	}
	return state, nil
}

// Next 接收请求 cmd，根据当前投影构造待追加的修订。只核对实际改动的字段，过期页面不能静默覆盖另一端刚修改的同一项。
func (s NavigationState) Next(cmd NavigationCommand) (NavigationRevision, error) {
	r := NavigationRevision{ID: cmd.ID, Fields: map[string]NavigationField{}}
	for key, edit := range cmd.Changes {
		if s.Fields[key].Base != edit.Base {
			return NavigationRevision{}, errors.New("相同的导航项已在别处修改，请重新读取后核对")
		}
		r.Fields[key] = NavigationField{Value: edit.Value, Step: s.steps[key] + 1}
	}
	return r, r.Validate()
}

// Matches 接收同号请求，返回其写入内容是否与原操作一致，不比较已经前进的页面基线。无外部依赖或副作用。
func (r NavigationRevision) Matches(cmd NavigationCommand) bool {
	if cmd.ID != r.ID || len(cmd.Changes) != len(r.Fields) {
		return false
	}
	for key, edit := range cmd.Changes {
		if field, ok := r.Fields[key]; !ok || field.Value != edit.Value {
			return false
		}
	}
	return true
}

// SuggestSpecialty 接收学习目标投影，返回是否默认展开专项分组。只采用明确的模板、学科或刷题关联，不把名称相似的目标猜成技术训练。
func SuggestSpecialty(goals []Projection) bool {
	for _, p := range goals {
		if p.Goal.Status != "active" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(p.Goal.Subject)) {
		case "go", "golang", "编程", "算法", "源码阅读", "技术面试", "模拟面试":
			return true
		}
		if p.Goal.Template == "go" {
			return true
		}
		for _, node := range p.Goal.Nodes {
			if node.Record != nil && node.Record.Kind == "attempt" {
				return true
			}
		}
	}
	return false
}
