// 专注接续只重放当前工作区的学习事件。版本与历史定位按需计算，不产生新的同步、备份实体或设备许可。
package domain

// PrepareResume 接收与当前日投影同一份按序排列的事件 events（[]StudyEvent），补充可继续会话的版本、定位和计时区间。
// 无返回值和外部错误。只向已核对工作区的服务端请求提供，给定输入重复执行结果相同，不能用版本号取得任何权限。
func (a Agenda) PrepareResume(events []StudyEvent) {
	type history struct {
		session *Session
		keys    []string
		seen    map[FocusBookmark]bool
	}
	open := make(map[string]*history)
	for _, session := range a.Sessions {
		if session.Done || a.Done[session.Task.ID] {
			continue
		}
		session.Clock = session.ResumeIntervals()
		session.PreviousBookmarks = nil
		open[session.ID] = &history{session: session, keys: []string{"resume-v1", session.Day.ID(), session.ID}}
	}
	// 倒序扫描让相同位置只显示最后一次。事件永久保留，即使最新位置不可用也能由用户主动选回旧版。
	// 摘要仍覆盖全部操作号，包括撤销、回读和迟到的分支，不能只比较最后时间或最大行号。
	for i := len(events) - 1; i >= 0; i-- {
		e := &events[i]
		if e.Point == nil {
			continue
		}
		h := open[e.Point.Session]
		if h == nil || e.Day != h.session.Day {
			continue
		}
		h.keys = append(h.keys, e.ID)
		mark := e.Point.Bookmark
		if mark == nil || h.seen[*mark] || h.session.Bookmark != nil && *h.session.Bookmark == *mark {
			continue
		}
		if h.seen == nil {
			h.seen = make(map[FocusBookmark]bool)
		}
		h.seen[*mark] = true
		h.session.PreviousBookmarks = append(h.session.PreviousBookmarks, *mark)
	}
	for _, h := range open {
		h.session.ResumeVersion = stableKey(h.keys...)
	}
}
