// 月报和迭代报告中的风险变化只使用本机记录的明确进出事件。当前状态单独核对，不能由本机事件推断完整期初或期末状态。
package report

import (
	"fmt"
	"time"
)

// RiskMovement 代表一个可见任务在所选期间内的变化次数和读取时状态。
// 即使任务已经转到其他迭代，也不能用今天的归属改写发生时参与的迭代。
type RiskMovement struct {
	ID      string `json:"id"`
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Entered int    `json:"entered"`
	Exited  int    `json:"exited"`
	State   string `json:"state"`
}

// Movement 接收 entered、exited（当前任务在期间内进入及退出的次数），返回核对条目及是否存在可用证据，无异常。
// 阻塞和等待同属一个跟进状态。关闭包含完成与非交付关闭，无论标志是否保留，都不能据此判断原因消失。
func (t Task) Movement(entered, exited int) (RiskMovement, bool) {
	if t.ID == "" || entered < 0 || exited < 0 || entered == 0 && exited == 0 {
		return RiskMovement{}, false
	}
	row := RiskMovement{ID: t.ID, Number: t.Number, Title: t.Title, Entered: entered, Exited: exited}
	switch {
	case t.Status == "done":
		row.State = "closed"
	case t.Blocked && t.Waiting:
		row.State = "both"
	case t.Blocked:
		row.State = "blocked"
	case t.Waiting:
		row.State = "waiting"
	default:
		row.State = "unmarked"
	}
	return row, true
}

// RiskTotals 区分按操作计数与按任务去重。重复进入的任务也可能仍在跟进，两个集合不能相加。
type RiskTotals struct {
	Affected int `json:"affected"`
	Entered  int `json:"entered"`
	Exited   int `json:"exited"`
	Repeated int `json:"repeated"`
	Active   int `json:"active"`
	Closed   int `json:"closed"`
}

// Matches 接收 filter（当前视图类别），返回任务是否匹配。未知分类不放宽范围，无异常。
// “反复进入”只表示至少两次进入记录，不假设期间缺失的事件、持续天数或不同原因的数量。
func (r RiskMovement) Matches(filter string) bool {
	switch filter {
	case "":
		return true
	case "active":
		return r.State == "blocked" || r.State == "waiting" || r.State == "both"
	case "repeated":
		return r.Entered > 1
	case "closed":
		return r.State == "closed"
	case "unmarked":
		return r.State == "unmarked"
	}
	return false
}

// Include 接收 row（按任务稳定标识归并的唯一条目），将其纳入全范围统计，无返回值或错误。
// 调用方须先去重再按任务逐项传入，不能只把当前筛选页累加成整个期间的结论。
func (t *RiskTotals) Include(row RiskMovement) {
	t.Affected++
	t.Entered += row.Entered
	t.Exited += row.Exited
	if row.Matches("repeated") {
		t.Repeated++
	}
	if row.Matches("active") {
		t.Active++
	}
	if row.Matches("closed") {
		t.Closed++
	}
}

// Candidate 接收 window（报告所在时区的自然日区间），返回允许用户手动采纳的固定口径文字。缺少变化证据时返回空字符串，不导出任务标题或设备流水。
func (t RiskTotals) Candidate(window Window) string {
	if t.Affected == 0 {
		return ""
	}
	// 迭代可改期，保留采纳当时的日期范围。右边界是次日零点，按日历减一天以覆盖夏令时。
	first, last := window.From.Format(time.DateOnly), window.To.AddDate(0, 0, -1).Format(time.DateOnly)
	return fmt.Sprintf("%s 至 %s，本机记录涉及 %d 项任务，进入阻塞或等待 %d 次，退出 %d 次，至少两次进入的有 %d 项。核对时其中 %d 项仍有标记且未关闭，%d 项已关闭。退出含关闭任务，原因是否解决需另行确认。", first, last, t.Affected, t.Entered, t.Exited, t.Repeated, t.Active, t.Closed)
}
