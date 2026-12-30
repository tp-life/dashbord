// 书目查重的比较键只用于提示，绝不替换来源地址。跨来源比对只使用用户已登记的公开定位，不读取原文或访问网络。
package domain

import (
	"net/url"
	"slices"
	"strings"
)

// MaterialCandidates 保存同一线索下的资料编号。按组返回，避免大量同名资料两两展开造成平方级响应。
type MaterialCandidates struct {
	// 使用结构化标记提示译本风险，页面不依赖线索文案判定是否可移除。
	Alias   bool     `json:"alias,omitempty"`
	Reason  string   `json:"reason"`
	Members []string `json:"members"`
}

// materialTitle 接收原始标题，返回忽略首尾空白、连续空格及大小写的比较值。不剥离版号、数字和标点，无外部错误。
func materialTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(title), " "))
}

// materialAddress 接收已登记的公开链接，返回文档级比较值。无效地址不参与匹配，不能借解析触发请求。
// 保留协议、路径大小写、内容参数及应用路由。仅去掉约定的播放和页码位置，不把同站不同文章归为一份。
func materialAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if strings.HasPrefix(u.Fragment, "page=") || strings.HasPrefix(u.Fragment, "t=") {
		u.Fragment = ""
		u.RawFragment = ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	q.Del("t")
	u.RawQuery = q.Encode()
	return u.String()
}

// materialCode 接收来源定位，返回同仓库文件及符号的弱线索。不同版本可以对照，未写仓库或路径时不按通用文件名推测。
func materialCode(s MaterialSource) string {
	// 已绑定仓库时按稳定编号匹配，不能仅凭同名作者和文件猜测私有仓库相同。
	if s.Repo != "" {
		return stableKey("repo", s.Repo, s.Path, s.Symbol)
	}
	if s.Path == "" || strings.TrimSpace(s.Origin) == "" {
		return ""
	}
	return stableKey(strings.TrimSpace(s.Origin), s.Path, s.Symbol)
}

// bookFamilies 仅记录明确的中英文书名或缩写。候选不授予原件权限，版次、译本和不同载体仍由使用者核对。
var bookFamilies = [][]string{
	{"数据密集型应用系统设计", "设计数据密集型应用", "designing data-intensive applications", "ddia"},
	{"算法导论", "introduction to algorithms", "clrs"},
	{"深入理解计算机系统", "computer systems: a programmer's perspective", "csapp", "cs:app"},
	{"代码整洁之道", "clean code"},
	{"代码大全", "code complete"},
	{"go语言圣经", "go程序设计语言", "the go programming language"},
	{"领域驱动设计", "domain-driven design"},
	{"重构：改善既有代码的设计", "重构: 改善既有代码的设计", "refactoring: improving the design of existing code"},
	{"设计模式：可复用面向对象软件的基础", "design patterns: elements of reusable object-oriented software"},
}

// bookFamily 接收书目标题 string，返回本机别名组的首项。仅剥离整对书名号，不做子串匹配，未命中时返回空，无错误。
func bookFamily(title string) string {
	name := materialTitle(title)
	if strings.HasPrefix(name, "《") && strings.HasSuffix(name, "》") {
		name = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(name, "《"), "》"))
	}
	for _, group := range bookFamilies {
		if slices.Contains(group, name) {
			return group[0]
		}
	}
	return ""
}

// materialReasons 把每个键与核对理由绑定到同一个长度，保证书目预检和资料列表分配相同数量的索引。
var materialReasons = [...]string{"公开链接相同", "仓库文件与符号相同", "标题相同", "同一阅读标记", "中英文书名或缩写匹配"}

// materialClues 接收书目内容，按链接、仓库定位、标题、原件标记、别名的固定次序返回比较键。空键不建立关联，无外部错误。
func materialClues(v MaterialValue) [len(materialReasons)]string {
	var mark string
	if v.Source.Mark != "" {
		mark = v.Source.Format + "/" + v.Source.Mark
	}
	return [len(materialReasons)]string{materialAddress(v.Source.URL), materialCode(v.Source), materialTitle(v.Title), mark, bookFamily(v.Title)}
}

// sharedClue 接收两组书目线索，返回是否至少有一种非空线索相同。不把间接相似当成相同来源。
func sharedClue(a, b [len(materialReasons)]string) bool {
	for i, k := range a {
		if k != "" && k == b[i] {
			return true
		}
	}
	return false
}

// FindMaterialCandidates 接收已有资料投影，返回按依据及编号稳定排列的待核对组。缺项、已移除和冲突分支须先恢复或裁决。
func FindMaterialCandidates(states []MaterialState) []MaterialCandidates {
	var result []MaterialCandidates
	titles := map[string]string{}
	indices := [len(materialReasons)]map[string][]string{}
	for i := range indices {
		indices[i] = map[string][]string{}
	}
	for _, s := range states {
		if s.Status != "active" {
			continue
		}
		titles[s.Material] = materialTitle(s.Value.Title)
		for i, key := range materialClues(s.Value) {
			if key != "" {
				indices[i][key] = append(indices[i][key], s.Material)
			}
		}
	}
	for i, reason := range materialReasons {
		var keys []string
		for key, members := range indices[i] {
			if len(members) > 1 {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			ids := indices[i][k]
			// 全组同名时已有更强的标题线索，只在确实跨名称时显示别名组。
			if i == len(materialReasons)-1 && !slices.ContainsFunc(ids, func(id string) bool { return titles[id] != titles[ids[0]] }) {
				continue
			}
			slices.Sort(ids)
			result = append(result, MaterialCandidates{Reason: reason, Members: ids, Alias: i == len(materialReasons)-1})
		}
	}
	return append(result, subjectCandidates(states)...)
}

// MaterialMatch 是一次明确确认的书目整理。选择和双方父版本决定回执号，跨设备独立确认相同选择只产生同一对修订。
type MaterialMatch struct {
	// 仅拒绝本次核对的双方版本。零值不进入旧载荷，避免历史记录因新增选择而改变摘要。
	Reject  bool     `json:"reject,omitempty"`
	Source  string   `json:"source"`
	Heads   []string `json:"heads"`
	Tags    bool     `json:"tags"`
	Subject bool     `json:"subject"`
	Links   bool     `json:"links"`
	Remove  bool     `json:"remove"`
}

// key 接收保留资料编号和当前版本集合，返回稳定的主修订号。显式区分补标签、补学科、复制关联及移除，避免重试误用其他选择。
func (c MaterialMatch) key(keep string, heads []string) string {
	fields := ""
	if c.Reject {
		fields = "x"
	}
	if c.Tags {
		fields += "t"
	}
	if c.Subject {
		fields += "s"
	}
	if c.Links {
		fields += "l"
	}
	if c.Remove {
		fields += "r"
	}
	return packageID("compare", keep, stableKey(heads...), c.Source, stableKey(c.Heads...), fields)
}

// validMatch 无参数，校验整理修订的身份与独立性，返回是否有效。源资料可能晚于主资料到达，此处不访问仓储。
func (r MaterialRevision) validMatch() bool {
	c := r.Match
	if id := r.MatchRef; id != "" {
		if c != nil || len(id) != 36 || r.Seq < 2 || r.At != ImportedAt || r.ImportKey != "" || r.UndoImport || r.Citation != nil {
			return false
		}
		if r.Removed {
			return r.ID == packageID("shelve", id)
		}
		return len(r.Parents) == 1 && (r.Parents[0] == id || r.Parents[0] == packageID("shelve", id)) && r.ID == packageID("undo-match", r.Parents[0])
	}
	if c == nil {
		return true
	}
	// 拒绝候选不能同时悄悄补字段或移除书目。同步合入时也使用同一互斥约束。
	if c.Reject == (c.Remove || c.Tags || c.Subject || c.Links) {
		return false
	}
	return r.Seq > 1 && !r.Removed && r.At == ImportedAt && r.ImportKey == "" && !r.UndoImport && r.Citation == nil && len(c.Source) == 36 && c.Source != r.Material && len(c.Heads) > 0 && len(c.Heads) <= 1024 && slices.IsSorted(c.Heads) && validParents(r.ID, c.Heads) && r.ID == c.key(r.Material, r.Parents)
}

// Plan 接收保留资料、核对时的版本、另一份资料和目标投影，返回待追加修订或冲突原因。空修订表示原样重试。
// 只有显式勾选的字段可以补齐。两端离线做出相反移除选择时，两份资料都保留各自的编辑分支，避免静默消失。
func (c MaterialMatch) Plan(keep MaterialState, heads []string, other MaterialState, goals []Projection) ([]MaterialRevision, error) {
	return c.PlanConfirmed(keep, heads, other, goals, false)
}

// PlanConfirmed 接收双方资料状态、当前保留版本、目标集合和人工核对标志 manual（bool）。返回整理修订或冲突错误。
// 人工核对只补足名称线索，不能覆盖版本校验、进度保护、引用保护和撤销约束。模型输出不能设置此标志。
func (c MaterialMatch) PlanConfirmed(keep MaterialState, heads []string, other MaterialState, goals []Projection, manual bool) ([]MaterialRevision, error) {
	if c.Reject {
		if c.Source != other.Material || c.Remove || c.Tags || c.Subject || c.Links || manual {
			return nil, ExchangeIssue("拒绝候选不能同时整理资料")
		}
		// 拒绝是无方向的。两端交换主次后拒绝同一对，也只追加同一个操作。只交换调用方提供的版本，不能代入最新版本。
		if keep.Material > other.Material {
			c.Source, c.Heads, heads = keep.Material, heads, c.Heads
			keep, other = other, keep
		}
	}
	id := c.key(keep.Material, heads)
	for _, r := range keep.History {
		if r.ID == id && r.Match != nil {
			// 另一端只收到主修订时，不能把尚未到达的移除回执当作完成，也不能重新生成另一份操作。
			if c.Remove {
				for _, paired := range other.History {
					if paired.ID == packageID("shelve", id) && paired.MatchRef == id {
						return nil, nil
					}
				}
				return nil, ExchangeIssue("配对修订尚未同步完整，请稍后核对")
			}
			return nil, nil
		}
	}
	if keep.Material == other.Material || other.Material != c.Source || keep.Status != "active" || other.Status != "active" || !slices.Equal(keep.Heads, heads) || !slices.Equal(other.Heads, c.Heads) {
		return nil, ExchangeIssue("资料版本已变化，请重新核对双方内容")
	}
	a, b := keep.Value, other.Value
	if !manual && !sharedClue(materialClues(a), materialClues(b)) && !similarSubjects(subjectTerms(a), subjectTerms(b)) {
		return nil, ExchangeIssue("两份资料没有足够的主题线索或共同定位")
	}
	if c.Subject && a.Subject == "" {
		a.Subject = b.Subject
	}
	if c.Tags {
		a.Tags = append(slices.Clone(a.Tags), b.Tags...)
		slices.Sort(a.Tags)
		a.Tags = slices.Compact(a.Tags)
	}
	if c.Links {
		a.Links = append(slices.Clone(a.Links), b.Links...)
		slices.SortFunc(a.Links, CompareMaterialLinks)
		a.Links = slices.Compact(a.Links)
	}
	if !c.Reject && !c.Remove && SameMaterial(a, keep.Value) {
		return nil, ExchangeIssue("请选择需要补齐的内容")
	}
	if c.Remove {
		// 译名、缩写只能用于候选，不能据此断定两个版本相同。版次明确不同或书名只靠别名匹配时，允许补标签但禁止移除。
		family := bookFamily(a.Title)
		if (a.Source.Edition != "" && b.Source.Edition != "" && a.Source.Edition != b.Source.Edition) ||
			(family != "" && family == bookFamily(b.Title) && materialTitle(a.Title) != materialTitle(b.Title)) {
			return nil, ExchangeIssue("版次不同或可能是译本，请保留两份资料")
		}
		// 已有个人内容不得因书目整理失去入口。重复资料的旧定位、版本和原始链接始终留在本条历史，可从已移除恢复。
		if len(other.Citations) > 0 || b.Progress.State != "new" || b.Progress.Resume != "" || b.Progress.Point != (PlaybackPoint{}) || b.Outline != nil {
			return nil, ExchangeIssue("另一份资料已有卡片引用或学习进度，请保留两份")
		}
		for _, l := range b.Links {
			if !slices.Contains(a.Links, l) {
				return nil, ExchangeIssue("请先保留另一份资料的全部目标关联")
			}
		}
		for _, tag := range b.Tags {
			if !slices.Contains(a.Tags, tag) {
				return nil, ExchangeIssue("请先保留另一份资料的全部标签")
			}
		}
		if b.Subject != "" && b.Subject != a.Subject {
			return nil, ExchangeIssue("学科尚未补齐或不同，请保留两份")
		}
	}
	main, err := NextMaterial(keep.History, goals, MaterialCommand{ID: id, Material: keep.Material, Parents: heads, Value: a}, ImportedAt)
	if err != nil {
		return nil, ExchangeIssue(err.Error())
	}
	main.Match = &c
	rows := []MaterialRevision{main}
	if c.Remove {
		second, err := NextMaterial(other.History, goals, MaterialCommand{ID: packageID("shelve", id), Material: c.Source, Parents: c.Heads, Value: b, Removed: true}, ImportedAt)
		if err != nil {
			return nil, ExchangeIssue(err.Error())
		}
		second.MatchRef = id
		rows = append(rows, second)
	}
	return rows, nil
}

// MatchProtection 从双边操作重建核对记录。撤销值只留在服务端，禁止由客户端提供前像。
type MatchProtection struct {
	Rejected bool `json:"rejected,omitempty"`
	// 仅反馈当前仍被拒绝的一对编号。换版或撤销后历史仍在，但新版本应当重新参加查重。
	HiddenPair []string           `json:"hidden_pair,omitempty"`
	ID         string             `json:"id"`
	Keep       string             `json:"keep"`
	Source     string             `json:"source"`
	Removed    bool               `json:"removed"`
	Undone     bool               `json:"undone"`
	Reason     string             `json:"reason,omitempty"`
	Undo       []MaterialRevision `json:"-"`
}

// undoMaterialMatch 接收当前书目、要撤回的修订和主操作号，返回恢复前像的修订或版本错误。只撤销完全匹配的末次修改。
func undoMaterialMatch(state MaterialState, row MaterialRevision, id string) (MaterialRevision, error) {
	var zero MaterialRevision
	changed := ExchangeIssue("资料已有后续修改或分支，请在资料历史中逐项核对")
	if len(state.History) < 2 || state.Status == "incomplete" || !slices.Equal(state.Heads, []string{row.ID}) {
		return zero, changed
	}
	before, err := projectMaterial(state.History[:len(state.History)-1])
	if err != nil || before.Status != "active" || !slices.Equal(before.Heads, row.Parents) {
		return zero, changed
	}
	// 只还原核对允许变更的字段，来源、个人进度与原有链接不得被修订伪造的历史间接替换。
	v := row.Value
	v.Subject, v.Tags, v.Links = before.Value.Subject, before.Value.Tags, before.Value.Links
	if !SameMaterial(v, before.Value) {
		return zero, changed
	}
	restored, err := NextMaterial(state.History, nil, MaterialCommand{ID: packageID("undo-match", row.ID), Material: row.Material, Parents: state.Heads, Value: v}, ImportedAt)
	restored.MatchRef = id
	return restored, err
}

// MaterialMatchHistory 接收同一事务的全部资料投影，返回可核对的合并记录和是否有不完整操作。仅一侧抵达时禁用撤销，备份恢复拒绝缺项。
func MaterialMatchHistory(states []MaterialState) ([]MatchProtection, bool) {
	all, current := map[string]MaterialRevision{}, map[string]MaterialState{}
	var main []MaterialRevision
	for _, s := range states {
		current[s.Material] = s
		for _, r := range s.History {
			all[r.ID] = r
			if r.Match != nil {
				main = append(main, r)
			}
		}
	}
	var result []MatchProtection
	pending := false
	for _, r := range all {
		if r.MatchRef == "" {
			continue
		}
		root := all[r.MatchRef]
		// 每个配对角色都有固定资料号和父操作。拒绝把主资料的反向操作挂到另一份书目。
		secondary := r.Removed || len(r.Parents) == 1 && r.Parents[0] == packageID("shelve", r.MatchRef)
		if root.Match == nil || secondary && (!root.Match.Remove || r.Material != root.Match.Source) || !secondary && r.Material != root.Material {
			pending = true
		}
	}
	for _, r := range main {
		c := r.Match
		p := MatchProtection{ID: r.ID, Rejected: c.Reject, Keep: r.Value.Title, Source: current[c.Source].Value.Title, Removed: c.Remove}
		parts := []MaterialRevision{r}
		missing := current[r.Material].Status == "incomplete" || current[c.Source].Status == "incomplete"
		for _, id := range c.Heads {
			if all[id].Material != c.Source {
				missing = true
			}
		}
		if c.Remove {
			other := all[packageID("shelve", r.ID)]
			if other.MatchRef != r.ID || other.Material != c.Source || !other.Removed || !slices.Equal(other.Parents, c.Heads) {
				missing = true
			}
			parts = append(parts, other)
		}
		count := 0
		for _, part := range parts {
			if undo := all[packageID("undo-match", part.ID)]; undo.MatchRef == r.ID && undo.Material == part.Material {
				count++
			}
		}
		switch {
		case missing || count > 0 && count < len(parts):
			p.Reason = "核对记录尚未同步完整"
			pending = true
		case count == len(parts):
			p.Undone = true
		default:
			for _, part := range parts {
				inverse, err := undoMaterialMatch(current[part.Material], part, r.ID)
				if err != nil {
					p.Reason = "资料已有后续修改或分支，请在资料历史中核对"
					p.Undo = nil
					break
				}
				p.Undo = append(p.Undo, inverse)
			}
		}
		// 只抑制用户实际看过的版本。同组第三份资料以及任意一边的新修订都不继承这个判断。
		if c.Reject && !p.Undone && p.Reason == "" && slices.Equal(current[c.Source].Heads, c.Heads) {
			p.HiddenPair = []string{r.Material, c.Source}
		}
		result = append(result, p)
	}
	return result, pending
}
