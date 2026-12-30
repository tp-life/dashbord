// 练习模块旧公开接口保持原状，算法与自然日判定由复习领域统一处理。
package practice

import (
	"dashbord/modules/practice/domain"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// ReviewEvent 保持历史调用者的有效评分结构。
type ReviewEvent = domain.ReviewEvent

// ScheduleState 保持历史调用者的排期和到期判断。
type ScheduleState = domain.ScheduleState

// ReplaySM2 接收未排序评分 events，返回旧版全量排期，无错误。保留迁移比对所需的原始时间范围。
func ReplaySM2(events []ReviewEvent) ScheduleState {
	return domain.ReplayReview(domain.DefaultPolicy(false), events, time.Time{}, nil)
}

// NormalizeGrade 接收评分 g（string），返回兼容四档的值，无错误。
func NormalizeGrade(g string) string { return domain.NormalizeGrade(g) }

// EnforceGradeCap 接收原始评分、提示次数和看过答案标记，返回实际允许的最高评分，无错误。
func EnforceGradeCap(grade string, hintsUsed int, usedAnswer bool) string {
	return domain.CapGrade(grade, hintsUsed, usedAnswer)
}

// calendarDay 接收时刻和日界时区，返回自然日序号，夏令时不影响天数，无错误。
func calendarDay(t time.Time, loc *time.Location) int {
	y, m, d := t.In(loc).Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// clozeIndexRe 只提取历史卡片格式中的数字序号，保留独立填空身份。
var clozeIndexRe = regexp.MustCompile(`\{\{c(\d+)::`)

// ParseClozeIndices extracts sorted unique cloze indices ({{c1::...}}, {{c2::...}}) from text.
// Returns [1] if no explicit cloze markers are found on a cloze card.
func ParseClozeIndices(text string) []int {
	matches := clozeIndexRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return []int{1}
	}
	seen := map[int]bool{}
	var out []int
	for _, m := range matches {
		n, err := strconv.Atoi(m[1])
		if err == nil && n > 0 && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Ints(out)
	if len(out) == 0 {
		return []int{1}
	}
	return out
}
