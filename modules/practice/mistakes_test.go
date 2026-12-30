// 验证从服务端运行回执到错题投影的完整流程。使用内存中的已知结果，避免测试依赖本机编译器与题库网络。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestPracticeRetest 接收测试上下文，无返回值。旧结果被复用、辅助被忽略或错题未按证据重开时失败。
func TestPracticeRetest(t *testing.T) {
	_, st := openTestPracticeStore(t)
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	m := Module{Store: st, Now: func() time.Time { return now }}
	router := chi.NewRouter()
	m.Mount(router)
	cache := PracticeContentCache{Slug: "example", HTML: "初版", SamplesJSON: "[]", MetaJSON: "{}"}
	if err := st.SavePracticeContentCache(cache); err != nil {
		t.Fatal(err)
	}
	// issue 接收通过标记和题面样例数，返回与当前输入匹配的短期运行标识。测试时钟由外部控制。
	issue := func(ok bool, n int) string {
		res := RunResult{Supported: true, CompileOK: true, TotalCount: 1, PassedAll: ok}
		if ok {
			res.PassedCount = 1
		}
		return m.issueRun(runDigest("example", "code", nil, false), problemVersion(&cache, "{}"), n, &res)
	}
	// submit 接收运行标识及辅助标记，返回已保存的作答记录。接口失败立即停止。
	submit := func(run string, answer bool) PracticeAttempt {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"mode": "retest", "run_id": run, "code": "code", "grade": "easy", "used_answer": answer, "passed": true})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/problems/example/attempts", bytes.NewReader(b)))
		var a PracticeAttempt
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &a) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		now = now.Add(time.Second)
		return a
	}
	// check 接收期望状态，通过公开列表核对重放结论，无返回值。错误直接报告接口内容。
	check := func(state string) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/practice/mistakes", nil))
		var response struct {
			Items []domain.Mistake `json:"items"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || len(response.Items) != 1 || response.Items[0].State != state {
			t.Fatalf("期望 %s 实际 %s", state, rec.Body.String())
		}
	}
	old := issue(true, 1)
	fail := submit(issue(false, 1), false)
	if fail.Passed || fail.Assessment.Run.Result != "failed" {
		t.Fatal("自报通过覆盖了失败结果")
	}
	check("待分析")
	if err := st.SetAttemptCause(fail.ID, uuid.NewString(), "边界"); err != nil {
		t.Fatal(err)
	}
	check("补弱中")
	submit(old, false)
	check("待独立复测")
	hinted := submit(issue(true, 1), true)
	if hinted.Grade != "again" || hinted.Assessment.Raw != "easy" {
		t.Fatal("自评或辅助上限错误")
	}
	submit(issue(true, 0), false)
	check("待独立复测")
	stale := issue(true, 1)
	cache.HTML = "修订版"
	if err := st.SavePracticeContentCache(cache); err != nil {
		t.Fatal(err)
	}
	if a := submit(stale, false); a.Passed || a.Assessment.Run != nil {
		t.Fatal("题面改变后复用了旧结果")
	}
	check("待独立复测")
	submit(issue(true, 1), false)
	check("已解决")
	submit(issue(false, 1), false)
	check("待分析")
}

// TestPracticeSubmitRetry 接收测试上下文，无返回值。模拟确认响应丢失和同号篡改，重复计分或覆盖原记录时失败。
func TestPracticeSubmitRetry(t *testing.T) {
	_, st := openTestPracticeStore(t)
	now := time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)
	m := Module{Store: st, Now: func() time.Time { return now }}
	router := chi.NewRouter()
	m.Mount(router)
	card, err := st.SavePracticeCard(PracticeCard{Front: "问题", Back: "答案", Kind: "qa", Status: "active", DeckID: "default"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/practice/problems/example/attempts", "/practice/cards/" + card.ID + "/review"} {
		operation := uuid.NewString()
		// send 接收自评和预期状态，返回序列化回执。每次推进时钟，确保复用的是原始事件。
		send := func(grade string, status int) string {
			t.Helper()
			raw, _ := json.Marshal(map[string]string{"operation": operation, "grade": grade})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("POST", path, bytes.NewReader(raw)))
			if w.Code != status {
				t.Fatal(path, w.Code, w.Body.String())
			}
			now = now.Add(time.Minute)
			return w.Body.String()
		}
		first := send("good", 200)
		if first != send("good", 200) {
			t.Fatal("重试没有返回原始回执", path)
		}
		send("again", 409)
	}
}
