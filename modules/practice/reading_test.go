// 阅读器通过正式资料接口保存位置。检查登录边界、不可变回执及版本竞争，不需要访问其他模块数据。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestReadingReceipt 接收测试上下文 t，使用独立学习数据库模拟两次登录。越权、正文混入、重复写入或换版覆盖时失败。
func TestReadingReceipt(t *testing.T) {
	_, store := openTestPracticeStore(t)
	owner := "甲"
	// 身份回调接收当前 HTTP 请求，返回本轮浏览器的模拟用户名。只在请求结束后更改，无并发写入。
	m := Module{Store: store, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)
	// request 接收相对路径、工作区、可选请求体和期望状态，返回未缓存的 JSON 响应。编解码或状态不符立即失败。
	request := func(path, scope string, body any, status int) []byte {
		t.Helper()
		method := "GET"
		var data []byte
		if body != nil {
			method = "POST"
			var err error
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, "/practice/materials"+path, bytes.NewReader(data))
		r.Header.Set("X-Practice-Scope", scope)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, r)
		if out.Code != status || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("期望 %d，实际 %d %s", status, out.Code, out.Body.String())
		}
		return out.Body.Bytes()
	}
	var auth struct{ Access draftAccess }
	if json.Unmarshal(request("?protect=1", "", nil, 200), &auth) != nil || auth.Access.Key == "" || auth.Access.Scope == "" {
		t.Fatal("未返回设备授权")
	}
	scope := auth.Access.Scope
	if bytes.Contains(request("", scope, nil, 200), []byte(`"access"`)) {
		t.Fatal("普通读取不应返回密钥")
	}
	material := uuid.NewString()
	cmd := domain.MaterialCommand{ID: material, Material: material, Value: domain.MaterialValue{Title: "原版", Source: domain.MaterialSource{Format: "txt"}, Progress: domain.MaterialProgress{State: "new"}}}
	request("", "", cmd, 200)
	mark := domain.ReadingMark{ID: uuid.NewString(), Material: material, Parents: []string{material}, Line: 7}
	request("/reading", "", mark, 403)
	request("/reading", scope, map[string]any{"text": "不应接收正文"}, 400)
	owner = "乙"
	request("", scope, nil, 403)
	request("/reading", scope, mark, 403)
	owner = "甲"
	ack := request("/reading", scope, mark, 200)
	if !bytes.Contains(ack, []byte(mark.ID)) || bytes.Contains(ack, []byte("原版")) {
		t.Fatal("未返回最小回执")
	}
	cmd.ID, cmd.Parents, cmd.Value.Source.Edition = uuid.NewString(), []string{mark.ID}, "新版"
	request("", "", cmd, 200)
	// 响应丢失后的重复请求优先返回原记录。换行号不能冒用旧编号，新编号也不能覆盖其他端刚更新的来源。
	if !bytes.Equal(ack, request("/reading", scope, mark, 200)) {
		t.Fatal("回执不稳定")
	}
	mark.Line++
	request("/reading", scope, mark, 409)
	mark.ID = uuid.NewString()
	request("/reading", scope, mark, 409)
	rows, err := store.MaterialRevisions(material)
	if err != nil || len(rows) != 3 {
		t.Fatal("重复写入资料", err, len(rows))
	}
	for _, r := range rows {
		if r.ID == cmd.Parents[0] && (r.Value.Progress.State != "reading" || r.Value.Progress.Resume != "输入第 7 行") {
			t.Fatal("续学位置不正确", r.Value.Progress)
		}
	}
}

// TestReadingCardScope 接收测试上下文 t，在独立学习库验证工作区切换、资料换版与回执重试。读到其他身份的牌组、误交或多写一张卡时测试失败。
func TestReadingCardScope(t *testing.T) {
	_, store := openTestPracticeStore(t)
	owner := "甲"
	// 身份函数接收已认证请求，返回当前测试身份。每次 HTTP 调用同步结束后才切换，不涉及并发读取。
	m := Module{Store: store, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)
	access, err := m.accessFor(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil || access == nil {
		t.Fatal("无法获取本机授权", err)
	}
	// send 接收模块相对路径、可选请求体和期望状态，返回响应原文。所有请求始终携带第一次解锁的身份。
	send := func(path string, body any, status int) []byte {
		t.Helper()
		method := http.MethodGet
		var payload []byte
		if body != nil {
			method = http.MethodPost
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			payload = data
		}
		r := httptest.NewRequest(method, "/practice/"+path, bytes.NewReader(payload))
		r.Header.Set("X-Practice-Scope", access.Scope)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, r)
		if out.Code != status || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s 期望 %d，实际 %d %s", path, status, out.Code, out.Body.String())
		}
		return out.Body.Bytes()
	}
	id := uuid.NewString()
	book := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{
		Title: "资料甲", Source: domain.MaterialSource{Format: "txt"}, Progress: domain.MaterialProgress{State: "new"},
	}}
	send("materials", book, 200)
	draft := domain.MaterialCardDraft{ID: uuid.NewString(), Material: id, Parents: []string{id}, Deck: "default", Front: "问题", Back: "答案", Section: "输入第 3 行"}
	owner = "乙"
	send("decks", nil, 403)
	send("materials/card", draft, 403)
	owner = "甲"
	send("decks", nil, 200)
	book.ID, book.Parents, book.Value.Source.Edition = uuid.NewString(), []string{id}, "第二版"
	send("materials", book, 200)
	send("materials/card", draft, 409)
	// 旧出处被拒后不能留下半张卡。测试仅在请求事务结束后读取学习库，无需额外事务或锁。
	if rows, err := store.ListPracticeCards("", ""); err != nil || len(rows) != 0 {
		t.Fatal("未确认的卡片进入卡库", err)
	}
	draft.Parents = []string{book.ID}
	ack := send("materials/card", draft, 200)
	owner = "乙"
	send("materials/card", draft, 403)
	owner = "甲"
	if !bytes.Equal(ack, send("materials/card", draft, 200)) {
		t.Fatal("重试没有返回原卡")
	}
	draft.Section = "输入第 4 行"
	send("materials/card", draft, 409)
	if rows, err := store.ListPracticeCards("", ""); err != nil || len(rows) != 1 {
		t.Fatal("重复提交导致卡片数量异常", err)
	}
}
