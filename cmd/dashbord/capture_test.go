// 在临时工作台中验证捕手的实际写入契约，避免仅使用前端模拟响应而遗漏服务端字段差异。
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// verifyCaptureReplay 以 t 为测试上下文、h 为完整宿主路由验证三种请求。无返回值，业务确认或幂等标记不符时报错。
func verifyCaptureReplay(t *testing.T, h http.Handler) {
	t.Helper()
	// 测试链接不抓取远端元信息。每条请求用独立键模拟首次确认丢失后的原样重放。
	for _, tc := range []struct{ path, key, body string }{
		{"/notes/daily/append", "capture-note", `{"date":"2026-12-27","time":"23:59","note":"离线记录"}`},
		{"/schedule/todos", "capture-todo", `{"title":"待办","list_id":"","priority":0,"remind_minutes":-1,"repeat":"none","tags":[]}`},
		{"/collect/items", "capture-link", `{"kind":"link","url":"https://example.org/capture","fetch_meta":false}`},
	} {
		for i := 0; i < 2; i++ {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api"+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", tc.key)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var result struct {
				ID     string `json:"id"`
				NoteID string `json:"note_id"`
				Item   struct {
					ID string `json:"id"`
				} `json:"item"`
			}
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || map[string]string{"capture-note": result.NoteID, "capture-todo": result.ID, "capture-link": result.Item.ID}[tc.key] == "" {
				t.Errorf("捕获 %s 未获确认 %d %s", tc.path, rec.Code, rec.Body.String())
				break
			}
			if replay := rec.Header().Get("Idempotent-Replayed") == "true"; replay != (i == 1) {
				t.Errorf("%s 第 %d 次请求重放标识异常", tc.path, i+1)
			}
		}
	}
}
