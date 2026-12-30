// 周报消费方只保存笔记引用。所有者不可用时允许独立的本机周报，不以旧缓存恢复失效的读取授权。
package weekly

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/internal/weekly/preferences"
)

const (
	reviewRead  = "notes.review_read.v1"
	reviewWrite = "notes.review_write.v1"
)

// reportRequest 是消费方自己的消息。读取只传已知标识，写入必须带用户读到的原版本或明确的新建意图。
type reportRequest struct {
	ID           string     `json:"id,omitempty"`
	ParentID     string     `json:"parent_id"`
	Title        string     `json:"title,omitempty"`
	Content      string     `json:"content,omitempty"`
	Expected     *time.Time `json:"expected_updated_at,omitempty"`
	CreateParent bool       `json:"create_parent,omitempty"`
}

// reportResponse 将查无记录与无法核实区分开。缺失 found 字段的旧响应不能用来授权创建。
type reportResponse struct {
	Found     *bool     `json:"found"`
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
}

// reportParent 接收 cfg（preferences.WeeklyReviewSettings，目录选择），返回当前目录标识，无错误。
func reportParent(cfg preferences.WeeklyReviewSettings) string {
	if cfg.ParentNoteID != "" {
		return cfg.ParentNoteID
	}
	return preferences.WeeklyReviewRootID()
}

// exchangeReport 接收 ctx（context.Context）、capability（string，消息名）和 req（reportRequest，查询或写入）。
// 返回已核对的单项响应、明确缺席时的空指针或脱敏错误。失联和权限异常禁止回退到私表或改用覆盖写入。
func (w *Module) exchangeReport(ctx context.Context, capability string, req reportRequest) (*reportResponse, error) {
	unavailable := errors.New("无法核实周报笔记，请检查目录权限和最新内容")
	if !w.blockEnabled("notes") || !broker.Available(w.Broker, capability) {
		return nil, unavailable
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, unavailable
	}
	result, err := w.Broker.CallLocal(ctx, broker.BuiltinCaller(w.ID()), capability, json.RawMessage(raw))
	data, ok := result.([]byte)
	var out reportResponse
	if err != nil || !ok || json.Unmarshal(data, &out) != nil || out.Found == nil {
		if capability == reviewWrite {
			return nil, errors.New("周报保存结果待核实，请检查原笔记和同步状态")
		}
		return nil, unavailable
	}
	if !*out.Found && capability == reviewRead && out.ID == "" && out.Content == "" {
		return nil, nil
	}
	if !*out.Found || out.ParentID != req.ParentID || out.ID == "" || req.ID != "" && req.ID != out.ID || out.UpdatedAt.IsZero() {
		return nil, unavailable
	}
	return &out, nil
}

// reportView 接收 week（string，周次），返回当前已授权笔记的视图，无额外读取或错误。
func (r reportResponse) reportView(week string) *preferences.CachedWeeklyReport {
	return &preferences.CachedWeeklyReport{Week: week, NoteID: r.ID, Overview: extractFirstParagraph(r.Content),
		Markdown: r.Content, NextSteps: ExtractNextStepsFromMarkdown(r.Content), GeneratedAt: r.UpdatedAt.Unix()}
}

// latestReport 接收 ctx（context.Context，查询上下文），返回最近的本机报告或经所有者重新授权的周报，无法核实时返回空。
// 本机有引用时不使用历史缓存中的正文。新设备只取所选目录中的最近一期，并复核稳定标识，避免暴露其他笔记。
func (w *Module) latestReport(ctx context.Context) *preferences.CachedWeeklyReport {
	if w.st == nil {
		return nil
	}
	loc, err := w.st.GetWeeklyReviewLocal()
	if err != nil {
		return nil
	}
	var id, week string
	if loc.LastReport != nil {
		if loc.LastReport.NoteID == "" {
			return loc.LastReport
		}
		id, week = loc.LastReport.NoteID, loc.LastReport.Week
		if week == "" || id != preferences.WeeklyReviewNoteID(week) {
			return nil
		}
	}
	cfg, err := w.st.GetWeeklyReviewSettings()
	if err != nil {
		return nil
	}
	source, err := w.exchangeReport(ctx, reviewRead, reportRequest{ID: id, ParentID: reportParent(cfg)})
	if err != nil || source == nil {
		return nil
	}
	if week == "" {
		week = strings.TrimSpace(strings.TrimPrefix(source.Title, "周报 ·"))
		if week == "" || source.ID != preferences.WeeklyReviewNoteID(week) {
			return nil
		}
	}
	return source.reportView(week)
}

// updateLocal 接收 change（修改 *preferences.WeeklyReviewLocal 的函数），返回读取或写入错误。
// 仅在本机状态读改写期间互斥，避免自动生成与设置更新相互覆盖。不能在锁内等待外部能力、模型或笔记写入。
func (w *Module) updateLocal(change func(*preferences.WeeklyReviewLocal)) error {
	w.localMu.Lock()
	defer w.localMu.Unlock()
	loc, err := w.st.GetWeeklyReviewLocal()
	if err != nil {
		return err
	}
	change(&loc)
	// 兼容已有本机缓存。下次写入时移除已保存到笔记的正文副本，历史数据不再成为独立的授权来源。
	if r := loc.LastReport; r != nil && r.NoteID != "" {
		loc.LastReport = &preferences.CachedWeeklyReport{Week: r.Week, NoteID: r.NoteID, GeneratedAt: r.GeneratedAt}
	}
	for key, r := range loc.Reports {
		if r.NoteID != "" {
			delete(loc.Reports, key)
		}
	}
	return w.st.SaveWeeklyReviewLocal(loc)
}

// localSettings 无参数，返回公开的本机调度开关和已执行周次。读取失败时保持开关关闭，不对设置页面返回报告缓存。
func (w *Module) localSettings() preferences.WeeklyReviewLocal {
	loc, err := w.st.GetWeeklyReviewLocal()
	if err != nil {
		return preferences.WeeklyReviewLocal{}
	}
	return preferences.WeeklyReviewLocal{AutoGenOnThisDevice: loc.AutoGenOnThisDevice, LastAutoWeek: loc.LastAutoWeek}
}

// rememberReport 接收 report（preferences.CachedWeeklyReport，已生成或重新核对的周报），返回本机登记错误。
// 在单次本机更新中清理同周的旧副本。补生成往期时仍将最新周次作为首页入口。
func (w *Module) rememberReport(report preferences.CachedWeeklyReport) error {
	// loc（*preferences.WeeklyReviewLocal）仅在本次互斥回调中修改，不持有其引用，无返回值和额外错误。
	return w.updateLocal(func(loc *preferences.WeeklyReviewLocal) {
		if report.NoteID == "" {
			if loc.Reports == nil {
				loc.Reports = map[string]preferences.CachedWeeklyReport{}
			}
			loc.Reports[report.Week] = report
		} else {
			delete(loc.Reports, report.Week)
		}
		if loc.LastReport == nil || loc.LastReport.Week <= report.Week {
			loc.LastReport = &report
		}
	})
}
