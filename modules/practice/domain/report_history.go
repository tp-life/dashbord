// 报告历史只追加不可变成果与用户操作。批注、回收状态和自动生成频率各自独立，离线设备不互相覆盖。
package domain

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// ReportEdit 表示一次用户决策。Scope 由报告编号和字段区分，周期配置没有报告编号。
type ReportEdit struct {
	ID      string   `json:"id"`
	Report  string   `json:"report,omitempty"`
	Field   string   `json:"field"`
	Value   string   `json:"value"`
	Since   *Day     `json:"since,omitempty"`
	Parents []string `json:"parents,omitempty"`
}

// ReportField 保存尚未被后续修订覆盖的选项，父版本缺失时暂停写入和定时生成。冲突选项按固定顺序展示。
type ReportField struct {
	Heads      []string     `json:"heads"`
	Choices    []ReportEdit `json:"choices"`
	Incomplete bool         `json:"incomplete"`
}

// NewReportEdit 接收便携编辑内容和已观察到的分支，返回确定性操作号和格式校验结果。相同意图重试不会重复生成批注。
func NewReportEdit(edit ReportEdit) (ReportEdit, error) {
	edit.ID = ""
	edit.ID = reportDigest(edit)
	return edit, edit.Validate()
}

// Validate 无参数，检查标识、父项和字段限定，返回非法操作错误。只允许明确的三种可修改属性。
func (e ReportEdit) Validate() error {
	id := e.ID
	e.ID = ""
	if id != reportDigest(e) || len(e.Parents) > 1024 || !slices.IsSorted(e.Parents) {
		return errors.New("报告操作编号无效")
	}
	for i, p := range e.Parents {
		if len(p) != 64 || id == p || i > 0 && e.Parents[i-1] == p {
			return errors.New("报告操作父版本无效")
		}
	}
	if e.Field == "schedule" {
		if e.Report != "" || e.Since == nil || !slices.Contains([]string{"off", "daily", "weekly", "monthly"}, e.Value) {
			return errors.New("请核对报告周期与时区")
		}
		_, _, err := e.Since.Bounds()
		return err
	}
	if len(e.Report) != 64 || e.Since != nil {
		return errors.New("缺少对应报告")
	}
	if e.Field == "visibility" && (e.Value == "trash" || e.Value == "restore") {
		return nil
	}
	if e.Field == "memo" && utf8.RuneCountInString(e.Value) <= 1000 && strings.TrimSpace(e.Value) == e.Value {
		return nil
	}
	return errors.New("报告操作有误，批注最多 1000 字")
}

// ReplayReportField 接收同一报告同一字段的编辑集合，返回合并投影或非法记录错误。父链只用内容寻址，不依赖墙钟顺序。
func ReplayReportField(rows []ReportEdit) (ReportField, error) {
	p := ReportField{Heads: []string{}, Choices: []ReportEdit{}}
	index := map[string]ReportEdit{}
	used := map[string]bool{}
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			return p, err
		}
		if r.Report != rows[0].Report || r.Field != rows[0].Field {
			return p, errors.New("报告操作不属于同一范围")
		}
		index[r.ID] = r
		for _, id := range r.Parents {
			used[id] = true
		}
	}
	for id := range used {
		if _, ok := index[id]; !ok {
			p.Incomplete = true
		}
	}
	for id := range index {
		if !used[id] {
			p.Heads = append(p.Heads, id)
		}
	}
	slices.Sort(p.Heads)
	for _, id := range p.Heads {
		p.Choices = append(p.Choices, index[id])
	}
	return p, nil
}

// ReportLink 只引用一次选择中看到的报告和可见性修订，不含批注、正文或外发授权。
type ReportLink struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

// Link 接收存档号 id（string），返回对应可见性分支的只读标识，无外部错误。
// 回收后即使再恢复同一份正文，也必须重新选择来源。批注独立变化不会使无关的授权失效。
func (p ReportField) Link(id string) ReportLink {
	return ReportLink{ID: id, Revision: reportDigest(p.Heads)}
}

// Trashed 无参数，返回当前是否应隐藏历史。删除与恢复并发时先保持删除，待用户重新核对并恢复。
func (p ReportField) Trashed() bool {
	if p.Incomplete {
		return true
	}
	for _, c := range p.Choices {
		if c.Value == "trash" {
			return true
		}
	}
	return false
}

// Due 接收当前时间，返回最近结束且在授权期间的日历范围和是否应生成。缺失或冲突时关闭自动操作，不追溯开启之前的完整周期。
func (p ReportField) Due(now time.Time) (ReportScope, bool) {
	if p.Incomplete || len(p.Choices) != 1 || p.Choices[0].Value == "off" {
		return ReportScope{}, false
	}
	r := p.Choices[0]
	start, _, err := r.Since.Bounds()
	if err != nil {
		return ReportScope{}, false
	}
	current, _, prev := ReportBounds(r.Value, now.In(start.Location()))
	if !current.After(start) {
		return ReportScope{}, false
	}
	return ReportScope{Kind: r.Value, Day: Day{Zone: r.Since.Zone, Date: prev.Format(time.DateOnly)}}, true
}
