// 迭代是项目计划内独立的时间范围。里程碑验收与迭代关闭彼此独立，日期按自然日而非运行设备时区计算。
package iteration

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Window 保存日历周期和含首尾的日期。周和双周由所选首日开始，月度按整自然月。
type Window struct {
	Cadence string `json:"cadence"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

// Period 接收 cadence（周期名）、start、end（ISO 日期），返回规范时间范围或日期错误。
// 固定周期由领域计算结束日，避免两端遇到闰日或夏令时时相差一天。自定义周期必须显式指定尾日。
func Period(cadence, start, end string) (Window, error) {
	first, err := time.Parse(time.DateOnly, start)
	if err != nil || first.Year() < 1 {
		return Window{}, errors.New("请填写有效的迭代开始日期")
	}
	var last time.Time
	switch cadence {
	case "week":
		last = first.AddDate(0, 0, 6)
	case "fortnight":
		last = first.AddDate(0, 0, 13)
	case "month":
		if first.Day() != 1 {
			return Window{}, errors.New("月度迭代请从每月一日开始")
		}
		last = first.AddDate(0, 1, -1)
	case "custom":
		last, err = time.Parse(time.DateOnly, end)
	default:
		return Window{}, errors.New("请选择单周、双周、月度或自定义周期")
	}
	if err != nil || last.Before(first) || last.Year() > 9999 {
		return Window{}, errors.New("迭代结束日期无效或早于开始日期")
	}
	return Window{Cadence: cadence, Start: start, End: last.Format(time.DateOnly)}, nil
}

// Next 无参数，返回无间隙的下一期或日期越界错误。自定义周期按本期天数延续，不能用时间差推算跨月的自然月长度。
func (w Window) Next() (Window, error) {
	normalized, err := Period(w.Cadence, w.Start, w.End)
	if err != nil || normalized != w {
		return Window{}, errors.New("原迭代日期不完整")
	}
	start, _ := time.Parse(time.DateOnly, w.Start)
	end, _ := time.Parse(time.DateOnly, w.End)
	first := end.AddDate(0, 0, 1)
	days := (end.Unix() - start.Unix()) / 86400
	return Period(w.Cadence, first.Format(time.DateOnly), first.AddDate(0, 0, int(days)).Format(time.DateOnly))
}

// Content 是开放迭代可编辑的完整内容，关闭后仅可查看和回收。
type Content struct {
	Title string `json:"title"`
	Window
}

// Validate 无参数，返回标题或周期不符合规范的错误。同步和恢复不得擅自修正远端保存的结束日。
func (c Content) Validate() error {
	if c.Title == "" || strings.TrimSpace(c.Title) != c.Title || utf8.RuneCountInString(c.Title) > 300 {
		return errors.New("请填写不超过 300 个字符的迭代名称")
	}
	w, err := Period(c.Cadence, c.Start, c.End)
	if err != nil {
		return err
	}
	if w != c.Window {
		return errors.New("迭代周期与起止日期不一致")
	}
	return nil
}

// Result 按任务标识记录关闭时的逐项决定。只引用任务和后继迭代，不复制任务内容或本机编辑时间。
type Result struct {
	NextID    string            `json:"next_id,omitempty"`
	Decisions map[string]string `json:"decisions"`
}

// Validate 接收 id（原迭代标识），返回未知结转方式、缺失决议或无效后继错误。空映射明确表示没有未完成项。
func (r *Result) Validate(id string) error {
	if r == nil {
		return nil
	}
	if r.Decisions == nil {
		return errors.New("缺少迭代结束清单")
	}
	needsNext := false
	for task, choice := range r.Decisions {
		if task == "" || strings.TrimSpace(task) != task || len(task) > 256 {
			return errors.New("结转任务标识无效")
		}
		switch choice {
		case "next":
			needsNext = true
		case "backlog", "keep":
		default:
			return errors.New("请为每项未完成任务选择去向")
		}
	}
	if needsNext != (r.NextID != "") || r.NextID == id || len(r.NextID) > 256 || strings.TrimSpace(r.NextID) != r.NextID {
		return errors.New("请核对后继迭代")
	}
	return nil
}

// Close 接收 id（当前迭代）、open（事务中的未完成任务 ID）及 result（逐项决议）。
// 返回真正需要更改归属的任务与目标，空串表示退回待规划。缺少一项或夹带额外任务均拒绝，不得按默认值批量结转。
func Close(id string, open []string, result Result) (map[string]string, error) {
	if err := result.Validate(id); err != nil {
		return nil, err
	}
	if len(open) != len(result.Decisions) {
		return nil, errors.New("未完成任务数量已变化，请重新预览")
	}
	moves := map[string]string{}
	for _, task := range open {
		switch result.Decisions[task] {
		case "next":
			moves[task] = result.NextID
		case "backlog":
			moves[task] = ""
		case "keep":
		default:
			return nil, errors.New("未完成任务清单不一致，请逐项选择去向")
		}
	}
	return moves, nil
}
