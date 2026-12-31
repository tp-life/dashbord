// 项目侧日程适配器只传递任务版本所对应的排程约束。时间块、规划时区和每日预算均由能力提供方管理。
package projects

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
)

// 这些能力分别授权，缺少任一项都不影响项目任务的本地保存。
const (
	todayPreview = "schedule.preview_ref.v2"
	todayConfirm = "schedule.plan_ref.v2"
	todayPending = "schedule.pending_refs.v1"
	todayRelease = "schedule.release_refs.v1"
)

// todaySlot 使用绝对时刻，跨时区显示时仍能按同一时间段重新确认。
type todaySlot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// todayRequest 的任务引用、标题和边界仅从仓储构造，浏览器不能覆盖。
type todayRequest struct {
	Ref       string      `json:"ref"`
	Title     string      `json:"title,omitempty"`
	Minutes   int         `json:"minutes"`
	Earliest  time.Time   `json:"earliest"`
	Due       time.Time   `json:"due"`
	DueDay    string      `json:"due_day,omitempty"`
	Auto      bool        `json:"auto"`
	Operation string      `json:"operation,omitempty"`
	Selected  []todaySlot `json:"selected,omitempty"`

	// 仅确认时携带项目仓储刚核实的任务版本。另一窗口可能在日程真正写入前完成任务。
	SourceVersion *time.Time `json:"source_version,omitempty"`
}

// todayReply 是项目端所需的最小投影。其他占用的标题和外部信息不经过本接口。
type todayReply struct {
	Ref       string      `json:"ref"`
	Date      string      `json:"date"`
	Zone      string      `json:"zone"`
	Operation string      `json:"operation"`
	Existing  []todaySlot `json:"existing"`
	Free      []todaySlot `json:"free"`
	Suggested []todaySlot `json:"suggested"`
	Remaining int         `json:"remaining"`
	Capacity  int         `json:"capacity"`
	Buffer    int         `json:"buffer"`
	MinBlock  int         `json:"min_block"`
	MaxBlock  int         `json:"max_block"`
	Saved     bool        `json:"saved"`
}

// covers 接收 selected（用户确认的全部时间段），返回回执是否逐一包含原决定，无数据库访问。
// 同一任务可能还有此前的安排，不能只比较总数。按绝对时刻消除不同设备的时区偏移，重复时段不能抵扣另一块。
func (out todayReply) covers(selected []todaySlot) bool {
	remaining := make(map[todaySlot]bool, len(selected))
	for _, slot := range selected {
		key := todaySlot{Start: slot.Start.UTC(), End: slot.End.UTC()}
		if !key.End.After(key.Start) || remaining[key] {
			return false
		}
		remaining[key] = true
	}
	for _, slot := range out.Existing {
		delete(remaining, todaySlot{Start: slot.Start.UTC(), End: slot.End.UTC()})
	}
	return len(remaining) == 0
}

// handleToday 接收 w（响应流）、r（任务标识、项目和版本、自动建议开关及可选确认），无返回值。
// 每次请求重新读取任务及依赖图，过期、阻塞或归档返回冲突。跨模块请求不持有项目数据库锁。
func (m *Module) handleToday(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in struct {
		Project   string      `json:"project_id"`
		Version   time.Time   `json:"expected_updated_at"`
		Auto      bool        `json:"auto"`
		Operation string      `json:"operation"`
		Selected  []todaySlot `json:"selected"`
	}
	if !decode(w, r, &in) {
		return
	}
	confirm := in.Operation != ""
	if confirm != (len(in.Selected) > 0) || len(in.Selected) > 1440 {
		writeErr(w, http.StatusBadRequest, errors.New("确认时需要原预览和所选时间块"))
		return
	}
	t, err := m.st.taskSnapshot(r.Context(), chi.URLParam(r, "tid"), false)
	if err != nil {
		storeErr(w, err)
		return
	}
	if in.Project != t.ProjectID || in.Version.IsZero() || !t.UpdatedAt.Equal(in.Version) {
		storeErr(w, errTaskConflict)
		return
	}
	if !t.Schedulable {
		writeErr(w, http.StatusConflict, errors.New("请核对项目归档、任务状态和前置依赖后再安排"))
		return
	}
	req := todayRequest{Ref: t.ID, Auto: in.Auto, Operation: in.Operation, Selected: in.Selected}
	if timing := t.details().Timing; timing != nil {
		req.Minutes = timing.Minutes
		if timing.Earliest != "" {
			req.Earliest, err = time.Parse(time.RFC3339Nano, timing.Earliest)
			if err != nil {
				writeErr(w, http.StatusConflict, errors.New("请重新设置最早开始时间"))
				return
			}
		}
	}
	if t.DueAt != nil {
		// 全天截止按项目日期传递，日程按自己的规划时区计算次日零点，夏令时日不固定加二十四小时。
		if t.AllDay {
			req.DueDay = t.DueAt.In(m.Loc).Format(time.DateOnly)
		} else {
			req.Due = *t.DueAt
		}
	}
	if m.Broker == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("日程暂不可用，仍可编辑项目任务"))
		return
	}
	capability := todayPreview
	if confirm {
		capability = todayConfirm
		req.Title = t.Title
		req.SourceVersion = &t.UpdatedAt
	}
	// 超时可能发生在提交之后。保留预览供用户核对，禁止自动重发写入。
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out, err := broker.Invoke[todayRequest, todayReply](ctx, m.Broker, m.ID(), capability, req)
	if errors.Is(err, broker.ErrCapabilityDenied) {
		writeErr(w, http.StatusForbidden, errors.New("日程未授权此操作"))
		return
	}
	if err != nil || out.Ref != t.ID || out.Saved != confirm || out.Date == "" || out.Operation == "" || (confirm && !out.covers(in.Selected)) {
		if confirm && !errors.Is(err, broker.ErrCapabilityUnavailable) {
			writeErr(w, http.StatusConflict, errors.New("未能确认安排，请刷新预览核对已有时间块、空档和容量"))
			return
		}
		writeErr(w, http.StatusServiceUnavailable, errors.New("日程暂不可用，请核对启用状态后重试"))
		return
	}
	if confirm {
		// 先唤醒再核对。日程已经提交，项目请求断开或版本漂移也必须让后台有机会释放未来占用。
		// 重新开短只读事务，不跨总线持锁。版本变化时不撤销其他窗口的新安排，也不向旧页面报告确定成功。
		m.wakeSchedule()
		current, readErr := m.st.taskSnapshot(ctx, t.ID, false)
		if readErr != nil || current.ProjectID != t.ProjectID || !current.UpdatedAt.Equal(t.UpdatedAt) || !current.Schedulable {
			writeErr(w, http.StatusConflict, errors.New("安排已写入，任务状态或版本需要重新核对，请刷新任务和日程"))
			return
		}
	}
	// 日程按稳定标识计算批次，首写和重读的原始次序可能不同。界面统一按起点展示，不更改回执身份。
	slices.SortFunc(out.Existing, func(a, b todaySlot) int { return a.Start.Compare(b.Start) })
	writeJSON(w, http.StatusOK, out)
}

// wakeSchedule 无参数、无返回值。变更只发送合并信号，日程停用或繁忙时项目写入不会等待。
func (m *Module) wakeSchedule() {
	select {
	case m.scheduleWake <- struct{}{}:
	default:
	}
}

// reconcileSchedule 接收 ctx（模块生命周期），无返回值。启动、写入后和定时检查同一清单，没有需要同步的本地游标。
// 只允许一轮运行。失败时下次从当前占用重新取证，避免重放旧的结束通知误伤已重开的任务。
func (m *Module) reconcileSchedule(ctx context.Context) {
	if m.Broker == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		round, cancel := context.WithTimeout(ctx, 10*time.Second)
		m.releaseFinished(round)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-m.scheduleWake:
		case <-ticker.C:
		}
	}
}

// futureSlot 包含日程块行版本和任务引用，释放时补充当前来源版本和实际结束时刻。
type futureSlot struct {
	ID      string    `json:"id"`
	Ref     string    `json:"ref"`
	Updated time.Time `json:"updated_at"`
	Version time.Time `json:"version"`
	Ended   time.Time `json:"ended"`
}

// releaseFinished 接收 ctx（单轮限时上下文），无返回值。能力缺失、读取异常或释放失败时终止本轮，等待下一次重查。
func (m *Module) releaseFinished(ctx context.Context) {
	type page struct {
		Items []futureSlot `json:"items"`
		Next  string       `json:"next"`
	}
	after := ""
	for ctx.Err() == nil {
		p, err := broker.Invoke[map[string]string, page](ctx, m.Broker, m.ID(), todayPending, map[string]string{"after": after})
		if err != nil || len(p.Items) == 0 || len(p.Items) > 128 {
			return
		}
		finished, err := m.st.finishedSlots(ctx, p.Items)
		if err != nil {
			return
		}
		if len(finished) > 0 {
			_, err = broker.Invoke[map[string][]futureSlot, map[string]int](ctx, m.Broker, m.ID(), todayRelease, map[string][]futureSlot{"items": finished})
			if err != nil {
				return
			}
		}
		if p.Next <= after {
			return
		}
		after = p.Next
	}
}

// finishedSlots 接收 ctx（限时上下文）、slots（非空的单页未来占用），返回已结束任务对应的版本化清单或读取错误。
// 单条参数化查询得到同一快照，无需写锁。只读本模块活动任务，回收、失效、重开均不能作为任务结束的依据。
func (s *Store) finishedSlots(ctx context.Context, slots []futureSlot) ([]futureSlot, error) {
	if len(slots) == 0 {
		return nil, nil
	}
	args := make([]any, len(slots))
	for i, b := range slots {
		args[i] = b.Ref
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,updated_at,done_at FROM projects_live_tasks WHERE status='done' AND done_at IS NOT NULL AND id IN (?"+strings.Repeat(",?", len(args)-1)+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ended := map[string]futureSlot{}
	for rows.Next() {
		var result futureSlot
		if err = rows.Scan(&result.Ref, &result.Version, &result.Ended); err != nil {
			return nil, err
		}
		// 远端结束时间来自原设备，任务行版本由接收端写入。时钟落后时两者可能倒置。
		// 日程拒绝包含无效版本的整批消息，先隔离证据不足的任务，避免阻塞本页和后续分页。
		// 不用本机当前时间伪造版本，后续轮次仍从最新任务重新取证。
		if result.Version.IsZero() || result.Ended.IsZero() || result.Version.Before(result.Ended) {
			continue
		}
		ended[result.Ref] = result
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var out []futureSlot
	for _, b := range slots {
		// 原块身份与读取版本同样不可缺少。单块异常不影响同一任务的其他合法时段。
		if result, ok := ended[b.Ref]; ok && b.ID != "" && b.Ref != "" && !b.Updated.IsZero() {
			b.Version, b.Ended = result.Version, result.Ended
			out = append(out, b)
		}
	}
	return out, nil
}
