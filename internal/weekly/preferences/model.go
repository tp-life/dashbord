// Package preferences 定义宿主周报设置的存储形状与稳定标识，不依赖旗舰业务仓储或任何数据来源。
package preferences

import (
	"strings"

	wbstore "github.com/tp-life/workbench/store"
)

// WeeklyReviewSettings 保存随 preferences 同步的个人选择。
type WeeklyReviewSettings struct {
	AutoEnabled  bool     `json:"auto_enabled"`
	Weekday      int      `json:"weekday"` // 0 代表周日，6 代表周六
	Hour         int      `json:"hour"`    // 0..23
	Minute       int      `json:"minute"`  // 0..59
	Modules      []string `json:"modules"` // 空数组代表全部已启用的来源
	ParentNoteID string   `json:"parent_note_id,omitempty"`
}

// CachedWeeklyReport 保存报告视图。笔记已落库时本机只需要引用，读取内容需重新核实权限。
type CachedWeeklyReport struct {
	Week        string   `json:"week"`
	NoteID      string   `json:"note_id,omitempty"`
	Overview    string   `json:"overview"`
	NextSteps   []string `json:"next_steps"`
	Markdown    string   `json:"markdown"`
	GeneratedAt int64    `json:"generated_at"`
}

// WeeklyReviewLocal 只记录当前设备调度和无笔记时的本机报告，不参与多端同步和按模块备份。
type WeeklyReviewLocal struct {
	AutoGenOnThisDevice bool                          `json:"auto_gen_on_this_device"`
	LastAutoWeek        string                        `json:"last_auto_week,omitempty"`
	LastReport          *CachedWeeklyReport           `json:"last_report,omitempty"`
	Reports             map[string]CachedWeeklyReport `json:"reports,omitempty"`
}

// WeeklyReviewRootID 无参数，返回历史兼容的默认根目录标识，无错误。
func WeeklyReviewRootID() string {
	return wbstore.SyncDeterministicUUID5("weekly-review", "root")
}

// WeeklyReviewNoteID 接收 isoWeek（string，周次），返回多设备一致的周报标识，无错误。
func WeeklyReviewNoteID(isoWeek string) string {
	return wbstore.SyncDeterministicUUID5("weekly-review", strings.TrimSpace(isoWeek))
}

// DefaultWeeklyReviewSettings 无参数，返回默认的周日调度设置，无错误。
func DefaultWeeklyReviewSettings() WeeklyReviewSettings {
	return WeeklyReviewSettings{
		AutoEnabled: true,
		Weekday:     0, // 周日
		Hour:        21,
		Minute:      0,
		Modules:     []string{},
	}
}
