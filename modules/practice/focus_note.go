// 专注笔记适配器只请求宿主登记的 notes.create.v1。预览、短期许可和外部回执均为运行态，不进入学习同步或备份。
package practice

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"dashbord/modules/practice/domain"
)

// focusNoteRequest 仅允许预览或以原票据确认。预览不调用笔记写入，未知结果不能排队自动重放。
type focusNoteRequest struct {
	domain.FocusNote
	Action string `json:"action"`
	Token  string `json:"token,omitempty"`
}

// focusNoteMarkdown 接收已核对的纯文本 text，返回逐字保留换行和缩进的 Markdown 文本块，无外部错误。
// 围栏长于选段内任意连续反引号，防止代码片段中的围栏、图片链接或 HTML 在笔记内变成可执行的富文本。
func focusNoteMarkdown(text string) string {
	longest, run := 2, 0
	for _, ch := range text {
		if ch == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	return fence + "text\n" + text + "\n" + fence + "\n"
}

// handleFocusNote 接收响应流 w 与请求 r，无返回值。拒绝身份错配、未确认停点、篡改及重用的许可。
// 资料正文、旧笔记、计时和任务标题均不自动附带。外部写入只在原子消费许可后发生一次，失败时不改动原停点。
func (m *Module) handleFocusNote(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// 身份核对在读取正文之前。设备授权与停点补交共用同一工作区，另一浏览器登录态不能沿用旧预览。
	scope := r.Header.Get("X-Practice-Scope")
	access, err := m.accessFor(r)
	if err != nil || access == nil || scope == "" || access.Scope != scope {
		writeJSON(w, 403, map[string]string{"error": "请在原工作区核对专注笔记"})
		return
	}
	var cmd focusNoteRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cmd) != nil || decoder.Decode(new(any)) != io.EOF ||
		!(cmd.Action == "preview" && cmd.Token == "" || cmd.Action == "create" && cmd.Token != "") {
		writeJSON(w, 400, map[string]string{"error": "请先预览并确认本次笔记内容"})
		return
	}
	if !capNotesCreate.Available(m.Broker) {
		writeJSON(w, 409, map[string]string{"error": "笔记模块未启用或暂不可用，原停点仍保留"})
		return
	}
	// studyEvents 用单条有序查询读取一致快照，不持有写锁。预览与确认分别重放，外部调用不占用数据库事务。
	if cmd.Session == "" {
		writeJSON(w, 400, map[string]string{"error": "请核对专注会话"})
		return
	}
	history, err := m.Store.studyEvents(cmd.Session)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "暂时无法读取专注记录"})
		return
	}
	source, err := cmd.Source(history)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	body := focusNoteMarkdown(cmd.Text)
	token, err := m.noteGate.token(cmd.Token, scope, source, body)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if cmd.Action == "preview" {
		writeJSON(w, 200, map[string]string{"token": token, "title": cmd.Title, "text": cmd.Text})
		return
	}
	note, err := m.createNote(r.Context(), cmd.Title, body)
	if err != nil && capabilityUnavailable(err) {
		writeJSON(w, 409, map[string]string{"error": "笔记模块已停用或不可用，请保留停点"})
		return
	}
	if err != nil || note.ID == "" {
		writeJSON(w, 502, map[string]string{"error": "未确认笔记写入结果，请先到笔记中核对，避免重复保存"})
		return
	}
	writeJSON(w, 200, map[string]string{"note_id": note.ID})
}
