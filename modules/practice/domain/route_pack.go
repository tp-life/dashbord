// 路线交换的公开模型与目标聚合分离，只有显式列出的课程结构可以进入文件。
// 不共享学习者的实际目标编号、知识点身份、资料引用、专注偏好或任何历史成绩。
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

const RoutePackVersion = "practice.routes.v1"

// RoutePack 的校验值覆盖公开清单，检测传输损坏。该值不能证明发布者身份，导入前仍须本人核对文本。
type RoutePack struct {
	Format      string        `json:"format"`
	Items       []PublicRoute `json:"items"`
	Attachments []string      `json:"attachments"`
	Omitted     []string      `json:"omitted"`
	Checksum    string        `json:"checksum"`
}

// PublicRoute 使用内容摘要作为稳定引用。同样的公开路线即使来自不同数据库，也能识别为同一个模板。
type PublicRoute struct {
	Key      string         `json:"key"`
	Title    string         `json:"title"`
	Subject  string         `json:"subject"`
	Minutes  int            `json:"minutes"`
	Criteria string         `json:"criteria"`
	Stages   []RouteStage   `json:"stages"`
	Chapters []RouteChapter `json:"chapters"`
	Steps    []PublicStep   `json:"steps"`
}

// PublicStep 只允许引用本条路线内的阶段、章节、步骤和概念。不同概念即使同名也有独立位置。
type PublicStep struct {
	ID       string   `json:"id"`
	Chapter  string   `json:"chapter,omitempty"`
	Title    string   `json:"title"`
	Minutes  int      `json:"minutes"`
	Requires []string `json:"requires"`
	Concept  string   `json:"concept,omitempty"`
	Group    string   `json:"group,omitempty"`
}

// routeDigest 接收只包含定长结构、字符串、整数和切片的公开值，返回规范 JSON 的 SHA-256。没有动态对象或循环引用，编码不会失败。
func routeDigest[T PublicRoute | RoutePack](value T) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// routeID 接收操作用途和稳定输入，返回限定于路线包协议的确定性编号。编号不受本机时间和设备影响，无外部错误。
func routeID(parts ...string) string {
	key := stableKey(append([]string{RoutePackVersion}, parts...)...)
	return key[:8] + "-" + key[8:12] + "-8" + key[13:16] + "-a" + key[17:20] + "-" + key[20:32]
}

// PublicRouteOf 接收已校验的学习目标，返回脱敏模板。先编号再重建依赖，以支持显示顺序在前置步骤之前的节点。
func PublicRouteOf(g Goal) PublicRoute {
	out := PublicRoute{Title: g.Title, Subject: g.Subject, Minutes: g.Minutes, Criteria: g.Criteria, Stages: []RouteStage{}, Chapters: []RouteChapter{}}
	ids, groups := map[string]string{}, map[string]string{}
	for i, s := range g.Stages {
		ids[s.ID] = fmt.Sprintf("s%d", i+1)
		out.Stages = append(out.Stages, RouteStage{ID: ids[s.ID], Title: s.Title})
	}
	for i, c := range g.Chapters {
		ids[c.ID] = fmt.Sprintf("c%d", i+1)
		out.Chapters = append(out.Chapters, RouteChapter{ID: ids[c.ID], Stage: ids[c.Stage], Title: c.Title})
	}
	for i, n := range g.Nodes {
		ids[n.ID] = fmt.Sprintf("n%d", i+1)
	}
	for _, n := range g.Nodes {
		if n.ConceptID != "" && groups[n.ConceptID] == "" {
			groups[n.ConceptID] = fmt.Sprintf("k%d", len(groups)+1)
		}
		step := PublicStep{ID: ids[n.ID], Chapter: ids[n.Chapter], Title: n.Title, Minutes: n.Minutes, Concept: n.Concept, Group: groups[n.ConceptID], Requires: []string{}}
		for _, parent := range n.Requires {
			step.Requires = append(step.Requires, ids[parent])
		}
		// 前置依赖是集合，避免仅因先后勾选次序不同便重复导入。
		slices.Sort(step.Requires)
		step.Requires = slices.Compact(step.Requires)
		out.Steps = append(out.Steps, step)
	}
	out.Key = routeDigest(out)
	return out
}

// build 接收独立身份空间，返回仅含公开值的新目标。空空间仅用于预检，依赖保留文件内编号以准确定位错误。
// 重建后所有概念、目录与步骤都获得新编号，不匹配本地同名知识点，也不把旧证据转给新目标。
func (item PublicRoute) build(namespace string) Goal {
	// remap 接收包内编号，返回同一目标下对应的永久编号。可选引用为空时不创建虚构关系。
	remap := func(id string) string {
		if namespace == "" || id == "" {
			return id
		}
		return routeID("member", namespace, id)
	}
	g := Goal{Title: item.Title, Subject: item.Subject, Minutes: item.Minutes, Criteria: item.Criteria, Template: "route-pack", Status: "active", Accepted: []string{}}
	for _, s := range item.Stages {
		g.Stages = append(g.Stages, RouteStage{ID: remap(s.ID), Title: s.Title})
	}
	for _, c := range item.Chapters {
		g.Chapters = append(g.Chapters, RouteChapter{ID: remap(c.ID), Stage: remap(c.Stage), Title: c.Title})
	}
	for _, s := range item.Steps {
		n := Node{ID: remap(s.ID), Chapter: remap(s.Chapter), Title: s.Title, Minutes: s.Minutes, Concept: s.Concept, ConceptID: remap(s.Group), Requires: []string{}}
		for _, id := range s.Requires {
			n.Requires = append(n.Requires, remap(id))
		}
		g.Nodes = append(g.Nodes, n)
	}
	return g
}

// validRouteLabel 接收待展示的单行字段与字符上限，返回是否适用于路线。拒绝控制字符，不解析地址或标记。
func validRouteLabel(text string, max int) bool {
	return strings.TrimSpace(text) != "" && !strings.ContainsAny(text, "\r\n\x00") && utf8.RuneCountInString(text) <= max
}

// Check 无参数，返回首个结构错误。先用目标聚合核对目录和环，再以重新导出的结果核对所有局部编号、依赖与内容键。
func (item PublicRoute) Check() error {
	if !validRouteLabel(item.Title, 120) || !validRouteLabel(item.Subject, 120) || len(item.Steps) > 200 || len(item.Chapters) > 200 || len(item.Stages) > 200 {
		return ExchangeIssue("标题和学科须在 120 字以内，每项最多 200 个阶段、章节和步骤")
	}
	for _, s := range item.Steps {
		if !validRouteLabel(s.Title, 512) || len(s.Concept) > 2048 || len(s.Requires) > 200 || len(s.ID) > 16 {
			return ExchangeIssue("步骤名称、概念或前置数量超出范围")
		}
	}
	goal := item.build("")
	if err := goal.Validate(); err != nil {
		return ExchangeIssue(err.Error())
	}
	if !reflect.DeepEqual(item, PublicRouteOf(goal)) {
		return ExchangeIssue("路线内容摘要、局部编号或依赖次序无效")
	}
	return nil
}

// NewRoutePack 接收已授权的公开路线，返回带损失清单和完整性摘要的独立文件。没有附件时明确输出空数组。
func NewRoutePack(items []PublicRoute) RoutePack {
	p := RoutePack{Format: RoutePackVersion, Items: items, Attachments: []string{}, Omitted: []string{"source_positions", "materials", "attachments", "original_ids", "progress", "history", "accepted", "deadline", "assessment", "focus_mode", "skip_reasons", "evidence", "permissions"}}
	p.Checksum = routeDigest(p)
	return p
}

// CheckManifest 无参数，返回清单、内容、重复或规模错误。整包结构存在问题时不允许部分提交，以免跳过失效的依赖关系。
func (p RoutePack) CheckManifest() error {
	if p.Format != RoutePackVersion || len(p.Items) < 1 || len(p.Items) > 20 || p.Attachments == nil || len(p.Attachments) != 0 || !slices.Equal(p.Omitted, NewRoutePack(nil).Omitted) {
		return ExchangeIssue("仅支持 1 至 20 条无附件的 practice.routes.v1 路线包，请核对版本和排除清单")
	}
	checksum := p.Checksum
	p.Checksum = ""
	if checksum != routeDigest(p) {
		return ExchangeIssue("路线包校验失败，请重新导出原始文件")
	}
	seen := map[string]bool{}
	for i, item := range p.Items {
		if err := item.Check(); err != nil {
			return ExchangeIssue(fmt.Sprintf("第 %d 条路线无法导入，%s", i+1, err))
		}
		if seen[item.Key] {
			return ExchangeIssue("同一包内包含重复路线，请只选择一条")
		}
		seen[item.Key] = true
	}
	return nil
}
