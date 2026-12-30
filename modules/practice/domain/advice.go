// 主动辅导以本地训练、学习会话和掌握度为依据，不推断新成绩，不包含外部通知权限或模型调用。
package domain

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

// AdviceRule 是可携带偏好的一次独立修订。起止时间均空表示不设免打扰，时间按当前学习规划时区解释。
type AdviceRule struct {
	Mode         string   `json:"mode,omitempty"`
	ID           string   `json:"id"`
	Personalized bool     `json:"personalized"`
	Parents      []string `json:"parents,omitempty"`
	Level        string   `json:"level"`
	Limit        int      `json:"limit"`
	From         string   `json:"from"`
	Until        string   `json:"until"`
	Seq          int      `json:"seq"`
}

// adviceLevels 的先后代表允许打断的程度。离线分支未统一前使用最安静的一档。
var adviceLevels = []string{"silent", "light", "standard", "active"}

// Validate 无参数，验证单个偏好修订的父项、级别、时间及限额。半段时间和无法判定的全天区间均拒绝。
func (r AdviceRule) Validate() error {
	if len(r.ID) != 36 || r.Seq < 1 || r.Seq > 1000000 || !slices.IsSorted(r.Parents) || (r.Seq == 1) != (len(r.Parents) == 0) {
		return errors.New("提醒修订不完整")
	}
	for i, p := range r.Parents {
		if len(p) != 36 || p == r.ID || i > 0 && r.Parents[i-1] == p {
			return errors.New("提醒父版本不正确")
		}
	}
	if r.Mode != "" && tutorModes[r.Mode] == "" {
		return errors.New("未知的教学方式")
	}
	if !slices.Contains(adviceLevels, r.Level) || r.Limit < 1 || r.Limit > 5 {
		return errors.New("请选择主动程度及每天 1 到 5 次的提醒上限")
	}
	if r.From == "" && r.Until == "" {
		return nil
	}
	for _, clock := range []string{r.From, r.Until} {
		if _, err := time.Parse("15:04", clock); err != nil || len(clock) != 5 || r.From == r.Until {
			return errors.New("请设置不同的免打扰起止时间")
		}
	}
	return nil
}

// AdvicePolicy 由已知修订重建。缺失父版本时暂停主动提示，收到后自动恢复，不写新的偏好。
type AdvicePolicy struct {
	Heads        []string     `json:"heads"`
	Choices      []AdviceRule `json:"choices"`
	Level        string       `json:"level"`
	Limit        int          `json:"limit"`
	Incomplete   bool         `json:"incomplete"`
	Personalized bool         `json:"personalized"`
	seq          int
}

// ReplayAdvice 接收任意顺序的修订，返回当前许可或非法版本错误。所有未解决分支的免打扰取并集，不能用最后到达的页面扩大许可。
func ReplayAdvice(rows []AdviceRule) (AdvicePolicy, error) {
	p := AdvicePolicy{Heads: []string{}, Choices: []AdviceRule{}, Level: "standard", Limit: 2, Personalized: true}
	versions := map[string]int{}
	used := map[string]bool{}
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			return p, err
		}
		if versions[r.ID] != 0 {
			return p, errors.New("提醒修订重复")
		}
		versions[r.ID] = r.Seq
		p.seq = max(p.seq, r.Seq)
		for _, id := range r.Parents {
			used[id] = true
		}
	}
	for _, r := range rows {
		latest := 0
		missing := false
		for _, id := range r.Parents {
			if versions[id] == 0 {
				missing = true
				p.Incomplete = true
			}
			latest = max(latest, versions[id])
		}
		if latest >= r.Seq || !missing && latest+1 != r.Seq {
			return p, errors.New("提醒版本顺序不正确")
		}
		if !used[r.ID] {
			p.Heads = append(p.Heads, r.ID)
			p.Choices = append(p.Choices, r)
		}
	}
	slices.Sort(p.Heads)
	// 按稳定编号展示冲突选项，避免两台设备调换“选用此版本”的含义。比较两个修订并返回顺序，无异常。
	slices.SortFunc(p.Choices, func(a, b AdviceRule) int { return cmp.Compare(a.ID, b.ID) })
	for i, r := range p.Choices {
		p.Personalized = p.Personalized && r.Personalized
		if i == 0 || slices.Index(adviceLevels, r.Level) < slices.Index(adviceLevels, p.Level) {
			p.Level = r.Level
		}
		if i == 0 || r.Limit < p.Limit {
			p.Limit = r.Limit
		}
	}
	if p.Incomplete {
		p.Level = "silent"
	}
	return p, nil
}

// Revise 接收用户选项和所见分支，返回可追加的修订或过期错误。序号只由当前投影产生，不信任输入值。
func (p AdvicePolicy) Revise(r AdviceRule) (AdviceRule, error) {
	if p.Incomplete || !slices.Equal(r.Parents, p.Heads) {
		return AdviceRule{}, errors.New("提醒偏好已变化，请刷新并核对所有版本")
	}
	r.Seq = p.seq + 1
	return r, r.Validate()
}

// Quiet 接收规划时区下的当前时间，返回是否处于任一免打扰区间。按当地墙上时间比较，跨午夜及重复小时均遵循同一规则。
func (p AdvicePolicy) Quiet(now time.Time) bool {
	clock := now.Format("15:04")
	for _, r := range p.Choices {
		if r.From == "" {
			continue
		}
		if r.From < r.Until && clock >= r.From && clock < r.Until || r.From > r.Until && (clock >= r.From || clock < r.Until) {
			return true
		}
	}
	return false
}

// AdviceTip 只包含可解释的原因、发生时间和学习导航。去重键用于本地控制，不含明文材料、答案或笔记。
type AdviceTip struct {
	// 作答号仅供本地导航，不在系统通知中发送场景、题目或个人回答。
	Attempt  string `json:"attempt,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Key      string `json:"key"`
	Kind     string `json:"kind"`
	Reason   string `json:"reason"`
	Tab      string `json:"tab"`
	At       int64  `json:"at"`
	Concept  string `json:"concept,omitempty"`
	Scene    string `json:"scene,omitempty"`
	Name     string `json:"name,omitempty"`
	Training bool   `json:"training,omitempty"`
	Priority int    `json:"priority"`
}

// EvidenceTip 接收已重放的场景建议、知识点信息和场景名称，返回同一原因可去重的首页建议，不再计算成绩。
func EvidenceTip(a Attention, id, name, scene string) AdviceTip {
	key := stableKey("mastery", id, scene, a.Reason)
	// 同一作答既出现在训练结果又产生掌握度证据，只允许占用一次名额。
	if a.Question != "" {
		key = stableKey("retry", id, scene, a.Question)
	}
	return AdviceTip{Key: key, Kind: "mastery", Reason: a.Reason, Tab: "mastery", At: a.At, Name: name, Concept: id, Scene: scene, Attempt: a.Attempt, Training: a.Attempt != "", Priority: a.Priority}
}

// AdviceContext 表示一个数据库快照中的可用事实。权限、休假与执行中的考试检查先于建议排序。
type AdviceContext struct {
	Policy   AdvicePolicy
	Now      time.Time
	Break    ReviewWindow
	Drills   DrillBoard
	Sessions []*Session
	Evidence []AdviceTip
}

// Holds 无参数，返回应暂停主动提示的原因。考试暂停不能绕过截止时间，近期专注中也避免打断，未同步完整时采取保守行为。
func (c AdviceContext) Holds() string {
	if c.Policy.Incomplete || c.Break.Incomplete || c.Drills.Incomplete {
		return "等待学习记录同步完整"
	}
	if c.Break.Paused {
		return "休假中"
	}
	if c.Policy.Quiet(c.Now) {
		return "免打扰时段"
	}
	at := c.Now.Unix()
	if c.Examining() {
		return "限时考试中"
	}
	for _, s := range c.Sessions {
		if !s.Done && lastActivity(s) >= at-120 {
			return "专注学习中"
		}
	}
	return ""
}

// lastActivity 接收会话指针，返回最近实际记录的工作或休息区间结束秒，无区间时用开始时间。逻辑序号不是时钟。
func lastActivity(s *Session) int64 {
	latest := s.Started
	for _, span := range s.Spans {
		latest = max(latest, span.To)
	}
	return latest
}

// trainingTip 接收训练分支及其作答，返回一次完成后的学习建议。诊断和未来记录不计，独立完成需三道不同试题连续通过。
func (c AdviceContext) trainingTip(s DrillState) AdviceTip {
	if s.Current != nil || s.Set.Mode == "diagnose" || len(s.Results) == 0 {
		return AdviceTip{}
	}
	at := c.Now.Unix()
	last := c.Drills.Attempts[s.Results[len(s.Results)-1]]
	if last == nil || last.At > at || last.At < at-7*86400 {
		return AdviceTip{}
	}
	distinct := map[string]bool{}
	for i := len(s.Results) - 1; i >= 0; i-- {
		a := c.Drills.Attempts[s.Results[i]]
		if a == nil || a.Diagnostic || a.At > at || a.Overtime || a.Help != 0 || a.Unsure || a.Status != "passed" {
			break
		}
		distinct[a.Question.ID] = true
	}
	base := AdviceTip{At: last.At, Tab: "training", Concept: s.Set.Concept, Training: true}
	if len(distinct) >= 3 {
		base.Kind = "transfer"
		base.Priority = 5
		base.Key = stableKey(base.Kind, s.Set.Concept, s.Set.Scene)
		base.Reason = "连续独立完成至少三道不同题目，试着换一个场景验证。"
		return base
	}
	for i := len(s.Results) - 1; i >= 0; i-- {
		a := c.Drills.Attempts[s.Results[i]]
		if a == nil || a.At > at || a.Resolved || a.Diagnostic || a.Status != "failed" && a.Status != "assisted" {
			continue
		}
		// 自由练习可能在交卷后补关联。只采用当前作答的归属，不沿用开卷时可能为空的知识点。
		base.Attempt, base.Concept, base.Scene = a.ID, a.Concept, a.Scene
		base.Kind = "retry"
		base.Priority = 3
		base.Key = stableKey(base.Kind, a.Concept, a.Scene, a.Question.ID)
		base.Reason = "本轮还有未解决的作答，核对错因后再独立复测。"
		return base
	}
	return AdviceTip{}
}

// CheckEvidenceTips 无参数，在复核结果生效后核对建议。无返回值与存储错误，失效作答只保留查看证据入口。
// 首页与独立掌握度接口共用这一检查，避免不同入口对未交卷记录给出不同操作。
func (c *AdviceContext) CheckEvidenceTips() {
	if len(c.Evidence) == 0 {
		return
	}
	finished, _ := c.Drills.retryProgress()
	for i, tip := range c.Evidence {
		if tip.Attempt == "" {
			continue
		}
		s := c.Drills.Attempts[tip.Attempt]
		// 已经开始复测的记录可通过此入口回到原分支，实际开卷时单独校验占用情况。
		if !retryable(s, finished, nil) || s.Concept != tip.Concept || s.Scene != tip.Scene {
			c.Evidence[i].Attempt, c.Evidence[i].Training = "", false
		}
	}
}

// Tips 接收可选的刚完成训练分支编号；为空则汇总首页候选。返回按优先级和稳定键去重的建议，不产生副作用或网络请求。
func (c AdviceContext) Tips(head string) []AdviceTip {
	out := []AdviceTip{}
	now := c.Now.Unix()
	finished, active := c.Drills.retryProgress()
	for _, s := range c.Drills.Sessions {
		if head != "" && s.Head != head {
			continue
		}
		tip := c.trainingTip(s)
		if tip.Key != "" && (head == "" || tip.At >= now-900) {
			out = append(out, tip)
		}
	}
	if head == "" {
		out = append(out, c.Evidence...)
		for _, s := range c.Sessions {
			last := lastActivity(s)
			if !s.Done && last >= now-7*86400 && last <= now-1800 {
				out = append(out, AdviceTip{Kind: "continue", Key: stableKey("continue", s.ID), Tab: "today", Reason: "上次学习已停下超过半小时，可从今日计划里的停点继续。", At: last, Priority: 4})
			}
		}
		for _, w := range c.Drills.Weaknesses() {
			count := 0
			// 最近一次作答可能还在答卷中，按有效历史重新确定代表项，不泄露未交卷结果。
			var a *Submission
			for _, id := range w.History {
				v := c.Drills.Attempts[id]
				if retryable(v, finished, active) && v.At <= now && v.At >= now-30*86400 {
					if a == nil {
						a = v
					}
					count++
				}
			}
			if count >= 2 && a != nil {
				out = append(out, AdviceTip{Kind: "repeat", Attempt: a.ID, Scene: a.Scene, Key: stableKey("retry", a.Concept, a.Scene, a.Question.ID), Tab: "training", Concept: a.Concept, Training: true, Reason: "同一试题近 30 天有多次未解决的作答，先复盘共同错因。", At: a.At, Priority: 2})
			}
		}
	}
	// 比较优先级、时间和稳定键，消除映射遍历及跨端到达顺序造成的差异。无错误。
	slices.SortFunc(out, func(a, b AdviceTip) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), cmp.Compare(b.At, a.At), cmp.Compare(a.Key, b.Key), cmp.Compare(a.Attempt, b.Attempt))
	})
	seen := map[string]bool{}
	kept := out[:0]
	for _, tip := range out {
		if tip.At > now || seen[tip.Key] {
			continue
		}
		seen[tip.Key] = true
		tip.Mode = c.Policy.SuggestMode(tip)
		kept = append(kept, tip)
	}
	return kept[:min(len(kept), 3)]
}

// Allows 接收展示位置和本机授权，返回该渠道是否可用。手动查看由本人发起，关闭个性化不会删除学习事实。
func (p AdvicePolicy) Allows(place string, grant bool) bool {
	if place == "manual" {
		return true
	}
	if !p.Personalized || p.Incomplete {
		return false
	}
	switch place {
	case "home", "mastery":
		return p.Level != "silent"
	case "finish":
		return p.Level == "standard" || p.Level == "active"
	case "notify":
		return p.Level == "active" && len(p.Heads) == 1 && grant
	}
	return false
}

// AdviceDelivery 记录一条已占用的提醒名额。只在本机保存去重键和投递秒，不保存建议正文。
type AdviceDelivery struct {
	Reason string
	At     int64
}

// SelectAdvice 接收规划时刻、候选列表和本机最近一天的流水，返回本次可打断的一项或空。
// 跨日仍需间隔两小时，同一原因在滚动 24 小时内只提醒一次。时间倒退时先等待时钟恢复。
func (p AdvicePolicy) SelectAdvice(now time.Time, tips []AdviceTip, history []AdviceDelivery) *AdviceTip {
	used := 0
	seen := map[string]bool{}
	for _, item := range history {
		if now.Unix()-item.At < 7200 {
			return nil
		}
		if now.Unix()-item.At < 86400 {
			seen[item.Reason] = true
		}
		if time.Unix(item.At, 0).In(now.Location()).Format(time.DateOnly) == now.Format(time.DateOnly) {
			used++
		}
	}
	if used >= p.Limit {
		return nil
	}
	for i := range tips {
		if !seen[tips[i].Key] {
			return &tips[i]
		}
	}
	return nil
}

// Examining 无参数，返回是否仍有有效的限时考试。暂停考试不能开放讲解或提示，时间到达后自动解除。
func (c AdviceContext) Examining() bool {
	return c.examRemaining() > 0
}

// examRemaining 无参数，返回所有未交卷限时考试均过期前还需等待的秒数，无考试时返回零。
// 截止秒仍允许提交，离线合并出多份试卷时以最晚一份为准，不能因第一份到期提前开放反馈。
func (c AdviceContext) examRemaining() int64 {
	var seconds int64
	for _, s := range c.Drills.Sessions {
		if s.Current != nil && s.Set != nil && s.Set.Mode == "exam" && s.Deadline >= c.Now.Unix() {
			seconds = max(seconds, s.Deadline-c.Now.Unix()+1)
		}
	}
	return seconds
}

// SuggestMode 接收建议，返回一种教学方式，无异常。已确认的偏好优先；多个版本尚未统一时依据当前学习阶段，避免擅自替用户选择分支。
// 模式只是建议，不把关联的作答或个人信息带入下一次外部请求。
func (p AdvicePolicy) SuggestMode(tip AdviceTip) string {
	if len(p.Choices) == 1 && p.Choices[0].Mode != "" {
		return p.Choices[0].Mode
	}
	switch tip.Kind {
	case "repeat":
		return "principles"
	case "retry":
		return "strict"
	case "transfer":
		return "practice"
	case "mastery":
		if tip.Priority == 4 {
			return "practice"
		}
		return "feynman"
	}
	return "socratic"
}
