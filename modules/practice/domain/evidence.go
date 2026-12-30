// 能力评估按知识点、使用场景重放证据。原作答、人工复核和申诉独立保存，任何投影都不改变学习事实。
package domain

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// Feedback 按维度保留复核意见。即使分数相同，也能追溯两次评价给出的依据和练习建议。
type Feedback struct {
	Strength string `json:"strength"`
	Gap      string `json:"gap"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Next     string `json:"next"`
}

// Rubric 保存人工复核记录。六个维度分别为原理、完整性、边界、表达、性能和可行性。
// 讲解只使用前四项。评分 0 表示遗漏，1 表示部分正确，2 表示通过，未提交复核时不存在该对象。
type Rubric struct {
	Reviewer  string     `json:"reviewer"`
	Scores    []int      `json:"scores"`
	Feedback  []Feedback `json:"feedback"`
	Reference string     `json:"reference"`
}

// Passed 无参数，返回量表是否每项都有明确的通过结论。缺项不能靠总分抵消，无错误。
func (r Rubric) Passed() bool {
	return len(r.Scores) > 0 && slices.Min(r.Scores) == 2
}

// Evidence 保存一次学习行为或其后续操作。原有题卡仅保存引用，不能由客户端填报成绩。
// 复核、申诉和撤回的 Parents 是操作时看见的全部分支头，只有覆盖所有分支的新复核才能解除分歧。
type Evidence struct {
	ID       string   `json:"id"`
	Concept  string   `json:"concept"`
	Scene    string   `json:"scene"`
	Kind     string   `json:"kind"`
	At       int64    `json:"at"`
	Seq      int      `json:"seq"`
	Root     string   `json:"root"`
	Parents  []string `json:"parents,omitempty"`
	Ref      string   `json:"ref,omitempty"`
	Body     string   `json:"body,omitempty"`
	Tradeoff string   `json:"tradeoff,omitempty"`
	Assisted bool     `json:"assisted,omitempty"`
	Novel    bool     `json:"novel,omitempty"`
	Shared   bool     `json:"shared,omitempty"`
	Rubric   *Rubric  `json:"rubric,omitempty"`
}

// Validate 无参数，返回可独立检查的记录格式错误。跨记录条件在重放时核对，以允许同步时先收到撤回。
func (e Evidence) Validate() error {
	if len(e.ID) != 36 || len(e.Root) != 36 || e.At <= 0 || e.Seq < 1 || e.Seq > 1000000 || e.Concept == "" || len(e.Concept) > 128 || strings.TrimSpace(e.Concept) != e.Concept ||
		e.Scene == "" || strings.TrimSpace(e.Scene) != e.Scene || utf8.RuneCountInString(e.Scene) > 80 || len(e.Body) > 16384 || len(e.Tradeoff) > 4096 || len(e.Ref) > 256 {
		return errors.New("请检查知识点、使用场景、正文长度和证据标识")
	}
	hasBody := strings.TrimSpace(e.Body) != ""
	if e.Root == e.ID {
		if e.Seq != 1 || len(e.Parents) != 0 || e.Rubric != nil || e.Novel && e.Kind != "code" || e.Shared && e.Kind != "explain" ||
			e.Assisted && e.Kind != "explain" && e.Kind != "project" || e.Tradeoff != "" && e.Kind != "project" {
			return errors.New("证据类型和填写的内容不匹配")
		}
		switch e.Kind {
		case "read", "explain", "project":
			if !hasBody || e.Ref != "" || e.Kind == "project" && strings.TrimSpace(e.Tradeoff) == "" {
				return errors.New("请记录学习内容或提交原始回答，项目还需说明方案取舍")
			}
		case "code", "recall", "quiz", "retell":
			if e.Ref == "" || e.Body != "" {
				return errors.New("请关联一条已保存的真实作答或卡片评分")
			}
		default:
			return errors.New("无法识别的学习证据")
		}
		return nil
	}
	if e.Seq < 2 || len(e.Parents) == 0 || !slices.IsSorted(e.Parents) || e.Ref != "" || e.Novel || e.Assisted || e.Shared || e.Tradeoff != "" {
		return errors.New("复核必须指向已有证据版本")
	}
	for i, id := range e.Parents {
		if len(id) != 36 || id == e.ID || i > 0 && e.Parents[i-1] == id {
			return errors.New("复核引用无效或重复")
		}
	}
	switch e.Kind {
	case "appeal", "withdraw":
		if e.Rubric != nil || !hasBody {
			return errors.New("请填写申诉或撤回理由")
		}
	case "review":
		r := e.Rubric
		if r == nil || e.Body != "" || len(r.Scores) != 4 && len(r.Scores) != 6 || slices.Min(r.Scores) < 0 || slices.Max(r.Scores) > 2 {
			return errors.New("请逐项填写人工复核量表")
		}
		if len(r.Feedback) != len(r.Scores) || strings.TrimSpace(r.Reviewer) == "" || len(r.Reviewer) > 256 || strings.TrimSpace(r.Reference) == "" || len(r.Reference) > 4096 {
			return errors.New("请填写复核人、参考依据及每项反馈")
		}
		for _, f := range r.Feedback {
			for _, v := range []string{f.Strength, f.Gap, f.Question, f.Answer, f.Next} {
				if strings.TrimSpace(v) == "" || len(v) > 2048 {
					return errors.New("每项需说明正确处、遗漏、追问、参考答案与下一步，每栏最多 2 KB")
				}
			}
		}
	default:
		return errors.New("未知的评估操作")
	}
	return nil
}

// EvidenceCase 保存一次提交的原始材料和后续修订。冲突、申诉和不完整的依赖都暂缓认定。
type EvidenceCase struct {
	Entry    Evidence   `json:"entry"`
	History  []Evidence `json:"history"`
	Heads    []string   `json:"heads"`
	Status   string     `json:"status"`
	Reason   string     `json:"reason"`
	At       int64      `json:"at"`
	Verified int64      `json:"verified,omitempty"`
	Slug     string     `json:"slug,omitempty"`
	Version  string     `json:"version,omitempty"`
	Mismatch bool       `json:"mismatch,omitempty"`
	// 原题预选只用于导航。训练页仍须在当前快照内重新检查是否交卷、已解决或存在进行中的复测。
	Check         *ObjectiveCheck `json:"check,omitempty"`
	Resolved      bool            `json:"resolved,omitempty"`
	RetryOriginal bool            `json:"retry_original,omitempty"`
}

// Next 接收待追加操作 e，校验目标与父版本，返回填好逻辑序号的记录或版本错误。撤回是终态，纠错须另交证据。
func (c EvidenceCase) Next(e Evidence) (Evidence, error) {
	root := c.Entry
	if e.Root != root.ID || root.Concept != e.Concept || root.Scene != e.Scene || !slices.Equal(e.Parents, c.Heads) || c.Status == "withdrawn" || c.Status == "incomplete" {
		return e, errors.New("证据已撤回或其他设备已更新，请核对最新版本")
	}
	if e.Kind != "withdraw" {
		if root.Kind != "explain" && root.Kind != "project" && root.Kind != "retell" {
			return e, errors.New("客观记录按原始结果重算，不能手动改判")
		}
		if e.Kind == "appeal" && len(c.History) == 0 {
			return e, errors.New("请先完成首次复核")
		}
		if e.Kind == "review" && (e.Rubric == nil || len(e.Rubric.Scores) != rubricSize(root.Kind)) {
			return e, errors.New("量表维度不完整")
		}
	}
	e.Seq = 2
	for _, r := range c.History {
		e.Seq = max(e.Seq, r.Seq+1)
	}
	return e, e.Validate()
}

// rubricSize 接收证据类型 kind，返回公开量表的维度数，无错误。项目需要额外核对性能和可行性。
func rubricSize(kind string) int {
	if kind == "project" {
		return 6
	}
	return 4
}

// EvidenceCases 接收同一知识点的不可变记录，按根提交分组并重建分支。返回稳定顺序的记录，无外部错误。
// 缺失父项时保留待同步状态，撤回优先于任何并发评价，避免离线终端重新认可已撤证据。
func EvidenceCases(events []Evidence) []EvidenceCase {
	groups := map[string][]Evidence{}
	seen := map[string]bool{}
	for _, e := range events {
		if !seen[e.ID] {
			groups[e.Root] = append(groups[e.Root], e)
			seen[e.ID] = true
		}
	}
	out := []EvidenceCase{}
	for id, rows := range groups {
		// 两份修订先按逻辑序号再按稳定键比较，返回排序符号，无错误。
		slices.SortFunc(rows, func(a, b Evidence) int { return cmp.Or(cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.ID, b.ID)) })
		root := rows[0]
		if root.ID != id {
			continue
		}
		c := EvidenceCase{Entry: root, History: rows[1:], At: root.At, Status: "pending", Reason: "等待人工量表复核"}
		versions := map[string]int{id: 1}
		heads := map[string]bool{id: true}
		missing, withdrawn := false, false
		for _, op := range c.History {
			if op.Concept != root.Concept || op.Scene != root.Scene {
				missing = true
				continue
			}
			withdrawn = withdrawn || op.Kind == "withdraw"
			seq := 0
			for _, p := range op.Parents {
				if versions[p] == 0 {
					missing = true
				}
				seq = max(seq, versions[p])
				delete(heads, p)
			}
			if op.Seq != seq+1 || op.Kind == "review" && (op.Rubric == nil || len(op.Rubric.Scores) != rubricSize(root.Kind)) ||
				op.Kind != "withdraw" && root.Kind != "explain" && root.Kind != "project" && root.Kind != "retell" {
				missing = true
			}
			versions[op.ID] = op.Seq
			heads[op.ID] = true
		}
		for k := range heads {
			c.Heads = append(c.Heads, k)
		}
		slices.Sort(c.Heads)
		switch {
		case withdrawn:
			c.Status, c.Reason = "withdrawn", "证据已撤回"
		case missing:
			c.Status, c.Reason = "incomplete", "修订依赖不完整，等待同步"
		case len(heads) > 1:
			c.Status, c.Reason = "conflict", "存在并发意见，请核对后统一复核"
		case len(c.History) > 0:
			last := rows[len(rows)-1]
			switch {
			case last.Kind == "appeal":
				c.Status, c.Reason = "appeal", "申诉待复核"
			case root.Assisted:
				c.Status, c.Reason = "assisted", "提交时使用了帮助，建议独立重做"
			case last.Rubric == nil || !last.Rubric.Passed():
				c.Status, c.Reason, c.Verified = "failed", "量表尚有未通过项", last.At
			default:
				c.Status, c.Reason, c.Verified = "passed", "人工量表逐项通过", last.At
			}
		case root.Kind == "read":
			c.Status, c.Reason = "read", "已记录阅读活动"
		}
		out = append(out, c)
	}
	// 对两个独立提交按发生时间和操作号排序，返回排序符号，避免设备到达顺序影响展示。
	slices.SortFunc(out, func(a, b EvidenceCase) int {
		return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.Entry.ID, b.Entry.ID))
	})
	return out
}
