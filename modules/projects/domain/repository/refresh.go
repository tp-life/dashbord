// 仓库巡检仅根据本机快照和项目属性决策，不访问文件系统、网络或数据库。
package repository

import "time"

// Activity 表示排队时可用的活跃度证据。首次、异常和未提交工作需要较快反馈。
type Activity struct {
	Pinned, Dirty, Failed      bool
	Checked, Edited, Committed time.Time
}

// Periods 接收 now（time.Time，本轮统一时刻），返回巡检等待的基础周期数，无错误。
// 近期编辑或提交与手动置顶同级。没有活跃信号的仓库仍每四轮检查一次，避免长期看不到外部提交。
func (a Activity) Periods(now time.Time) int {
	recent := now.Add(-7 * 24 * time.Hour)
	if a.Checked.IsZero() || a.Pinned || a.Dirty || a.Failed || a.Edited.After(recent) || a.Committed.After(recent) {
		return 1
	}
	return 4
}

// Due 接收 now（time.Time，当前时刻）及 interval（time.Duration，后台基础间隔），返回是否到期，无错误。
// 关闭优先于首次检查。系统时间回拨时允许重建快照，不能让未来时间戳永久抑制刷新。
func (a Activity) Due(now time.Time, interval time.Duration) bool {
	if interval <= 0 {
		return false
	}
	return a.Checked.IsZero() || now.Before(a.Checked) || now.Sub(a.Checked) >= interval*time.Duration(a.Periods(now))
}
