// 学科模板只描述路线、题目和评阅方法。学习实例沿用目标与训练聚合，不执行模板附带的指令或程序。
package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// SubjectPlan 是可独立复制的声明式模板。只包含作者编辑的正文，不携带原目标、知识点或作答标识。
type SubjectPlan struct {
	Title      string        `json:"title"`
	Subject    string        `json:"subject"`
	Minutes    int           `json:"minutes"`
	Criteria   string        `json:"criteria"`
	Rubric     []string      `json:"rubric"`
	ReviewDays int           `json:"review_days"`
	Steps      []SubjectStep `json:"steps"`
}

// SubjectStep 定义一个固定的训练环节。Mode 只能从通用训练已有的流程中选择，Evidence 是用户需提交的成果说明。
type SubjectStep struct {
	Name     string   `json:"name"`
	Minutes  int      `json:"minutes"`
	Evidence string   `json:"evidence"`
	Mode     string   `json:"mode"`
	Exercise Exercise `json:"exercise"`
}

// SubjectEdition 是一份不可变的私有修订。同一父版本可以产生多个离线分支，版本号仅表示深度，不作为覆盖依据。
type SubjectEdition struct {
	ID       string      `json:"id"`
	Root     string      `json:"root"`
	Parent   string      `json:"parent,omitempty"`
	Seq      int         `json:"seq"`
	At       int64       `json:"at"`
	Tags     []string    `json:"tags,omitempty"`
	Favorite bool        `json:"favorite,omitempty"`
	Archived bool        `json:"archived,omitempty"`
	Plan     SubjectPlan `json:"plan"`
}

// validLabels 接收名称列表、数量和字数上限，返回名称是否规范且互异。统一忽略大小写，避免两个维度无法区分。
func validLabels(labels []string, count, width int) bool {
	if len(labels) > count {
		return false
	}
	seen := map[string]bool{}
	for _, s := range labels {
		key := strings.ToLower(s)
		if s == "" || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\n\r\x00") || seen[key] || utf8.RuneCountInString(s) > width {
			return false
		}
		seen[key] = true
	}
	return true
}

// Validate 无参数，返回首个声明错误。先验证结构和题型，再检查估时与考试上限，保证每一环都能生成有效试卷。
func (p SubjectPlan) Validate() error {
	if !validLabels([]string{p.Title}, 1, 90) || !validLabels([]string{p.Subject}, 1, 40) || len(p.Criteria) > 4096 || strings.TrimSpace(p.Criteria) == "" || p.Minutes < 1 || p.Minutes > 1440 || p.ReviewDays < 1 || p.ReviewDays > 365 {
		return errors.New("请核对学科、标题、验收条件、每日时间与复习间隔")
	}
	if len(p.Steps) < 1 || len(p.Steps) > 24 || len(p.Rubric) < 1 || !validLabels(p.Rubric, 6, 40) {
		return errors.New("请设置 1 至 24 个环节和 1 至 6 个不重复的评价维度")
	}
	for i, s := range p.Steps {
		if !validLabels([]string{s.Name}, 1, 70) || s.Minutes < 1 || s.Minutes > 240 || !slices.Contains([]string{"strict", "read", "exam", "diagnose"}, s.Mode) || strings.TrimSpace(s.Evidence) == "" || utf8.RuneCountInString(s.Evidence) > 300 {
			return fmt.Errorf("请核对第 %d 环节的名称、训练模式、预计分钟与证据要求", i+1)
		}
		if err := s.Exercise.validate(); err != nil {
			return fmt.Errorf("第 %d 环节：%w", i+1, err)
		}
	}
	return nil
}

// Validate 无参数，校验私有版本的编号、时间、标签和正文，返回结构错误。乱序合入时只核对当前记录。
func (e SubjectEdition) Validate() error {
	if !studyRecordUUID.MatchString(e.ID) || !studyRecordUUID.MatchString(e.Root) || e.Seq < 1 || e.Seq > 1000000 || e.At <= 0 || !validLabels(e.Tags, 10, 24) {
		return errors.New("学科模板版本或标签无效")
	}
	if e.Seq == 1 {
		if e.Root != e.ID || e.Parent != "" || e.Archived {
			return errors.New("首版不能归档或引用父版本")
		}
	} else if e.ID == e.Root || e.Parent == e.ID || !studyRecordUUID.MatchString(e.Parent) {
		return errors.New("学科模板的父版本无效")
	}
	return e.Plan.Validate()
}

// CheckParent 接收已知父版本，返回跨模板或断代错误。顺序始终沿父链递增，避免循环与挪用其他模板的历史。
func (e SubjectEdition) CheckParent(parent SubjectEdition) error {
	if e.Parent != parent.ID || parent.Root != e.Root || parent.Seq+1 != e.Seq {
		return errors.New("学科模板的上一个版本缺失或不匹配")
	}
	return nil
}

// SubjectGoal 接收全新目标号、本人确认的标题和每日分钟，返回独立目标或输入错误。
// 同一请求的节点、概念标识可重建；再次学习换目标号，因此旧证据不会被带到新路线。
func (e SubjectEdition) SubjectGoal(id, title string, minutes int) (Goal, error) {
	g := Goal{Template: "subject:" + e.ID, Title: title, Subject: e.Plan.Subject, Criteria: e.Plan.Criteria, Minutes: minutes, Status: "active"}
	if !studyRecordUUID.MatchString(id) || e.Archived {
		return g, errors.New("请使用未归档的模板和新的学习编号")
	}
	for i, s := range e.Plan.Steps {
		node := Node{ID: routeID("subject-node", id, e.ID, fmt.Sprint(i)), Title: s.Name, Concept: s.Name, ConceptID: routeID("subject-concept", id, e.ID, fmt.Sprint(i)), Minutes: s.Minutes, Source: e.Plan.Title}
		if i > 0 {
			node.Requires = []string{g.Nodes[i-1].ID}
		}
		g.Nodes = append(g.Nodes, node)
	}
	return g, g.Validate()
}

// SubjectProgress 是当前目标每个环节的派生状态。已有进度从训练事实重算，下一次复习时间无需额外同步。
type SubjectProgress struct {
	Name   string   `json:"name"`
	Count  int      `json:"count"`
	Open   []string `json:"open,omitempty"`
	Last   string   `json:"last,omitempty"`
	Marks  []int    `json:"marks,omitempty"`
	Due    int64    `json:"due,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

// SubjectTrack 接收已投影目标和训练历史，返回原版各环节的完成、分支及复习状态或来源错误。
// 用户可以在目标页跳过或移除环节。缺失节点只保留历史，重用别的知识点时禁止将原题写入新概念。
func (e SubjectEdition) SubjectTrack(p Projection, b DrillBoard) ([]SubjectProgress, error) {
	if p.Goal.Template != "subject:"+e.ID {
		return nil, errors.New("学习实例未绑定此版本")
	}
	g, err := e.SubjectGoal(p.ID, p.Goal.Title, p.Goal.Minutes)
	if err != nil {
		return nil, err
	}
	nodes := map[string]Node{}
	for _, n := range p.Goal.Nodes {
		nodes[n.ID] = n
	}
	out := make([]SubjectProgress, len(g.Nodes))
	pending := false
	for i, n := range g.Nodes {
		progress := SubjectProgress{Name: n.Title}
		current, exists := nodes[n.ID]
		q := routeID("subject-exercise", n.ID)
		for _, s := range b.Sessions {
			if s.Set.Concept == n.ConceptID && len(s.Set.Items) == 1 && s.Set.Items[0] == q && s.Current != nil && !slices.Contains(progress.Open, s.Session) {
				progress.Open = append(progress.Open, s.Session)
			}
		}
		// 并发完成保留每一次作答。同秒时按操作号确定最近一份，在各端重放得到相同结果。
		var at int64
		for _, a := range b.Attempts {
			if a.Concept != n.ConceptID || a.Question.ID != q {
				continue
			}
			progress.Count++
			if a.At > at || a.At == at && a.ID > progress.Last {
				at, progress.Last, progress.Marks = a.At, a.ID, b.Events[a.ID].Marks
				progress.Due = at + int64(e.Plan.ReviewDays)*86400
			}
		}
		switch {
		case p.Goal.Status != "active" || len(p.Conflicts) > 0:
			progress.Reason = "请先恢复目标或解决路线冲突"
		case !exists:
			progress.Reason = "步骤已移除"
		case current.SkipReason != "":
			progress.Reason = "此步骤已跳过"
		case current.ConceptID != n.ConceptID:
			progress.Reason = "原知识点已更换"
		case pending:
			progress.Reason = "先完成前面的训练或在目标中跳过"
		}
		if exists && current.SkipReason == "" && progress.Count == 0 {
			pending = true
		}
		out[i] = progress
	}
	return out, nil
}

// SubjectPaper 接收目标、训练快照、步骤下标、开卷操作号和服务端时间，返回固定题目、训练命令或前置条件错误。
// 同一目标同一环节在两端首次开卷时生成相同的题目编号和时间。独立的训练场次仍由各自请求号区分。
func (e SubjectEdition) SubjectPaper(p Projection, b DrillBoard, index int, id string, now time.Time) (DrillEvent, DrillCommand, error) {
	var q DrillEvent
	var cmd DrillCommand
	if index < 0 || index >= len(e.Plan.Steps) || !studyRecordUUID.MatchString(id) {
		return q, cmd, errors.New("请核对练习环节")
	}
	step := e.Plan.Steps[index]
	g, err := e.SubjectGoal(p.ID, p.Goal.Title, p.Goal.Minutes)
	if err != nil || p.Goal.Template != "subject:"+e.ID {
		return q, cmd, errors.New("目标和模板不匹配")
	}
	n := g.Nodes[index]
	q = DrillEvent{DrillCommand: DrillCommand{ID: routeID("subject-exercise", n.ID), Action: "exercise", Exercise: &step.Exercise}, FromTemplate: true, Seq: 1, At: e.At}
	set := &DrillSet{Title: n.Title, Mode: step.Mode, Scene: n.Title, Concept: n.ConceptID, Items: []string{q.ID}, Rubric: e.Plan.Rubric, Requirement: step.Evidence}
	if set.Mode == "exam" {
		set.Minutes = step.Minutes
	}
	cmd = DrillCommand{ID: id, Action: "start", Set: set}
	// 同号重试由通用训练用例核对内容。即使已经交卷也应返回原回执，不能再生成一场训练。
	if _, ok := b.Events[id]; ok {
		return q, cmd, nil
	}
	if err = b.CheckTopicAccess(now); err != nil {
		return q, cmd, err
	}
	rows, err := e.SubjectTrack(p, b)
	if err != nil {
		return q, cmd, err
	}
	if rows[index].Reason != "" {
		return q, cmd, errors.New(rows[index].Reason)
	}
	if len(rows[index].Open) > 0 {
		return q, cmd, errors.New("有未完成的同环节训练，请先继续")
	}
	return q, cmd, nil
}
