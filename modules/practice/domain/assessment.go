// 训练评估只读取已提交事实。错题状态可由历史重算，调整归因不改变原始评分、用例结果或复习间隔。
package domain

import (
	"cmp"
	"errors"
	"slices"
)

// Verification 记录一次本机用例执行的摘要。凭据及用例正文留在原设备，摘要不能用于再次提交。
type Verification struct {
	Result  string `json:"result"`
	Version string `json:"version"`
	At      int64  `json:"at"`
	Samples int    `json:"samples"`
	Total   int    `json:"total"`
	Passed  int    `json:"passed"`
}

// Cause 为用户确认的归因修订。并发修订按逻辑序号和唯一操作号排序，空分类表示撤销归因。
type Cause struct {
	ID      string   `json:"id"`
	Seq     int      `json:"seq"`
	Kind    string   `json:"kind"`
	More    []string `json:"more,omitempty"`
	Parents []string `json:"parents,omitempty"`
}

// Assessment 随原作答实体一起同步。旧作答只允许补充归因，不能反向推测当时自评和运行结果。
type Assessment struct {
	Raw    string        `json:"raw,omitempty"`
	Run    *Verification `json:"run,omitempty"`
	Causes []Cause       `json:"causes,omitempty"`
}

// Validate 无参数，返回无法解释的自评、验证数据或归因历史错误。历史数据缺少评估时保持未验证。
func (a *Assessment) Validate() error {
	if a == nil {
		return nil
	}
	if !slices.Contains([]string{"", "again", "hard", "good", "easy"}, a.Raw) {
		return errors.New("自评等级无效")
	}
	if r := a.Run; r != nil {
		if a.Raw == "" || r.At <= 0 || len(r.Version) != 64 || r.Samples < 0 || r.Samples > r.Total || r.Passed < 0 || r.Passed > r.Total || !slices.Contains([]string{"passed", "failed", "compile"}, r.Result) || (r.Result == "passed" && (r.Total == 0 || r.Passed != r.Total)) {
			return errors.New("用例记录无效")
		}
	}
	seen := map[string]int{}
	for i, c := range a.Causes {
		if c.Seq <= 0 || c.Seq > 1000000 || len(c.ID) != 36 || seen[c.ID] != 0 || i > 0 && compareCause(a.Causes[i-1], c) >= 0 || !validKinds(c.Kind, c.More) || !validParents(c.ID, c.Parents) {
			return errors.New("错因分类或修订顺序无效")
		}
		// 归因随整条算法作答同步。每个父版本必须已经存在且序号更小，避免无效引用或循环吞掉历史。
		for index, parent := range c.Parents {
			if seen[parent] == 0 || seen[parent] >= c.Seq || index == 0 && seen[parent]+1 != c.Seq {
				return errors.New("错因修订缺少有效的父版本")
			}
		}
		seen[c.ID] = c.Seq
	}
	return nil
}

// compareCause 接收两份归因，先比较因果顺序，再用操作号打破并发平局，返回比较符号，无异常。
func compareCause(a, b Cause) int { return cmp.Or(cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.ID, b.ID)) }

// Assign 接收唯一操作号和用户选择的分类，返回更新后的评估或校验错误。相同操作重发不会在其他修订之后重复生效。
func (a *Assessment) Assign(id, kind string) (*Assessment, error) {
	return a.ReviseCauses(id, kind, nil, nil)
}

// MergeAssessment 接收同一作答的两份评估，返回不可变证据和全部归因的并集。冲突的原始证据须人工核对，拒绝静默覆盖。
func MergeAssessment(a, b *Assessment) (*Assessment, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if a == nil {
		return b, nil
	}
	if b == nil {
		return a, nil
	}
	v := *a
	if a.Raw == "" {
		v.Raw, v.Run = b.Raw, b.Run
	} else if b.Raw != "" && (a.Raw != b.Raw || (a.Run == nil) != (b.Run == nil) || a.Run != nil && *a.Run != *b.Run) {
		return nil, errors.New("同一次作答存在不同验证记录")
	}
	v.Causes = append(slices.Clone(a.Causes), b.Causes...)
	slices.SortFunc(v.Causes, compareCause)
	v.Causes = slices.CompactFunc(v.Causes, sameCause)
	return &v, v.Validate()
}

// AttemptFact 是评估所需的最小事实，排除解题代码、用户笔记和模型评价。
type AttemptFact struct {
	Retest     bool        `json:"retest"`
	ID         string      `json:"id"`
	Slug       string      `json:"slug"`
	At         int64       `json:"at"`
	Grade      string      `json:"grade"`
	Hints      int         `json:"hints"`
	Answer     bool        `json:"answer"`
	Assessment *Assessment `json:"assessment,omitempty"`
}

// Independent 无参数，返回是否有无辅助的题面用例通过记录。旧版通过标志、纯自定义用例和自评均不能单独认证。
func (f AttemptFact) Independent() bool {
	if f.Assessment == nil || f.Assessment.Run == nil {
		return false
	}
	r := f.Assessment.Run
	return r.Result == "passed" && r.Samples > 0 && !f.Answer && f.Hints == 0 && (f.Grade == "good" || f.Grade == "easy")
}

// missed 无参数，返回作答是否留下需要补弱的记录。未验证的普通自评不当作失败，也不能关闭既有错题，无错误。
func (f AttemptFact) missed() bool {
	return f.Answer || f.Hints > 0 || f.Grade == "again" || f.Grade == "hard" ||
		f.Assessment != nil && f.Assessment.Run != nil && f.Assessment.Run.Result != "passed"
}

// failure 保存单次困难的进度。只在重放时生成，用原作答号关联，不随题目重复同步。
type failure struct {
	fact       AttemptFact
	state      string
	resolution string
}

// replayFailures 无参数，逆序扫描本题的有序作答，返回每次困难的状态和有效复测号，无外部错误。
// 沿用算法题按稳定题号复测的规则。题库更新后允许通过新题面的新验证解决旧错题，保留前后版本供核对。
func (m *Mistake) replayFailures() []failure {
	var out []failure
	var pass AttemptFact
	for i := len(m.Facts) - 1; i >= 0; i-- {
		f := m.Facts[i]
		var run *Verification
		if f.Assessment != nil {
			run = f.Assessment.Run
		}
		if !f.missed() {
			if f.Retest && f.Independent() && run.At <= f.At {
				// 保存运行时间最新的一次。晚提交的旧回执不能遮住更早提交但实际执行更晚的独立通过。
				if pass.Assessment == nil || pass.Assessment.Run.At < run.At {
					pass = f
				}
			}
			continue
		}
		row := failure{fact: f, state: "待分析"}
		if pass.Assessment != nil && pass.Assessment.Run.At > f.At {
			row.state, row.resolution = "已解决", pass.ID
		} else if i+1 < len(m.Facts) || run != nil && run.Result == "passed" {
			row.state = "待独立复测"
		} else if len(f.Assessment.CurrentCauses().Kinds) > 0 {
			row.state = "补弱中"
		}
		out = append(out, row)
	}
	return out
}

// Mistake 保存单题的可重建错题投影。保留全部相关作答，供用户核对复测和重新出现的失败。
type Mistake struct {
	Attribution Attribution   `json:"attribution"`
	Slug        string        `json:"slug"`
	State       string        `json:"state"`
	First       int64         `json:"first"`
	Last        int64         `json:"last"`
	Count       int           `json:"count"`
	Latest      string        `json:"latest"`
	Cause       string        `json:"cause"`
	Facts       []AttemptFact `json:"facts"`
}

// Mistakes 接收作答集合与当前 UTC 秒，按题返回最近失败优先的错题本。未来记录暂不参与结论，无写入或异常。
func Mistakes(input []AttemptFact, now int64) []*Mistake {
	facts := slices.Clone(input)
	// 同秒作答的顺序在同步和恢复后仍须一致；同秒通过不证明是在失败之后重新作答。
	slices.SortFunc(facts, func(l, r AttemptFact) int { return cmp.Or(cmp.Compare(l.At, r.At), cmp.Compare(l.ID, r.ID)) })
	index := map[string]*Mistake{}
	out := []*Mistake{}
	seen := map[string]bool{}
	for _, f := range facts {
		if f.At > now || seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		missed := f.missed()
		item := index[f.Slug]
		if item == nil {
			if !missed {
				continue
			}
			item = &Mistake{Slug: f.Slug, First: f.At}
			index[f.Slug] = item
			out = append(out, item)
		}
		item.Facts = append(item.Facts, f)
		if missed {
			item.Count++
			item.Last, item.Latest = f.At, f.ID
			item.Attribution = f.Assessment.CurrentCauses()
			item.Cause = item.Attribution.primary()
		}
	}
	// 单题页沿用最近一次失败的状态。跨题页和报告分别回放每次失败，不把最近一次的分类或结论套给历史。
	for _, item := range out {
		item.State = item.replayFailures()[0].state
	}
	slices.SortFunc(out, func(l, r *Mistake) int { return cmp.Or(cmp.Compare(r.Last, l.Last), cmp.Compare(l.Slug, r.Slug)) })
	return out
}
