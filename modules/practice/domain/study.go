// 学习日聚合按用户确认的时区和日期划分。计划修订与会话独立追加，重新规划不能删除学习事实。
package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"
)

// Day 是规划日值对象。跨时区旅行不重新解释已确认日期。
type Day struct {
	Zone string `json:"zone"`
	Date string `json:"date"`
}

// Bounds 无参数，按真实本地日界返回左闭右开区间。拒绝宿主专属时区名、无效日期和不存在的本地日期。
func (d Day) Bounds() (time.Time, time.Time, error) {
	if d.Zone == "" || d.Zone == "Local" || len(d.Zone) > 80 {
		return time.Time{}, time.Time{}, errors.New("请选择明确的规划时区")
	}
	loc, err := time.LoadLocation(d.Zone)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("不支持的规划时区")
	}
	start, err := time.ParseInLocation(time.DateOnly, d.Date, loc)
	if err != nil || start.Format(time.DateOnly) != d.Date {
		return time.Time{}, time.Time{}, errors.New("无效的规划日期")
	}
	return start, start.AddDate(0, 0, 1), nil
}

// stableKey 接收若干字符串，返回不受分隔符和设备顺序影响的确定性标识。字符串数组总能编码，无错误。
func stableKey(parts ...string) string {
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ID 无参数，返回当前账户库内的规划日键。时区和日期任一变化即另起一日，无错误。
func (d Day) ID() string { return stableKey("day", d.Zone, d.Date) }

// Task 保存采纳时的显示快照。路线引用属于学习模块，外部资料只保存用户填写的位置描述。
type Task struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Goal    string `json:"goal,omitempty"`
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	Source  string `json:"source,omitempty"`
	Reason  string `json:"reason"`
	Minutes int    `json:"minutes"`
	Locked  bool   `json:"locked"`
}

// TaskID 接收规划日 d，返回来源在该日的唯一槽位键。改名、排序和锁定不会产生重复任务，无错误。
func (t Task) TaskID(d Day) string {
	kind := t.Kind
	// 同一道题由新题变成复习题时沿用当日槽位，防止重算产生第二份任务。
	if kind == "review" {
		kind = "problem"
	}
	return stableKey(d.ID(), kind, t.Goal, t.Ref)
}

// Plan 是一次完整确认，Parent 指向用户看到的上一版。零分钟表示不限时，允许用户显式接受超时。
type Plan struct {
	Dispatch  *Dispatch `json:"dispatch,omitempty"`
	Parent    string    `json:"parent,omitempty"`
	Budget    int       `json:"budget"`
	Items     []Task    `json:"items"`
	Reason    string    `json:"reason"`
	AllowOver bool      `json:"allow_over"`
}

// Focus 保存一次工作会话的初始设置。截止时间从首次开始计算，暂停和切换设备均不能推迟它。
type Focus struct {
	Task    Task   `json:"task"`
	Mode    string `json:"mode"`
	Work    int    `json:"work"`
	Rest    int    `json:"rest"`
	Started int64  `json:"started"`
}

// Span 记录实际观察到的时间段，单位为 Unix 秒。后台仅计入已核对的连续课程播放，设备休眠或媒体中断后的时间不生成区间。
type Span struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
	Rest bool  `json:"rest"`
}

// InkStroke 保留笔划所属操作号与交替排列的横纵坐标，设备像素和手写笔型号不进入投影。
type InkStroke struct {
	ID string `json:"id"`
	XY []int  `json:"xy"`
}

// FocusBookmark 是单个专注会话内的弱引用。只保留学习资料及修订号、行号或文件指纹与毫秒，不携带原文、标题或设备路径。
type FocusBookmark struct {
	Material string `json:"material"`
	Revision string `json:"revision"`
	Line     int    `json:"line,omitempty"`
	Version  string `json:"version,omitempty"`
	AtMS     int64  `json:"at_ms,omitempty"`
}

// Validate 无参数，校验定位的唯一解释，返回格式或范围错误。资料可能稍后才从另一设备到达，重放时不要求父资料存在。
// 文本从第一行开始，媒体从第零毫秒开始；两者互斥，实际范围和版本由打开原件的设备再次核对。
func (b FocusBookmark) Validate() error {
	text := b.Line > 0 && b.Line <= 999999 && b.Version == "" && b.AtMS == 0
	media := b.Line == 0 && mediaVersion(b.Version) && b.AtMS >= 0 && b.AtMS <= 1<<53-1
	if !studyRecordUUID.MatchString(b.Material) || !studyRecordUUID.MatchString(b.Revision) || !(text || media) {
		return errors.New("专注资料的版本或位置无效")
	}
	return nil
}

// Checkpoint 按会话保存停点。空指针表示不修改笔记，显式空字符串表示清除。
type Checkpoint struct {
	Bookmark *FocusBookmark `json:"bookmark,omitempty"`
	// 页面可见区间独立于有效学习和休息。旧版没有该字段，不从笔记或心跳间隔推算停留时长。
	Visible *Span `json:"visible,omitempty"`
	// 每次落笔独立登记；撤销只指向看过的笔划，不能覆盖另一台设备的批注。
	Ink     []int   `json:"ink,omitempty"`
	Erase   string  `json:"erase,omitempty"`
	Session string  `json:"session"`
	Spans   []Span  `json:"spans,omitempty"`
	Note    *string `json:"note,omitempty"`
	Done    bool    `json:"done"`
}

// StudyEvent 的 ID 是客户端操作号，首个日标记使用确定性日键。序号只决定回放顺序，不作为实体身份。
type StudyEvent struct {
	ID    string      `json:"id"`
	Day   Day         `json:"day"`
	Seq   int64       `json:"seq"`
	Plan  *Plan       `json:"plan,omitempty"`
	Focus *Focus      `json:"focus,omitempty"`
	Point *Checkpoint `json:"point,omitempty"`
}

// Kind 无参数，返回唯一同步类型。多种操作混装在 Validate 中拒绝，不会部分写入。
func (e StudyEvent) Kind() string {
	switch {
	case e.Plan != nil:
		return "plan_revision"
	case e.Focus != nil:
		return "session"
	case e.Point != nil:
		return "resume"
	}
	return "study_day"
}

// validateTask 接收任务 t 和所属日 d，返回类型、标识或内容错误。锁定只能改变安排，不能将任务转换为评分。
func validateTask(t Task, d Day) error {
	if t.ID != t.TaskID(d) || t.Ref == "" || len(t.Ref) > 512 || strings.TrimSpace(t.Title) == "" || len(t.Title) > 4096 || len(t.Source) > 8192 || len(t.Reason) > 2048 || t.Minutes < 1 || t.Minutes > 1440 {
		return errors.New("学习任务标识、内容或预计时间无效")
	}
	switch t.Kind {
	case "route", "recall":
		if t.Goal == "" {
			return errors.New("路线任务缺少目标")
		}
	case "problem", "review", "cards", "manual":
		if t.Goal != "" {
			return errors.New("任务来源与目标不一致")
		}
	default:
		return errors.New("未知学习任务类型")
	}
	return nil
}

// Validate 无参数，返回协议或业务错误。只验证事件自身，允许同步时先到停点后到会话。
func (e StudyEvent) Validate() error {
	if _, _, err := e.Day.Bounds(); err != nil {
		return err
	}
	if e.Kind() == "study_day" {
		if e.Seq != 0 || e.ID != e.Day.ID() {
			return errors.New("规划日标识不一致")
		}
		return nil
	}
	if e.Seq < 1 || e.Seq > 1<<52 || e.ID == "" || len(e.ID) > 128 {
		return errors.New("学习操作标识或序号无效")
	}
	if p := e.Plan; p != nil {
		if p.Dispatch != nil {
			if err := p.Dispatch.Validate(); err != nil {
				return err
			}
		}
		if p.Items == nil || e.Focus != nil || e.Point != nil || len(p.Items) > 128 || p.Budget < 0 || p.Budget > 1440 || len(p.Reason) > 512 || p.Parent == e.ID {
			return errors.New("计划预算、任务数或修订格式无效")
		}
		seen := map[string]bool{}
		for _, t := range p.Items {
			if err := validateTask(t, e.Day); err != nil {
				return err
			}
			if seen[t.ID] {
				return errors.New("同一任务不能重复安排")
			}
			seen[t.ID] = true
		}
	} else if f := e.Focus; f != nil {
		if e.Point != nil || f.Started <= 0 || f.Work < 1 || f.Work > 1440 || f.Rest < 1 || f.Rest > 60 || !validFocusMode(f.Mode) {
			return errors.New("专注模式或时长无效")
		}
		return validateTask(f.Task, e.Day)
	} else {
		p := e.Point
		if p.Session == "" || p.Session == e.ID || len(p.Spans) > 128 || p.Note != nil && len(*p.Note) > 16384 {
			return errors.New("停点或笔记无效，笔记最多 16 KB")
		}
		if p.Bookmark != nil {
			if err := p.Bookmark.Validate(); err != nil {
				return err
			}
		}
		// 画布固定为 1000 × 500，限制点数避免离线重放生成无界路径，新增、撤销不可混在同一个操作。
		if len(p.Ink) > 2048 || len(p.Ink)%2 != 0 || len(p.Erase) > 128 || p.Erase == e.ID || (p.Erase != "" && len(p.Ink) > 0) {
			return errors.New("手写批注或撤销编号无效")
		}
		for i, v := range p.Ink {
			if v < 0 || v > 1000 || i%2 == 1 && v > 500 {
				return errors.New("手写批注超出画布")
			}
		}
		if v := p.Visible; v != nil && (v.Rest || v.From <= 0 || v.To <= v.From || v.To-v.From > 86400) {
			return errors.New("前台停留区间无效")
		}
		for _, s := range p.Spans {
			if s.From <= 0 || s.To <= s.From || s.To-s.From > 86400 {
				return errors.New("专注区间无效")
			}
		}
	}
	return nil
}

// Session 为可恢复的会话投影。有效时长由事件重建，停点按会话保留，不能用最远进度覆盖回读位置。
type Session struct {
	Bookmark *FocusBookmark `json:"bookmark,omitempty"`
	// 只在受保护的续学响应中按需组装，不进入原始同步事件和报告。
	Clock             *ResumeClock    `json:"clock,omitempty"`
	ResumeVersion     string          `json:"resume_version,omitempty"`
	PreviousBookmarks []FocusBookmark `json:"previous_bookmarks,omitempty"`
	VisibleSeconds    int64           `json:"visible_seconds,omitempty"`
	visible           []Span
	Ink               []InkStroke `json:"ink,omitempty"`
	Focus
	ID      string   `json:"id"`
	Day     Day      `json:"day"`
	Note    string   `json:"note"`
	Notes   []string `json:"notes,omitempty"`
	Done    bool     `json:"done"`
	Seconds int64    `json:"seconds"`
	Break   int64    `json:"break"`
	Last    int64    `json:"last"`
	Spans   []Span   `json:"-"`
}

// Agenda 是单日可重建投影。History 只保存计划修订，所有会话单独统计，避免调整计划影响已完成记录。
type Agenda struct {
	// 最近有效学习区间的结束秒独立于原会话归属日期，防止续学完成后又被推荐恢复过期计划。仅供本次投影判断。
	lastStudyEnd  int64
	Day           Day                `json:"day"`
	Plan          *Plan              `json:"plan"`
	Version       string             `json:"version"`
	History       []StudyEvent       `json:"history"`
	Sessions      []*Session         `json:"sessions"`
	Done          map[string]bool    `json:"done"`
	Started       map[string]bool    `json:"started"`
	TaskSeconds   map[string]int64   `json:"task_seconds"`
	Seconds       int64              `json:"seconds"`
	Break         int64              `json:"break"`
	Merged        bool               `json:"merged"`
	FinishedNodes map[[2]string]bool `json:"-"`
	Allocated     map[string]int64   `json:"-"`
}

// measure 接收区间、统计起止秒，返回去重学习与休息秒数。边界扫描优先计入学习，重叠设备不会产生双倍时长。
func measure(spans []Span, start, end int64) (int64, int64) {
	type edge struct {
		at         int64
		work, rest int
	}
	edges := make([]edge, 0, len(spans)*2)
	for _, s := range spans {
		a, b := max(start, s.From), min(end, s.To)
		if a >= b {
			continue
		}
		w, r := 1, 0
		if s.Rest {
			w, r = 0, 1
		}
		edges = append(edges, edge{a, w, r}, edge{b, -w, -r})
	}
	// 同秒的出入顺序不影响长度，相邻边界之间最多记一次。
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Compare(a.at, b.at) })
	var work, rest, last int64
	active, paused := 0, 0
	for _, e := range edges {
		if active > 0 {
			work += e.at - last
		} else if paused > 0 {
			rest += e.at - last
		}
		active += e.work
		paused += e.rest
		last = e.at
	}
	return work, rest
}

// mergeConcurrent 接收两个并发采纳的计划，返回稳定去重后的安排。优先保留原任务位置，新增任务按修订顺序追加，锁定取并集。
func mergeConcurrent(old, next Plan) Plan {
	out := old
	// 并发授权不存在隐含的先后关系，必须让用户重新确认后才能继续自动调整。
	out.Dispatch = &Dispatch{Mode: "manual"}
	out.Items = slices.Clone(old.Items)
	positions := map[string]int{}
	for i, t := range out.Items {
		positions[t.ID] = i
	}
	for _, t := range next.Items {
		if i, ok := positions[t.ID]; ok {
			out.Items[i].Locked = out.Items[i].Locked || t.Locked
			continue
		}
		out.Items = append(out.Items, t)
	}
	return out
}

// ReplayStudy 接收规划日 d 与按逻辑序号和操作号排序的完整事件，返回计划、可接续位置及统计或时区错误。
// 分两遍解析会话，网络乱序不能丢失子项。已开始和已完成的任务始终保留，不将手动完成推导为考试成绩。
func ReplayStudy(d Day, events []StudyEvent) (Agenda, error) {
	return replayAgenda(d, events, false)
}

// ReportSessions 接收规划日与全量学习事件，返回跨日期会话或时区错误。复用计时、合并和停点规则，完成的旧会话也参与统计。
func ReportSessions(d Day, events []StudyEvent) ([]*Session, error) {
	a, err := replayAgenda(d, events, true)
	return a.Sessions, err
}

// replayAgenda 接收规划日、已排序事件与是否保留全部会话，返回重放后的学习日或日期错误。先收集起点，再按引用合并每个停点。
func replayAgenda(d Day, events []StudyEvent, all bool) (Agenda, error) {
	a := Agenda{Day: d, Done: map[string]bool{}, Started: map[string]bool{}, FinishedNodes: map[[2]string]bool{}, Allocated: map[string]int64{}, Sessions: []*Session{}, History: []StudyEvent{}}
	start, end, err := d.Bounds()
	if err != nil {
		return a, err
	}
	byID := map[string]*Session{}
	// 先收集撤销目标。按会话、规划日与原操作号共同限定范围，乱序收到撤销也不能复活已擦除笔划。
	type inkRef struct {
		day         Day
		session, id string
	}
	erased := map[inkRef]bool{}
	for _, e := range events {
		if p := e.Point; p != nil && p.Erase != "" {
			erased[inkRef{e.Day, p.Session, p.Erase}] = true
		}
		if e.Plan != nil {
			for _, t := range e.Plan.Items {
				if t.Goal != "" {
					a.Allocated[t.Goal] = e.Seq
				}
			}
			if e.Day != d {
				continue
			}
			p := *e.Plan
			p.Items = slices.Clone(p.Items)
			a.Merged = a.Plan != nil && p.Parent != a.Version
			if a.Merged {
				p = mergeConcurrent(*a.Plan, p)
			}
			a.History = append(a.History, e)
			a.Plan = &p
			// 基线包含所有可见修订。迟到的离线分支即使排在末版之前，也必须触发重新比较。
			a.Version = stableKey(a.Version, e.ID)
		}
		if e.Focus != nil {
			s := &Session{Focus: *e.Focus, ID: e.ID, Day: e.Day, Last: e.Seq}
			byID[e.ID] = s
			a.Sessions = append(a.Sessions, s)
		}
	}
	for _, e := range events {
		if e.Point == nil {
			continue
		}
		p := e.Point
		s := byID[p.Session]
		if s == nil || s.Day != e.Day {
			continue
		}
		// 使用事件顺序而非最大行号或时间。后续计时、笔记与另一会话的回读都不能挪动此处。
		if p.Bookmark != nil {
			s.Bookmark = p.Bookmark
		}
		if len(p.Ink) > 0 && !erased[inkRef{e.Day, p.Session, e.ID}] {
			s.Ink = append(s.Ink, InkStroke{ID: e.ID, XY: p.Ink})
		}
		if p.Note != nil {
			// 离线设备可能同时写下不同停点。保留旧内容供核对，最新操作仅决定续学默认显示。
			if s.Note != "" && s.Note != *p.Note {
				s.Notes = append(s.Notes, s.Note)
			}
			s.Note = *p.Note
		}
		if p.Visible != nil {
			s.visible = append(s.visible, *p.Visible)
		}
		s.Done = s.Done || p.Done
		s.Last = e.Seq
		for _, v := range p.Spans {
			v.From = max(v.From, s.Started)
			if s.Mode == "timed" {
				v.To = min(v.To, s.Started+int64(s.Work)*60)
			}
			if v.To > v.From {
				s.Spans = append(s.Spans, v)
				if !v.Rest {
					a.lastStudyEnd = max(a.lastStudyEnd, v.To)
				}
			}
		}
	}
	var spans []Span
	byTask := map[string][]Span{}
	a.TaskSeconds = map[string]int64{}
	for _, s := range a.Sessions {
		t := s.Task
		// 前台暂停仍计停留，后台实际播放只计有效学习。各自求区间并集，不相加、不互相抵扣。
		s.VisibleSeconds, _ = measure(s.visible, s.Started, 1<<62)
		s.Seconds, s.Break = measure(s.Spans, s.Started, 1<<62)
		if s.Day.Zone == d.Zone {
			spans = append(spans, s.Spans...)
		}
		if s.Done && t.Kind == "route" {
			a.FinishedNodes[[2]string{t.Goal, t.Ref}] = true
		}
		if s.Day != d {
			continue
		}
		byTask[t.ID] = append(byTask[t.ID], s.Spans...)
		a.Started[t.ID] = true
		a.Done[t.ID] = a.Done[t.ID] || s.Done
		if a.Plan != nil && !slices.ContainsFunc(a.Plan.Items, func(item Task) bool { return item.ID == t.ID }) {
			a.Plan.Items = append(a.Plan.Items, t)
		}
	}
	// 任务时长也在服务端去重，避免预览按多个设备简单求和而少算剩余预算。
	for task, intervals := range byTask {
		a.TaskSeconds[task], _ = measure(intervals, 0, 1<<62)
	}
	a.Seconds, a.Break = measure(spans, start.Unix(), end.Unix())
	// 只展示当天及跨日未完成的停点。完成的历史会话仍参与路线与统计重算。
	a.Sessions = slices.DeleteFunc(a.Sessions, func(s *Session) bool { return !all && s.Day != d && s.Done })
	slices.SortStableFunc(a.Sessions, func(l, r *Session) int { return cmp.Compare(r.Last, l.Last) })
	return a, nil
}

// Cost 接收任务列表，返回实际学习加未完成预计时间（分钟）。进行中部分仅扣一次，休息时间不消耗学习预算。
func (a Agenda) Cost(items []Task) int {
	left := int((a.Seconds + 59) / 60)
	for _, t := range items {
		if a.Done[t.ID] {
			continue
		}
		used := a.TaskSeconds[t.ID]
		left += max(0, t.Minutes-int(used/60))
	}
	return left
}

// Confirm 接收拟采纳的计划 p，返回过期、遗漏固定项或超支错误。解锁与删除分两次确认，防止重排误删锁定任务。
func (a Agenda) Confirm(p Plan) error {
	if p.Parent != a.Version {
		return errors.New("计划已在其他设备更新，请刷新后比较")
	}
	if a.Plan != nil {
		position := 0
		for _, t := range a.Plan.Items {
			if !t.Locked && !a.Started[t.ID] {
				continue
			}
			// 移除前面的可选项时允许自然前移，受保护项之间的相对顺序必须不变。
			for position < len(p.Items) && p.Items[position].ID != t.ID {
				position++
			}
			if position >= len(p.Items) {
				return errors.New("请保留锁定和已开始任务的位置")
			}
			check := p.Items[position]
			position++
			check.Locked = t.Locked
			if check != t {
				return errors.New("已固定任务的内容不能更改")
			}
		}
	}
	if over := a.Cost(p.Items) - p.Budget; p.Budget > 0 && over > 0 && !p.AllowOver {
		return fmt.Errorf("超出预算 %d 分钟，请调整或明确允许超时", over)
	}
	return nil
}

// normalize 接收服务端开始秒数，补全手填任务的稳定键和会话时间。无返回值，不接受客户端回填的开始时间。
func (e *StudyEvent) normalize(start int64) {
	// 仅修改笔记时前端提交空数组，数据库按 omitempty 省略空区间。两者必须匹配同一回执，
	// 否则断线后重发会把已经成功的笔记误判为内容冲突。复制停点以免修改重放历史中的指针。
	if e.Point != nil && len(e.Point.Spans) == 0 {
		point := *e.Point
		point.Spans = nil
		e.Point = &point
	}
	if e.Focus != nil {
		e.Focus.Started = start
	}
	if e.Plan != nil {
		for i, t := range e.Plan.Items {
			if t.Kind == "manual" && t.ID == "" {
				e.Plan.Items[i].ID = t.TaskID(e.Day)
			}
		}
	}
}

// CheckRetry 接收相同操作号的已有事件 past，返回内容冲突错误。忽略服务端分配的序号和时间，不能修改已提交的事实。
func (e StudyEvent) CheckRetry(past StudyEvent) error {
	e.Seq = past.Seq
	if past.Focus != nil {
		e.normalize(past.Focus.Started)
	} else {
		e.normalize(0)
	}
	if !reflect.DeepEqual(e, past) {
		return errors.New("操作号已使用，请重新确认")
	}
	return nil
}

// Prepare 接收当天投影 a 和可信时间 now，返回校验错误。只有已采纳的任务才能开始，隔日只允许继续原会话。
func (e *StudyEvent) Prepare(a Agenda, now time.Time) error {
	e.normalize(now.Unix())
	if err := e.Validate(); err != nil {
		return err
	}
	start, end, err := e.Day.Bounds()
	if err != nil {
		return err
	}
	if e.Point == nil && (now.Before(start) || !now.Before(end)) {
		return errors.New("规划日已变化，请刷新后重新确认")
	}
	if e.Plan != nil {
		return a.Confirm(*e.Plan)
	}
	if e.Focus != nil {
		t := e.Focus.Task
		if a.Plan == nil || !slices.Contains(a.Plan.Items, t) || a.Done[t.ID] {
			return errors.New("任务已完成或计划已变更，请刷新")
		}
		return nil
	}
	for _, s := range a.Sessions {
		if s.ID != e.Point.Session || s.Day != e.Day {
			continue
		}
		if v := e.Point.Visible; v != nil && (v.From < s.Started || v.To > now.Unix()+2) {
			return errors.New("前台停留超出会话范围，请核对设备时间")
		}
		for _, v := range e.Point.Spans {
			if v.From < s.Started || v.To > now.Unix()+2 {
				return errors.New("计时超出会话范围，请核对设备时间")
			}
		}
		return nil
	}
	return errors.New("找不到对应的学习会话，请先同步")
}

// validFocusMode 接收专注模式字符串，返回该模式能否用于新会话，未知值返回假，不产生错误。
// 目标可省略偏好，新建专注时仍必须明确记录实际采用的模式，接续时不重新套用目标设置。
func validFocusMode(mode string) bool {
	return slices.Contains([]string{"free", "pomodoro", "timed", "deep"}, mode)
}
