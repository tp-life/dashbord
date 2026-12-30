// 掌握度服务将已复核材料和原始训练事实分维度重算。投影不依赖数据库，也不接受客户端指定等级。
package domain

import (
	"cmp"
	"slices"
	"time"
)

// RecallFact 为普通卡片的有效评分。撤销后从事实集中消失，不能用保存的旧等级替代。
type RecallFact struct {
	ID    string `json:"id"`
	At    int64  `json:"at"`
	Grade string `json:"grade"`
}

// TrainingFacts 仅索引本次评估允许引用的记录。首次尝试用于辨别重复刷题，不能用重新关联伪造陌生变式。
type TrainingFacts struct {
	Drills map[string]*Submission
	Code   map[string]AttemptFact
	First  map[string]string
	Recall map[string]RecallFact
}

// IndexTraining 接收作答集合和普通卡片评分，返回稳定的事实索引，无错误。相同时间按操作标识判定第一份作答。
func IndexTraining(attempts []AttemptFact, reviews []RecallFact) TrainingFacts {
	facts := TrainingFacts{Code: map[string]AttemptFact{}, First: map[string]string{}, Recall: map[string]RecallFact{}}
	for _, f := range attempts {
		first, ok := facts.Code[facts.First[f.Slug]]
		if !ok || f.At < first.At || f.At == first.At && f.ID < first.ID {
			facts.First[f.Slug] = f.ID
		}
		facts.Code[f.ID] = f
	}
	for _, r := range reviews {
		facts.Recall[r.ID] = r
	}
	return facts
}

// Available 接收待关联的证据 e，返回原始引用是否可用。主观提交无须外部记录，未同步或已删除的引用返回否，无错误。
func (facts TrainingFacts) Available(e Evidence) bool {
	switch e.Kind {
	case "quiz", "retell":
		s := facts.Drills[e.Ref]
		return s != nil && !s.Diagnostic && s.EvidenceKind() == e.Kind && (s.Concept == "" || s.Concept == e.Concept && s.Scene == e.Scene)
	case "code":
		_, ok := facts.Code[e.Ref]
		return ok
	case "recall":
		_, ok := facts.Recall[e.Ref]
		return ok
	}
	return true
}

// resolve 接收一条证据和当前 UTC 秒 now，按原记录补齐验证依据，返回更新后的展示副本。源记录缺失时保留关联，无错误。
func (facts TrainingFacts) resolve(c EvidenceCase, now int64) EvidenceCase {
	e := c.Entry
	if c.Status == "withdrawn" || c.Status == "incomplete" {
		return c
	}
	if e.At > now || c.Verified > now {
		c.Status, c.Reason, c.Verified = "future", "记录时间在未来，请核对设备时间", 0
		return c
	}
	if !facts.Available(e) {
		c.Status, c.Reason = "missing", "来源已撤销或尚未同步"
		return c
	}
	switch e.Kind {
	case "quiz", "retell":
		// 评分和辅助只取原始训练，关联时间不能刷新掌握度。人工评价可申诉，但不能清除曾经使用的辅助。
		s := facts.Drills[e.Ref]
		c.At, c.Version = s.At, s.Question.ID
		c.Entry.Body = s.Question.Prompt + "\n作答 · " + s.Answer + "\n参考 · " + s.Question.Key + "\n依据 · " + s.Question.Reason
		c.Entry.Assisted = s.Help > 0 || s.Unsure
		switch {
		case s.At > now:
			c.Status, c.Reason, c.Verified = "future", "作答时间在未来，请核对设备时间", 0
		case s.Overtime:
			c.Status, c.Reason, c.Verified = "assisted", "超时或时钟异常，请重新独立作答", 0
		case c.Entry.Assisted && c.Status != "appeal" && c.Status != "conflict":
			c.Status, c.Reason, c.Verified = "assisted", "有辅助或不确定，需要独立复测", 0
		case e.Kind == "quiz":
			c.Status, c.Verified = s.Status, s.At
			c.Reason = "独立答对，仅计入记忆"
			if c.Status == "failed" {
				c.Reason = "回答与该版本答案不符"
				c.Mismatch = s.Raw == "easy" || s.Raw == "good"
			}
		}
	case "code":
		f := facts.Code[e.Ref]
		c.Slug, c.At = f.Slug, f.At
		switch {
		case f.At > now:
			c.Status, c.Reason = "future", "作答时间在未来，请核对设备时间"
		case f.Assessment == nil || f.Assessment.Run == nil:
			c.Status, c.Reason = "pending", "没有绑定题目版本的运行记录"
		default:
			r := f.Assessment.Run
			c.Version = r.Version
			c.Mismatch = (f.Assessment.Raw == "easy" || f.Assessment.Raw == "good") && r.Result != "passed"
			switch {
			case r.At > f.At && r.At <= now:
				c.Status, c.Reason = "pending", "验证晚于原始提交，请重新运行"
			case r.At > now:
				c.Status, c.Reason = "future", "验证时间在未来，请核对设备时间"
			case f.Hints > 0 || f.Answer:
				c.Status, c.Reason = "assisted", "使用了提示或参考答案，需独立复测"
			case r.Samples == 0:
				c.Status, c.Reason = "pending", "缺少题面用例，暂未验证"
			case f.Independent():
				c.Status, c.Reason, c.Verified = "passed", "独立通过题面用例", f.At
			default:
				c.Status, c.Reason, c.Verified = "failed", "未达到独立通过条件", f.At
			}
		}
	case "recall":
		r := facts.Recall[e.Ref]
		c.At = r.At
		switch {
		case r.At > now:
			c.Status, c.Reason = "future", "评分时间在未来，请核对设备时间"
		case r.Grade == "good" || r.Grade == "easy":
			c.Status, c.Reason, c.Verified = "passed", "卡片自评记得，仅计入记忆", r.At
		default:
			c.Status, c.Reason, c.Verified = "failed", "卡片仍需复习", r.At
		}
	}
	return c
}

// Dimension 分开计数有效通过、未通过及最近核对时间。缺失、辅助和待审记录不作为已验证分母。
type Dimension struct {
	Passed      int   `json:"passed"`
	Failed      int   `json:"failed"`
	Last        int64 `json:"last"`
	consecutive int
}

// Mastery 保存解释当前结论所需的投影。历史材料仍可查看，复测建议不清除已经成立的历史成就。
type Mastery struct {
	path          masteryPath
	Stale         bool           `json:"stale"`
	Level         int            `json:"level"`
	Memory        Dimension      `json:"memory"`
	Understanding Dimension      `json:"understanding"`
	Application   Dimension      `json:"application"`
	Last          int64          `json:"last"`
	Next          string         `json:"next"`
	Reasons       []string       `json:"reasons"`
	Alerts        []string       `json:"alerts"`
	Cases         []EvidenceCase `json:"cases"`
}

// EvaluateMastery 接收单一知识点的证据、有效作答索引、使用场景和评估时刻，返回独立可重建的五级投影，无错误。
// 明确共享的定义讲解可以跨场景，实际编码和项目永远只在本场景生效。历史按事实时间排序，关联时间不改变成绩先后。
func EvaluateMastery(events []Evidence, facts TrainingFacts, scene string, now time.Time) Mastery {
	m := Mastery{Cases: []EvidenceCase{}, Alerts: []string{}, Reasons: []string{}}
	for _, c := range EvidenceCases(events) {
		if c.Entry.Scene == scene || c.Entry.Shared && c.Entry.Kind == "explain" {
			m.Cases = append(m.Cases, facts.resolve(c, now.Unix()))
		}
	}
	// 比较两份已解析的证据，按原始发生时间和操作号返回稳定顺序，无错误。
	slices.SortFunc(m.Cases, func(a, b EvidenceCase) int {
		return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.Entry.ID, b.Entry.ID))
	})
	seen := map[[2]string]bool{}
	var lastApplied int64
	// alert 接收建议文本，按首次出现去重。无返回值或外部错误，相同问题只提示一次。
	alert := func(text string) {
		if !slices.Contains(m.Alerts, text) {
			m.Alerts = append(m.Alerts, text)
		}
	}
	for i := range m.Cases {
		c := &m.Cases[i]
		e := c.Entry
		switch c.Status {
		case "withdrawn", "missing", "incomplete":
			continue
		case "future":
			alert("存在未来时间的记录，已暂缓计入")
			continue
		case "conflict", "appeal":
			alert("有申诉或并发意见待复核")
		}
		if e.Ref != "" {
			key := [2]string{e.Kind, e.Ref}
			if seen[key] {
				c.Status, c.Reason, c.Verified = "duplicate", "同一来源已计入，仅展示一次成绩", 0
				continue
			}
			seen[key] = true
		}
		m.path.accept(*c, facts)
		if c.Mismatch {
			if e.Kind == "quiz" {
				alert("自评较高但答案不符，建议独立复测")
			} else {
				alert("自评较高但用例未通过，建议重新检查边界条件")
			}
		}
		if c.Status != "passed" && c.Status != "failed" {
			continue
		}
		d := &m.Application
		switch e.Kind {
		case "recall", "quiz":
			d = &m.Memory
		case "explain", "retell":
			d = &m.Understanding
		}
		d.Last = max(d.Last, c.Verified)
		m.Last = max(m.Last, c.Verified)
		if c.Status == "failed" {
			d.Failed++
			d.consecutive++
			continue
		}
		d.Passed++
		d.consecutive = 0
		if e.Kind == "code" || e.Kind == "project" {
			lastApplied = max(lastApplied, c.At)
		}
	}
	// 等级与明细共用同一条证据链。未通过讲解时仍可展示已经独立完成的应用，但 L5 必须同时具备二者。
	for i, earned := range m.path.earned() {
		if earned {
			m.Level = i + 1
			m.Reasons = append(m.Reasons, masteryReasons[i])
		}
	}
	if m.Application.consecutive >= 2 || m.Memory.consecutive >= 2 || m.Understanding.consecutive >= 2 {
		alert("同一维度连续两次未通过，建议独立复测")
	}
	m.Stale = lastApplied > 0 && now.Unix()-lastApplied >= 30*86400
	if m.Stale {
		alert("已有 30 天未独立应用，建议换一道题复测")
	}
	m.Next = []string{"记录一次阅读或关联实际练习", "关闭资料，独立解释核心原理并提交复核", "独立解题并运行题面用例", "另一天首次尝试陌生变式，独立通过用例", "提交实际项目、说明取舍并完成复核", "定期在新的项目中验证迁移能力"}[m.Level]
	if m.Level >= 3 && m.Understanding.Passed == 0 {
		m.Next = "补充独立讲解与人工复核，验证理解"
	}
	slices.Reverse(m.Cases)
	return m
}
