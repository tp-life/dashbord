// 验证复测只加载未交的本轮草稿，手动揭晓和历史对比各自独立，使用内置题避免外部访问。
package practice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestSolutionHistoryRetest 接收测试上下文，无返回值。切换工作区、删除历史或打开复测后仍返回先前解法时中止。
func TestSolutionHistoryRetest(t *testing.T) {
	_, st := openTestPracticeStore(t)
	owner := "甲"
	// 身份回调接收请求，返回模拟的本机账户，测试中只在请求之间切换。
	m := Module{Store: st, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)
	// request 接收请求方法、路径尾部、原工作区及期望状态，返回正文。未按预期拒绝时失败。
	request := func(method, suffix, scope string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/practice/problems/two-sum"+suffix, nil)
		req.Header.Set("X-Practice-Scope", scope)
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatal(suffix, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if err := st.SavePracticeAnswer(PracticeAnswer{Slug: "two-sum", Code: "private-answer"}); err != nil {
		t.Fatal(err)
	}
	// attempt 接收题号、模式，返回本机作答号。写入失败时中止，记录由单独事务提交以模拟历史。
	attempt := func(slug, mode string) string {
		t.Helper()
		a, err := st.CreatePracticeAttempt(PracticeAttempt{Slug: slug, Mode: mode, Grade: "again", Code: "private-" + mode, Notes: "private-note", AIReview: "private-review"})
		if err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	left := attempt("two-sum", "free")
	right := attempt("two-sum", "retest")
	other := attempt("other", "free")
	if strings.Contains(request("GET", "?retest=1", "", 200), "private-") || !strings.Contains(request("POST", "/answer", "", 200), "private-answer") {
		t.Fatal("复测首屏泄露解法或无法主动揭晓")
	}
	var index struct {
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal([]byte(request("GET", "/solutions", "", 200)), &index); err != nil || index.Scope == "" {
		t.Fatal("缺少身份范围", err)
	}
	path := "/solutions?left=" + left + "&right="
	request("GET", path+other, index.Scope, 409)
	pair := request("GET", path+right, index.Scope, 200)
	if !strings.Contains(pair, "private-free") || !strings.Contains(pair, "private-retest") || strings.Contains(pair, "private-review") {
		t.Fatal("解法或点评边界异常")
	}
	owner = "乙"
	request("GET", path+right, index.Scope, 403)
	owner = "甲"
	if err := st.DeletePracticeAttempt(right); err != nil {
		t.Fatal(err)
	}
	request("GET", path+right, index.Scope, 409)
}
