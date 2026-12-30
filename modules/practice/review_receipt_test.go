// 以本机数据库与真实路由核对身份隔离、卡片版本和评分归属日。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestOfflineCardReceipt 接收测试上下文 t，无返回值。错误身份、超前时钟、挖空损坏和过期卡面不允许落库。
func TestOfflineCardReceipt(t *testing.T) {
	_, st := openTestPracticeStore(t)
	c, err := st.SavePracticeCard(PracticeCard{Front: "甲{{c1::乙}}", Kind: "cloze", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(c.CreatedAt+120, 0).UTC()
	now := at.Add(48 * time.Hour)
	owner := "a"
	// 固定服务端时钟与身份，分别模拟跨日补交和账户切换，不接触宿主实际登录态。
	m := Module{Store: st, Now: func() time.Time { return now }, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)
	access, err := m.accessFor(httptest.NewRequest("GET", "/practice/review", nil))
	if err != nil || access == nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	op := map[string]any{"operation": id, "cloze": 1, "grade": "easy", "scope": access.Scope, "version": cardBaseline(*c), "at": at.Unix()}
	// submit 接收预期状态码，向当前身份提交同一份请求，返回回执内容，状态不符立即失败。
	submit := func(status int) map[string]any {
		t.Helper()
		buf, e := json.Marshal(op)
		if e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/practice/cards/"+c.ID+"/review", bytes.NewReader(buf)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var reply map[string]any
		if e = json.Unmarshal(w.Body.Bytes(), &reply); e != nil {
			t.Fatal(e)
		}
		return reply
	}
	owner = "b"
	submit(403)
	owner = "a"
	op["at"] = now.Unix() + 1
	submit(409)
	op["at"] = at.Unix()
	op["cloze"] = 2
	submit(409)
	op["cloze"] = 1
	submit(200)
	c.Front = "新{{c1::乙}}"
	if _, err = st.SavePracticeCard(*c); err != nil {
		t.Fatal(err)
	}
	submit(200)
	op["operation"] = uuid.NewString()
	submit(409)
	revs, err := st.ListPracticeCardReviews(c.ID)
	if err != nil || len(revs) != 1 || revs[0].ID != id || !revs[0].ReviewedAt.Equal(at) {
		t.Fatal(revs, err)
	}
	if err = st.DeletePracticeCardReview(id); err != nil {
		t.Fatal(err)
	}
	op["operation"] = id
	if submit(200)["voided"] != true {
		t.Fatal("丢失回执重试时撤销被覆盖")
	}
}
