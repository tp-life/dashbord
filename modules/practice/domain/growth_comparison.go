// 成长档案按活动类型与版本分组。移除前只核对比较端点，不读写用户作答正文，不为派生结果增加同步实体。
package domain

// ComparisonImpact 表示一个可比较组发生的端点变化。公开标题、类型、日期与条数，内部摘要仅用于确认时识别同日不同版本。
type ComparisonImpact struct {
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	Before        int    `json:"before"`
	After         int    `json:"after"`
	First         string `json:"first,omitempty"`
	Latest        string `json:"latest,omitempty"`
	FirstChanged  bool   `json:"first_changed,omitempty"`
	LatestChanged bool   `json:"latest_changed,omitempty"`
	Binding       string `json:"-"`
}

// ComparisonImpacts 接收选中的档案行 selected（[]GrowthRow），返回全部档案中首末内容会改变或不再可比的组，无外部错误。
// 时间线已按时间与稳定操作号从近到远排列，不能按日期重新排序。只看当前页会遗漏另一页的替补端点，因而使用完整投影。
func (a GrowthArchive) ComparisonImpacts(selected []GrowthRow) []ComparisonImpact {
	// endpoints 仅跟踪本次涉及的组。首末端点各存一个匿名键，避免在预览中复制代码、笔记和训练答案。
	type endpoints struct {
		impact                                   ComparisonImpact
		oldFirst, oldLatest, newFirst, newLatest string
	}
	affected := map[string]*endpoints{}
	removed := map[string]bool{}
	for _, r := range selected {
		if r.Group != "" {
			affected[r.Group] = &endpoints{}
			removed[r.Key] = true
		}
	}
	var order []*endpoints
	for _, r := range a.Rows {
		e := affected[r.Group]
		if e == nil {
			continue
		}
		if e.impact.Before == 0 {
			e.impact.Kind, e.impact.Title = r.Kind, r.Title
			e.oldLatest = r.Key
			order = append(order, e)
		}
		e.oldFirst = r.Key
		e.impact.Before++
		if removed[r.Key] {
			continue
		}
		if e.impact.After == 0 {
			e.newLatest, e.impact.Latest = r.Key, r.Date
		}
		e.newFirst, e.impact.First = r.Key, r.Date
		e.impact.After++
	}
	result := []ComparisonImpact{}
	for _, e := range order {
		// 单条记录原本就不能对比。仅移除组内中间记录时，计数变化由汇总展示，首末对比仍然成立。
		if e.impact.Before < 2 || e.oldFirst == e.newFirst && e.oldLatest == e.newLatest {
			continue
		}
		e.impact.FirstChanged = e.oldFirst != e.newFirst
		e.impact.LatestChanged = e.oldLatest != e.newLatest
		e.impact.Binding = stableKey("growth-compare-v1", e.oldFirst, e.oldLatest, e.newFirst, e.newLatest)
		result = append(result, e.impact)
	}
	return result
}
