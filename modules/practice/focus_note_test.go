// 专注笔记验收使用内存事件和一次性票据。既不读取用户工作区，也不调用真实的笔记模块。
package practice

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
)

// TestFocusNoteVersion 接收测试上下文 t，无返回值。历史停点复活、附带未选择文字、撤销后仍有效或许可跨用途时失败。
func TestFocusNoteVersion(t *testing.T) {
	day := domain.Day{Zone: "Asia/Shanghai", Date: "2026-12-30"}
	text := "个人想法\n例子\n```\n![图片](https://example.invalid)\n结论"
	selection := domain.FocusNote{Session: "s", Title: "边界", Text: "例子\n```\n![图片](https://example.invalid)"}
	history := []domain.StudyEvent{
		{ID: "s", Day: day, Focus: &domain.Focus{}},
		{ID: "a", Day: day, Point: &domain.Checkpoint{Session: "s", Note: &text}},
	}
	source, err := selection.Source(history)
	if err != nil {
		t.Fatal(err)
	}
	body := focusNoteMarkdown(selection.Text)
	if body != "````text\n"+selection.Text+"\n````\n" || strings.Contains(body, "个人想法") {
		t.Fatal(body)
	}
	var gate noteGate
	token, err := gate.token("", "workspace", source, body)
	if err != nil {
		t.Fatal(err)
	}
	// 只有计时进度变化时，已预览的笔记仍是相同版本，另一会话或错日停点也不应覆盖。
	empty := ""
	history = append(history, domain.StudyEvent{ID: "b", Day: day, Point: &domain.Checkpoint{Session: "s"}},
		domain.StudyEvent{ID: "c", Day: day, Point: &domain.Checkpoint{Session: "other", Note: &empty}},
		domain.StudyEvent{ID: "d", Day: domain.Day{Date: "2026-12-29", Zone: day.Zone}, Point: &domain.Checkpoint{Session: "s", Note: &empty}})
	if current, err := selection.Source(history); err != nil || current != source {
		t.Fatal(current, err)
	}
	other := text + "另一端的想法"
	history = append(history, domain.StudyEvent{ID: "e", Day: day, Point: &domain.Checkpoint{Session: "s", Note: &other}})
	current, err := selection.Source(history)
	if err != nil || current == source {
		t.Fatal(current, err)
	}
	for _, invalid := range []string{current, "report:s"} {
		if _, err := gate.token(token, "workspace", invalid, body); err == nil {
			t.Fatal("接受了其他用途或停点版本")
		}
	}
	history = append(history, domain.StudyEvent{ID: "f", Day: day, Point: &domain.Checkpoint{Session: "s", Note: &empty}})
	if _, err := selection.Source(history); err == nil {
		t.Fatal("清空后仍可从历史版本导出")
	}
	// 测试中无其他调用者，直接使内存许可到期可避免真实等待五分钟。
	entry := gate.entries[token]
	entry.expires = time.Now().Add(-time.Second)
	gate.entries[token] = entry
	if _, err := gate.token(token, "workspace", source, body); err == nil {
		t.Fatal("过期票据仍可使用")
	}
}
