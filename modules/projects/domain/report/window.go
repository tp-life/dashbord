// Package report 定义项目复盘期间与任务统计口径。报告是一次性投影，只有人工确认的文档由笔记所有者保存。
package report

import (
	"errors"
	"time"
)

// Window 的结束时刻不属于统计范围。名称仅用于生成报告标题，不能作为任务筛选依据。
type Window struct {
	Name     string
	From, To time.Time
}

// Period 接收 kind（周期类型）、day（所选日期或迭代开始日期）、last（迭代末日）与 zone（IANA 时区）。
// 返回自然日、周一开始的自然周、自然月或指定区间，时区缺失、越界和逆序均报错，不默认使用服务器日期。
func Period(kind, day, last, zone string) (Window, error) {
	var period Window
	name := map[string]string{"day": "日报", "week": "周报", "month": "月报", "iteration": "迭代报告", "release": "版本报告", "incident": "故障复盘", "archive": "归档报告"}[kind]
	if name == "" || zone == "" || zone == "Local" {
		return period, errors.New("请选择报告类型与时区")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return period, errors.New("报告时区不可用")
	}
	from, err := time.ParseInLocation(time.DateOnly, day, loc)
	if err != nil || from.Year() < 1 {
		return period, errors.New("报告日期无效")
	}
	// 按当地日历取边界。跨夏令时的一天可能不是 24 小时，不能用固定时长推算下一天。
	to := from.AddDate(0, 0, 1)
	switch kind {
	case "week":
		from = from.AddDate(0, 0, -(int(from.Weekday())+6)%7)
		to = from.AddDate(0, 0, 7)
	case "month":
		from = from.AddDate(0, 0, 1-from.Day())
		to = from.AddDate(0, 1, 0)
	case "iteration", "release", "incident", "archive":
		end, err := time.ParseInLocation(time.DateOnly, last, loc)
		if err != nil || end.Before(from) {
			return period, errors.New("结束日期不得早于开始日期")
		}
		to = end.AddDate(0, 0, 1)
	}
	if from.Year() < 1 || to.Year() > 9999 || !from.Before(to) {
		return period, errors.New("报告区间越界")
	}
	return Window{Name: name, From: from, To: to}, nil
}

// Task 是报告所需的最小事实，不接收排程分钟、估算、日志和个人日程，避免推算虚假的实际投入。
type Task struct {
	ID, Title, Status, EndReason string
	Number                       int
	Created                      time.Time
	Done                         *time.Time
	Blocked, Waiting             bool
	// 计划结束日是甘特图的自然日，截止约束独立存储。未设置的目标不推算、不互相回填。
	PlanEnd string
	Due     *time.Time
	AllDay  bool
}

// Summary 区分区间内事实与生成时仍在跟进的任务。被取消或重复关闭的任务不计交付。
type Summary struct {
	Created                  int
	Delivered, Open, Blocked []Task
}

// Summarize 接收 tasks（当前授权范围的任务集合），返回按稳定标识去重的统计，无异常。
// 旧期间不能从当前状态反推当时积压，未完成部分只描述今天仍开启且在截止时刻前创建的任务。
func (w Window) Summarize(tasks []Task) Summary {
	var out Summary
	seen := map[string]bool{}
	for _, task := range tasks {
		if task.ID == "" || seen[task.ID] || !task.Created.Before(w.To) {
			continue
		}
		seen[task.ID] = true
		if !task.Created.Before(w.From) {
			out.Created++
		}
		if task.Status == "done" {
			if w.delivered(task) {
				out.Delivered = append(out.Delivered, task)
			}
			continue
		}
		if task.Blocked || task.Waiting {
			out.Blocked = append(out.Blocked, task)
		} else {
			out.Open = append(out.Open, task)
		}
	}
	return out
}
