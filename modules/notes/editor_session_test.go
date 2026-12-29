// 用真实路由、独立 SQLite 文件和内存会话校验编辑器授权、改键及隐私边界。
package notes

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
)

// TestEditorDraftKey 以 t（*testing.T，测试上下文）验证草稿密钥需要活跃解锁，跨会话稳定且不同于正文密钥。无返回值，失败终止。
func TestEditorDraftKey(t *testing.T) {
	m, st := openPhase0TestModule(t)
	r := chi.NewRouter()
	m.Mount(r)
	n, err := st.CreateNote(Note{Title: "密文草稿", Content: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	lock, key, err := lockNote(n.ID, "验证密码", n.Content)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SetNoteLock(n.ID, lock); err != nil {
		t.Fatal(err)
	}
	// 以 token（string，解锁会话）请求凭据，返回响应，状态与 want（int）不符时终止。
	get := func(token string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest("POST", "/notes/"+n.ID+"/draft-key", nil)
		req.Header.Set(unlockHeader, token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("草稿授权状态异常 %d", w.Code)
		}
		if want != 200 {
			return nil
		}
		var result struct{ Key []byte }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Key
	}
	get("", 423)
	get(m.unlock.open("另一篇", key), 423)
	first := get(m.unlock.open(n.ID, key), 200)
	second := get(m.unlock.open(n.ID, key), 200)
	if len(first) != 32 || bytes.Equal(first, key) || !bytes.Equal(first, second) {
		t.Fatal("草稿密钥派生不符合隔离要求")
	}
}

// TestEditorShortcutsAndPrivacy 以 t（*testing.T）校验平台作用域、冲突拒绝、重置和访问代次，无返回值，失败终止。
func TestEditorShortcutsAndPrivacy(t *testing.T) {
	m, st := openPhase0TestModule(t)
	m.Events = events.New()
	r := chi.NewRouter()
	m.Mount(r)
	// 使用 method、platform、payload（string，请求方法、平台与输入）向真实路由发起请求，按 want（int）核对，返回保存键。
	request := func(method, platform, payload string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/notes/settings/shortcuts?platform="+platform, strings.NewReader(payload)))
		if w.Code != want {
			t.Fatalf("状态 %d，预期 %d，%s", w.Code, want, w.Body)
		}
		if want != 200 {
			return ""
		}
		var result map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result["save"]
	}
	defaultJSON, _ := json.Marshal(shortcutDefaults)
	raw := string(defaultJSON)
	request("PUT", "mac", strings.Replace(raw, "Mod+S\"", "Mod+F\"", 1), 400)
	request("PUT", "mac", strings.Replace(raw, "Mod+S\"", "Mod+K\"", 1), 400)
	request("PUT", "unknown", raw, 400)
	if request("PUT", "mac", strings.Replace(raw, "Mod+S\"", "Mod+Alt+S\"", 1), 200) != "Mod+Alt+S" || request("GET", "windows", "", 200) != "Mod+S" || request("PUT", "mac", "{}", 200) != "Mod+S" {
		t.Fatal("平台隔离或重置失败")
	}
	n, err := st.CreateNote(Note{Title: "阅读"})
	if err != nil {
		t.Fatal(err)
	}
	visit := RecordVisitInput{ClientID: "阅读端", CountVisit: true}
	for i := 1; i <= 2; i++ {
		if p, err := st.RecordReadingVisit(n.ID, visit); err != nil || p == nil || p.VisitCount != i {
			t.Fatalf("计数错误 %+v %v", p, err)
		}
	}
	if err := st.RemoveNoteFromReadingHistory(n.ID); err != nil {
		t.Fatal(err)
	}
	visit.CountVisit = false
	if p, err := st.RecordReadingVisit(n.ID, visit); err != nil || p != nil {
		t.Fatalf("单项移除后旧滚动复活 %+v %v", p, err)
	}
	epoch, err := st.ClearReadingHistory()
	if err != nil || epoch != 1 {
		t.Fatalf("清空错误 %d %v", epoch, err)
	}
	visit.CountVisit = true
	if p, err := st.RecordReadingVisit(n.ID, visit); err != nil || p != nil {
		t.Fatalf("旧代次重放 %+v %v", p, err)
	}
	view, err := st.GetNoteProgress(n.ID, visit.ClientID)
	if err != nil || view.ClearEpoch != epoch || !view.TrackingEnabled {
		t.Fatalf("清除代次未送达 %+v %v", view, err)
	}
	visit.ClearEpoch = epoch
	if p, err := st.RecordReadingVisit(n.ID, visit); err != nil || p == nil || p.VisitCount != 1 {
		t.Fatalf("清理后新访问失败 %+v %v", p, err)
	}
}

// TestEditorRestoreHiddenRevision 用 t（*testing.T）验证逐段恢复保留当前隐藏标题和图标，完整恢复选用历史元数据。
// 串行走真实路由，不与其他测试共享数据库。无返回值，任何未授权明文或基线失效均令测试失败。
func TestEditorRestoreHiddenRevision(t *testing.T) {
	m, st := openPhase0TestModule(t)
	m.Events = events.New()
	r := chi.NewRouter()
	m.Mount(r)
	n, err := st.CreateNote(Note{Title: "原始保密标题", Icon: "🌙", Content: "第一段\n\n第二段"})
	if err != nil {
		t.Fatal(err)
	}
	var session unlockedNote
	// 以 method、path、payload（字符串，方法、相对路由和 JSON）发送请求。返回响应体，状态与 want（整数）不符时终止。
	request := func(method, path, payload string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/notes/"+n.ID+path, strings.NewReader(payload))
		req.Header.Set(unlockHeader, session.Token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s 期望 %d，实际 %d %s", path, want, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	if err := json.Unmarshal(request("POST", "/lock", `{"password":"valid-password","hide_metadata":true}`, 200), &session); err != nil {
		t.Fatal(err)
	}
	var revision NoteRevision
	if err := json.Unmarshal(request("POST", "/revisions", `{"label":"先前的修订"}`, 200), &revision); err != nil {
		t.Fatal(err)
	}
	var changed Note
	if err := json.Unmarshal(request("PUT", "", `{"title":"当前保密标题","icon":"🌞","content":"新第一段\n\n新第二段"}`, 200), &changed); err != nil {
		t.Fatal(err)
	}
	path := "/revisions/" + revision.ID + "/restore"
	request("POST", path, `{"content":"无基线"}`, 400)
	body, _ := json.Marshal(map[string]any{"base_updated_at": changed.UpdatedAt, "content": "第一段\n\n新第二段"})
	var restored Note
	if err := json.Unmarshal(request("POST", path, string(body), 200), &restored); err != nil {
		t.Fatal(err)
	}
	if !restored.HideMetadata || restored.Title != "当前保密标题" || restored.Icon != "🌞" || restored.Content != "第一段\n\n新第二段" {
		t.Fatal("逐段恢复改变了当前元数据或正文")
	}
	current, err := st.GetNote(n.ID)
	if err != nil || current.Title != hiddenNoteTitle || current.Icon != "" || current.Content != "" {
		t.Fatal("主表泄露隐藏字段")
	}
	request("POST", path, string(body), 409)
	if err := json.Unmarshal(request("POST", path, "", 200), &restored); err != nil {
		t.Fatal(err)
	}
	if !restored.HideMetadata || restored.Title != n.Title || restored.Icon != n.Icon || restored.Content != n.Content {
		t.Fatal("完整恢复未使用历史隐藏元数据")
	}
	if bytes.Contains(request("GET", "/revisions", "", 200), []byte("保密标题")) {
		t.Fatal("修订列表泄露隐藏标题")
	}
}
