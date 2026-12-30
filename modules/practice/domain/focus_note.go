// 专注笔记是从学习停点中选取的内容。授权范围仅限当前会话的一段原文，不产生额外学习记录、成绩或外部笔记引用。
package domain

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// FocusNote 保存用户核对过的标题和连续选段。只参与本次预览与确认，不在学习模块保存外部副本。
type FocusNote struct {
	Session string `json:"session"`
	Title   string `json:"title"`
	Text    string `json:"text"`
}

// Source 接收按逻辑序号和操作号排列的学习事件 events，返回绑定会话、停点版本和标题的许可标识。
// 空内容、越界、错误会话和已撤回的文字均返回错误。只读当前笔记，不允许用历史版本或已清空的内容生成副本。
func (n FocusNote) Source(events []StudyEvent) (string, error) {
	if n.Session == "" || strings.TrimSpace(n.Title) == "" || strings.TrimSpace(n.Title) != n.Title ||
		utf8.RuneCountInString(n.Title) > 100 || strings.ContainsAny(n.Title, "\r\n\x00") ||
		strings.TrimSpace(n.Text) == "" || len(n.Text) > 16384 || strings.ContainsRune(n.Text, 0) {
		return "", errors.New("请核对标题和要写入的停点内容")
	}
	// 与学习日重放一致，先找会话的实际规划日。不能因乱序同步误认来自另一规划日的孤立停点。
	var day Day
	for _, e := range events {
		if e.ID == n.Session && e.Focus != nil {
			day = e.Day
			break
		}
	}
	if day.Date == "" {
		return "", errors.New("未找到原专注会话，请先确认停点已保存")
	}
	version, err := focusPassage(events, n.Session, day, n.Text)
	if err != nil {
		return "", err
	}
	return "focus:" + stableKey(version, n.Title), nil
}

// focusPassage 按会话 session 和规划日 day 核对有序事件 events 中的最新停点是否包含连续选段 text。
// 返回绑定版本和原笔记的摘要，清空、覆盖或未确认时返回错误。调用方额外绑定各自的用途和标题。
func focusPassage(events []StudyEvent, session string, day Day, text string) (string, error) {
	// 只包含时长的自动检查点不修改笔记，因而不应让用户正在核对的许可失效。
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Point == nil || e.Point.Session != session || e.Day != day || e.Point.Note == nil {
			continue
		}
		if !strings.Contains(*e.Point.Note, text) {
			break
		}
		return stableKey(session, e.ID, *e.Point.Note), nil
	}
	return "", errors.New("停点尚未确认或内容已变化，请核对原笔记后重新预览")
}
