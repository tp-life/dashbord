// 本机媒体续作只读取本人同用途的单笔状态。账单内容、授权与其他工作区的调用不得借此接口恢复。
package practice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

// TestMediaReceipt 接收测试上下文 t（*testing.T），无返回值。状态判断、身份隔离或脱敏失败时立即报告。
func TestMediaReceipt(t *testing.T) {
	_, s := openTestPracticeStore(t)
	m := &Module{Store: s}
	// 固定测试账号。回调忽略 HTTP 请求，返回当前本机身份，无错误。
	m.DraftOwner = func(*http.Request) string { return "media-test" }
	req := httptest.NewRequest("GET", "/practice/tutor", nil)
	auth, err := m.accessFor(req)
	if err != nil || auth == nil {
		t.Fatal(err)
	}
	// 查询接收工作区、操作号、用途、预期状态码与预期状态，验证仅返回一项，不依赖列表分页。
	check := func(scope, id, purpose string, status int, want string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/practice/tutor?media_receipt="+id+"&purpose="+purpose, nil)
		r.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		m.handleTutor(w, r)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var got map[string]string
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 1 || got["state"] != want) {
			t.Fatal(w.Body.String())
		}
	}
	id := uuid.NewString()
	check("", id, "speech", 400, "")
	check("other", id, "speech", 403, "")
	check(auth.Scope, id, "speech", 200, "missing")
	check(auth.Scope, id, "coach", 400, "")
	// 测试库没有并发写者，每行独立插入，不需要跨行锁。先插入旧回执，再放入超过一页的记录。
	for i := 0; i < 24; i++ {
		op := uuid.NewString()
		if i == 0 {
			op = id
		}
		if _, err = s.db().Exec("INSERT INTO practice_tutor_calls(id,owner,purpose,provider,model,started,state,reserved) VALUES(?,?,?,?,?,?,?,?)", op, "media-test", "speech", "模拟", "本机", 100+i, "unknown", 0); err != nil {
			t.Fatal(err)
		}
	}
	check(auth.Scope, id, "speech", 200, "pending")
	check(auth.Scope, id, "caption_translation", 200, "missing")
	if err = s.ResolveTutor("media-test", id, false); err != nil {
		t.Fatal(err)
	}
	check(auth.Scope, id, "speech", 200, "settled")
}
