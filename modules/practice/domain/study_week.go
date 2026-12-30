// 学习周报表只重放学习模块的既有事实。首页数字不生成报告、打卡、评分或新的同步记录。
package domain

import (
	"cmp"
	"slices"
	"time"
)

// WeekCounts 保存原始次数。已核验分母包括有确定结果的辅助作答，不能通过多用提示提高独立完成率。
type WeekCounts struct {
	Seconds  int64 `json:"seconds"`
	Rest     int64 `json:"rest"`
	Finished int   `json:"finished"`
	Attempts int   `json:"attempts"`
	Verified int   `json:"verified"`
	Passed   int   `json:"passed"`
	Recalls  int   `json:"recalls"`
}

// WeekDate 描述规划时区中的一天。近期成果只提供学习记录的稳定引用，由原入口重新核对可见性。
type WeekDate struct {
	WeekCounts
	Date   string       `json:"date"`
	Recent []GoalRecord `json:"recent,omitempty"`
}

// StudyWeek 保存周一到周日的日界，未到的日期只用于标记横轴，不作为已过去的零学习日。
type StudyWeek struct {
	WeekCounts
	Days [7]WeekDate `json:"days"`
}

// WeekView 是首页的双周只读投影。考试或训练历史缺失时只返回暂停原因，不透露答题是否正确。
type WeekView struct {
	RefreshAfter int64       `json:"refresh_after,omitempty"`
	Hold         string      `json:"hold,omitempty"`
	Today        Day         `json:"today"`
	Minimum      int         `json:"minimum"`
	Weeks        []StudyWeek `json:"weeks,omitempty"`
}

// WeekInput 仅接收已授权普通练习的事实。主观题状态由原训练投影按本次快照重放，成绩不由首页重新打分。
type WeekInput struct {
	Sessions []*Session
	Code     []AttemptFact
	Reviews  []int64
	Drills   DrillBoard
}

// WeekHold 接收读取时间 now 和训练投影 board。返回暂停提示和考试到期后的重读时间，正常时返回空值，避免从未同步完整的试卷推断考试已结束。
func WeekHold(now time.Time, board DrillBoard) *WeekView {
	if board.Incomplete {
		return &WeekView{Hold: "训练记录尚未同步完整，暂不展示学习趋势。"}
	}
	if wait := (AdviceContext{Now: now, Drills: board}).examRemaining(); wait > 0 {
		return &WeekView{Hold: "限时考试中，交卷后可查看学习趋势。", RefreshAfter: wait}
	}
	return nil
}

// weekResult 只在本次计算中保留完成时间，用于裁定同一自然日内最近三项的顺序。
type weekResult struct {
	at  int64
	ref GoalRecord
}

// record 接收完成秒数 at、来源类型 kind 和操作号 id，按时间和稳定键保留最近三项，无返回值。非法旧键不影响总数。
func (rows *weekResults) record(at int64, kind, id string) {
	ref := GoalRecord{Kind: kind, ID: id}
	if ref.Validate() != nil {
		return
	}
	*rows = append(*rows, weekResult{at, ref})
	// 比较两项完成记录，返回时间倒序及同秒的确定性顺序，避免跨设备合入顺序影响排序。
	slices.SortFunc(*rows, func(a, b weekResult) int {
		return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(a.ref.Kind, b.ref.Kind), cmp.Compare(a.ref.ID, b.ref.ID))
	})
	if len(*rows) > 3 {
		*rows = (*rows)[:3]
	}
}

// weekResults 限制各日暂存的来源数，不因导入大量历史而复制整批作答。
type weekResults []weekResult

// accumulate 接收同一周内一天的统计 day，累计到本周，无返回值。各日已按真实日界切分，同一秒不跨日重复。
func (c *WeekCounts) accumulate(day WeekCounts) {
	c.Seconds += day.Seconds
	c.Rest += day.Rest
	c.Finished += day.Finished
	c.Attempts += day.Attempts
	c.Verified += day.Verified
	c.Passed += day.Passed
	c.Recalls += day.Recalls
}

// Summarize 接收规划时区下的服务时间 now，返回本周和上一完整周。按原提交号去重，跳过未来记录，无数据库访问。
// 仅对至少五次可核验作答显示比率。该门槛用于首页展示，不参与成绩、掌握度或报告版本计算。
func (in WeekInput) Summarize(now time.Time) WeekView {
	if hold := WeekHold(now, in.Drills); hold != nil {
		return *hold
	}
	out := WeekView{Today: Day{Zone: now.Location().String(), Date: now.Format(time.DateOnly)}, Minimum: 5, Weeks: make([]StudyWeek, 2)}
	start, _, prior := ReportBounds("weekly", now)
	// 客户端按剩余秒数刷新，避免设备时钟、旅行时区或夏令时影响规划日边界。
	_, tomorrow, _ := ReportBounds("daily", now)
	out.RefreshAfter = max(1, tomorrow.Unix()-now.Unix())
	var results [14]weekResults
	var days [14]*WeekDate
	var spans [14][]Span
	// 按本地日期定位作答，不用时间戳差除以 86400，避免夏令时使周日作答串到下一天。
	index := map[string]int{}
	for i := range days {
		day := &out.Weeks[i/7].Days[i%7]
		day.Date = prior.AddDate(0, 0, i).Format(time.DateOnly)
		days[i], index[day.Date] = day, i
	}
	// position 接收事件时间 at，返回双周内日序号和是否可见。未来或过早的事实不会回填到周一。
	position := func(at int64) (int, bool) {
		if at < prior.Unix() || at > now.Unix() {
			return 0, false
		}
		i, ok := index[time.Unix(at, 0).In(start.Location()).Format(time.DateOnly)]
		return i, ok
	}
	// 工作和休息在当天统一求并集。并发设备同一秒在一端学习、另一端休息时，沿用专注页的工作优先规则。
	for _, s := range in.Sessions {
		for _, span := range s.Spans {
			from, to := max(span.From, prior.Unix()), min(span.To, now.Unix())
			if from >= to {
				continue
			}
			first, ok := position(from)
			last, valid := position(to - 1)
			if ok && valid {
				for i := first; i <= last; i++ {
					spans[i] = append(spans[i], span)
				}
			}
		}
		// 手动结束只表示会话完成，不算一次通过。归属与学习报告一致，跨日会话取最后记录的那一秒。
		at := max(s.Started, lastActivity(s)-1)
		if i, ok := position(at); ok && s.Done {
			days[i].Finished++
			results[i].record(at, "session", s.ID)
		}
	}
	for _, at := range in.Reviews {
		if i, ok := position(at); ok {
			days[i].Recalls++
		}
	}
	for _, f := range in.Code {
		i, ok := position(f.At)
		if !ok {
			continue
		}
		days[i].Attempts++
		// 历史自评、纯自定义用例、先提交后验证都缺少原题的有效验证，不能进入分母。
		if f.Assessment == nil || f.Assessment.Run == nil {
			continue
		}
		run := f.Assessment.Run
		if run.Samples <= 0 || run.At <= 0 || run.At > f.At {
			continue
		}
		days[i].Verified++
		if f.Independent() {
			days[i].Passed++
			results[i].record(f.At, "attempt", f.ID)
		}
	}
	// 离线分支可能共享同一作答。先按已交卷分支建立集合，再按作答号计一次，诊断和未交卷反馈不公开。
	finished := map[string]bool{}
	for _, session := range in.Drills.Sessions {
		if session.Current == nil {
			for _, id := range session.Results {
				finished[id] = true
			}
		}
	}
	for id := range finished {
		v := in.Drills.Attempts[id]
		if v == nil || v.Diagnostic {
			continue
		}
		i, ok := position(v.At)
		if !ok {
			continue
		}
		days[i].Attempts++
		// 已判的客观题即便有辅助也有可核验结果。主观题仅采用复核结论，超时、申诉和未决作答暂不进入分母。
		if v.Overtime || v.Status != "passed" && v.Status != "failed" && !(v.Status == "assisted" && !v.Question.Subjective()) {
			continue
		}
		days[i].Verified++
		if v.Status == "passed" && v.Help == 0 && !v.Unsure {
			days[i].Passed++
			results[i].record(v.At, "submission", id)
		}
	}
	for i, day := range days {
		date := prior.AddDate(0, 0, i)
		day.Seconds, day.Rest = measure(spans[i], date.Unix(), min(date.AddDate(0, 0, 1).Unix(), now.Unix()))
		for _, item := range results[i] {
			day.Recent = append(day.Recent, item.ref)
		}
		out.Weeks[i/7].accumulate(day.WeekCounts)
	}
	return out
}
