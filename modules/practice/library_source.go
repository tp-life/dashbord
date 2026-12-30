// 学习来源适配器只读取当前工作区已经确认的数据。只读事务由请求方持有，选取或预览不回写来源。
package practice

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"dashbord/modules/practice/domain"
)

// libraryChoice 仅传递选项标识和可辨认的简短名称。来源由本人逐项选择，标识不会写入副本。
type libraryChoice struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// librarySource 接收明确选择的来源类别、可选编号及同一事务中的训练投影，返回候选列表或单份草案。
// 所有读取限于学习自有数据。无匹配、来源已撤回或不能安全复制时返回错误，不降级读取原文件、外部链接或录音。
func (s *Store) librarySource(kind, id string, b domain.DrillBoard) (any, error) {
	choices := []libraryChoice{}
	c := domain.LibraryContent{Kind: kind}
	// pick 接收来源编号与名称。空编号时仅收集选项，有编号时只允许读取所选记录的学习正文。
	pick := func(key, title string) bool {
		if id == "" {
			choices = append(choices, libraryChoice{key, title})
			return false
		}
		if key != id {
			return false
		}
		c.Title = title
		return true
	}
	// add 接收问题和参考文字，无返回值。只保留非空单元，避免把空白卡背当成可复习内容。
	add := func(prompt, ref string) {
		if strings.TrimSpace(prompt) != "" && strings.TrimSpace(ref) != "" {
			c.Units = append(c.Units, domain.LibraryUnit{Prompt: prompt, Reference: ref})
		}
	}
	switch kind {
	case "route":
		rows, err := s.StudyGoals()
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Goal.Status == "trashed" || len(row.Conflicts) > 0 || !pick(row.ID, row.Goal.Title) {
				continue
			}
			route := domain.PublicRouteOf(row.Goal)
			c.Summary = route.Criteria
			names := map[string]string{}
			for _, n := range route.Steps {
				names[n.ID] = n.Title
			}
			for _, n := range route.Steps {
				ref := n.Title
				if n.Concept != "" {
					ref += " · " + n.Concept
				}
				for _, p := range n.Requires {
					ref += "\n前置步骤 · " + names[p]
				}
				add("说明这一步的目标、方法和前置条件 · "+n.Title, ref)
			}
		}
	case "course":
		rows, err := s.SubjectRows("")
		if err != nil {
			return nil, err
		}
		parents := map[string]bool{}
		for _, row := range rows {
			parents[row.Parent] = true
		}
		for _, row := range rows {
			if row.Archived || parents[row.ID] || !pick(row.ID, row.Plan.Title) {
				continue
			}
			c.Summary = row.Plan.Criteria
			for _, step := range row.Plan.Steps {
				u := libraryExercise(step.Exercise)
				add(step.Name+"\n"+u.Prompt, u.Reference)
			}
		}
	case "question":
		for _, q := range b.Catalog {
			title := []rune(strings.Join(strings.Fields(q.Prompt), " "))
			if len(title) > 70 {
				title = title[:70]
			}
			if pick(q.ID, string(title)) {
				u := libraryExercise(q.Exercise)
				add(u.Prompt, u.Reference)
			}
		}
	case "solution":
		rows, err := s.ListPracticeAnswers()
		if err != nil {
			return nil, err
		}
		for _, a := range rows {
			if strings.TrimSpace(a.ApproachMD) != "" && pick(a.Slug, a.Slug) {
				add("解释思路、复杂度与边界条件 · "+a.Slug, a.ApproachMD)
			}
		}
	case "project":
		// 缓存实战取自学习自带课程。项目目录、仓库、任务、个人代码与运行结果均不属于可复用的项目模板。
		if pick("cache-v1", "缓存服务实战") {
			c.Summary = "从基础存取到持久化、并发和故障恢复，逐阶段复核交付标准。"
			for _, stage := range domain.CacheCourse() {
				add(stage.Title+" · "+stage.Goal+"\n"+stage.Review, stage.Requirement+"\n"+stage.Steps)
			}
		}
	case "deck":
		rows, err := s.ListPracticeDecks()
		if err != nil {
			return nil, err
		}
		for _, deck := range rows {
			if !pick(deck.ID, deck.Name) {
				continue
			}
			cards, err := s.ListPracticeCards(deck.ID, "")
			if err != nil {
				return nil, err
			}
			for _, card := range cards {
				// 面试与外部来源不能通过普通卡组复制绕过授权。仅接收本人维护的手写卡，不携带排期和评分。
				if card.SourceKind == "manual" && card.Kind != "cloze" {
					add(card.Front, card.Back)
				}
			}
		}
	case "research":
		rows, err := s.ResearchRows("", "")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Task == nil || !pick(row.ID, row.Task.Title) {
				continue
			}
			c.Summary = row.Task.Notes
			for _, step := range row.Task.Steps {
				add("说明调用职责 · "+step.Symbol, step.Flow)
			}
			if len(c.Units) == 0 {
				add("复述研究结论与证据", c.Summary)
			}
		}
	case "interview", "design":
		rows, err := s.ListPracticeInterviews()
		if err != nil {
			return nil, err
		}
		for _, iv := range rows {
			if iv.Status != "finished" || (iv.Kind == "architecture" || iv.Kind == "design") != (kind == "design") || !pick(iv.ID, iv.Topic) {
				continue
			}
			if iv.Kind == "architecture" {
				var p domain.DesignPlan
				if json.Unmarshal([]byte(iv.Report), &p) != nil {
					return nil, errors.New("系统设计记录格式无效")
				}
				for _, field := range [][2]string{{"scope", "需求边界"}, {"api", "接口设计"}, {"domain", "领域划分"}, {"aggregate", "聚合约束"}, {"events", "事件"}, {"risk", "单点风险"}, {"surge", "流量激增"}, {"outage", "服务不可用"}, {"decision", "取舍依据"}} {
					add(field[1], p.Notes[field[0]])
				}
				// 只保留自练时主动填写的假设和架构文字。画板坐标、原始来源与可执行渲染环境都不进入副本。
				var assumptions []string
				for _, field := range [][2]string{{"daily", "每日请求数"}, {"peak", "峰值倍率"}, {"read", "读占比（%）"}, {"hit", "命中率（%）"}, {"kib", "单次写入（KiB）"}, {"days", "保留天数"}, {"copies", "副本数"}, {"price", "单价（元/GiB 月）"}, {"budget", "预算（元）"}} {
					if value, ok := p.Inputs[field[0]]; ok {
						assumptions = append(assumptions, field[1]+" · "+strconv.FormatFloat(value, 'g', -1, 64))
					}
				}
				add("复述容量估算的输入和单位", strings.Join(assumptions, "\n"))
				add("从记忆重建架构图并说明数据流", p.Diagram)
				continue
			}
			msgs, err := s.ListInterviewMessages(iv.ID)
			if err != nil {
				return nil, err
			}
			prompt := iv.Topic
			for _, msg := range msgs {
				switch msg.Role {
				case "assistant":
					prompt = msg.Content
				case "user":
					add(prompt, msg.Content)
				}
			}
		}
	default:
		return nil, errors.New("此类型请手动录入")
	}
	if id == "" {
		return choices, nil
	}
	if c.Title == "" || len(c.Units) == 0 {
		return nil, errors.New("没有可复制的单元，请核对来源或手动整理")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// libraryExercise 接收已获准查看的题目，返回保留选项序号和解析的回忆单元。题号、帮助次数与作答历史不会转移。
func libraryExercise(q domain.Exercise) domain.LibraryUnit {
	prompt := q.Prompt
	for i, v := range q.Options {
		prompt += "\n" + string(rune('A'+i)) + ". " + v
	}
	return domain.LibraryUnit{Prompt: prompt, Reference: q.Key + "\n" + q.Reason}
}
