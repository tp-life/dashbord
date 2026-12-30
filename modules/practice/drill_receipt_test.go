// 在临时学习库中验证离线操作的身份范围、父版本与服务端计时。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestOfflineDrillReceipt 接收测试上下文 t，无返回值。跨身份写入、重试重复计分或绕过截止时间时失败。
func TestOfflineDrillReceipt(t *testing.T) {
	_, st := openTestPracticeStore(t)
	owner := "甲"
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	// 仅在请求之间改变时钟与登录人，模拟断网及同一浏览器切换账号。各操作仍走真实事务。
	m := Module{Store: st, Now: func() time.Time { return now }, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)
	const path = "/practice/training"
	// read 用布尔参数 protect 决定是否请求设备授权。返回训练投影，读取、解码或缓存策略异常立即失败。
	read := func(protect bool) drillReport {
		t.Helper()
		url := path
		if protect {
			url += "?protect=1"
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		var report drillReport
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &report) != nil {
			t.Fatal("读取训练快照失败", w.Code)
		}
		return report
	}
	// send 接收训练命令 cmd、原身份字符串 scope 与期望状态 status，无返回值。写入成功必须原样返回操作编号。
	send := func(cmd domain.DrillCommand, scope string, status int) {
		t.Helper()
		data, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", path, bytes.NewReader(data))
		if scope != "" {
			r.Header.Set("X-Practice-Scope", scope)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(cmd.Action, w.Code, w.Body.String())
		}
		var ack struct{ ID string }
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &ack) != nil || ack.ID != cmd.ID) {
			t.Fatal("训练回执与原操作不符")
		}
	}
	// download 接收分支头、题数字符串、授权和预期状态，返回离线试卷。成功与错误都不得缓存或泄露解析。
	download := func(head, count, scope string, status int) domain.OfflinePaper {
		t.Helper()
		r := httptest.NewRequest("GET", path+"/offline?head="+head+"&count="+count, nil)
		r.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("下载返回 %d，期望 %d，响应 %s", w.Code, status, w.Body.String())
		}
		for _, field := range []string{"key", "hint", "reason", "variation", "access", "results", "guide_choices"} {
			if bytes.Contains(w.Body.Bytes(), []byte(`"`+field+`":`)) {
				t.Fatal("离线副本含多余字段", field)
			}
		}
		var paper domain.OfflinePaper
		if status == 200 && json.Unmarshal(w.Body.Bytes(), &paper) != nil {
			t.Fatal("试卷解析失败")
		}
		return paper
	}
	report := read(true)
	if read(false).Access != nil || report.Access == nil || report.Access.Key == "" || report.Access.Scope == "" {
		t.Fatal("设备授权必须按需返回")
	}
	scope := report.Access.Scope
	start := domain.DrillCommand{Action: "start", ID: uuid.NewString(), Set: &domain.DrillSet{Title: "限时训练", Mode: "exam", Minutes: 1, Scene: "Go", Items: report.Starter[:1]}}
	send(start, "", 200)
	download(start.ID, "1", scope, 409)
	draft := domain.DrillCommand{Action: "draft", ID: uuid.NewString(), Base: start.ID, Answer: "B", Raw: "good"}
	owner = "乙"
	send(draft, scope, 403)
	if read(true).Access.Scope == scope || read(false).Sessions[0].Head != start.ID {
		t.Fatal("账户切换后沿用原身份或进度被覆盖")
	}
	owner = "甲"
	// 隔离测试库中没有并发写者。独立 DDL 在两次请求之间模拟短暂故障，回滚后同号重试必须成功。
	if _, err := st.wb.DB().Exec("CREATE TRIGGER reject_drill BEFORE INSERT ON practice_drills BEGIN SELECT RAISE(ABORT,'临时失败'); END"); err != nil {
		t.Fatal(err)
	}
	send(draft, scope, 503)
	if _, err := st.wb.DB().Exec("DROP TRIGGER reject_drill"); err != nil {
		t.Fatal(err)
	}
	send(draft, scope, 200)
	stale := draft
	stale.ID = uuid.NewString()
	send(stale, scope, 409)
	now = now.Add(2 * time.Minute)
	submit := domain.DrillCommand{Action: "submit", ID: uuid.NewString(), Base: draft.ID, Answer: "B", Raw: "good"}
	send(submit, scope, 200)
	owner = "乙"
	send(submit, scope, 403)
	owner = "甲"
	send(submit, scope, 200)
	submit.Answer = "A"
	send(submit, scope, 409)
	attempts := read(false).Attempts
	a := attempts[submit.ID]
	if len(attempts) != 1 || a == nil || a.Answer != "B" || !a.Overtime || a.Status == "passed" || a.At != now.Unix() {
		t.Fatal("超时补交应保留唯一的原作答且不算独立通过", a)
	}

	// 先独立通过另一题，保证抽查会话能按真实业务约束开启，再验证禁止预下载。
	passed := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "独立训练", Mode: "strict", Scene: "Go", Items: report.Starter[1:2]}}
	send(passed, scope, 200)
	send(domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: passed.ID, Answer: "错", Raw: "good"}, scope, 200)
	for _, mode := range []string{"strict", "diagnose"} {
		limited := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "受限试卷", Mode: mode, Scene: "Go", Spot: mode == "strict", Items: report.Starter[1:2]}}
		send(limited, scope, 200)
		download(limited.ID, "1", scope, 409)
	}
	// 旧试卷引用的题目已发布新版。下载仍须使用组卷时的内容，不能把当前最新版或已披露解析带入离线包。
	q := domain.DrillCommand{ID: uuid.NewString(), Action: "exercise", Exercise: &domain.Exercise{Kind: "blank", Prompt: "原题", Key: "参考", Hint: "提示", Reason: "解释"}}
	send(q, scope, 200)
	paper := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "离线试卷", Mode: "read", Scene: "Go", Items: []string{report.Starter[0], q.ID, report.Starter[2]}}}
	send(paper, scope, 200)
	q.Base, q.ID, q.Exercise.Prompt = q.ID, uuid.NewString(), "改版后"
	send(q, scope, 200)
	download(paper.ID, "3", "", 403)
	owner = "乙"
	download(paper.ID, "3", scope, 403)
	owner = "甲"
	download(paper.ID, "0", scope, 400)
	download(paper.ID, "51", scope, 400)
	download(paper.ID, "4", scope, 409)
	full := download(paper.ID, "3", scope, 200)
	if full.Position != 1 || full.Total != 3 || len(full.Questions) != 3 || len(full.Questions[0].Options) != 4 || full.Questions[1].Prompt != "原题" || full.Questions[1].Version != 1 {
		t.Fatal("下载未遵守原题序或版本", full)
	}
	reveal := domain.DrillCommand{ID: uuid.NewString(), Action: "reveal", Base: paper.ID, Answer: "A", Raw: "hard", Unsure: true}
	send(reveal, scope, 200)
	download(paper.ID, "1", scope, 409)
	part := download(reveal.ID, "2", scope, 200)
	if part.Head != reveal.ID || part.Session != paper.ID || part.Answer != "A" || part.Raw != "hard" || !part.Unsure || len(part.Questions) != 2 {
		t.Fatal("没有保留本人进度或未按范围下载", part)
	}
	first := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: reveal.ID, Answer: "B", Raw: "good"}
	send(first, scope, 200)
	second := download(first.ID, "1", scope, 200)
	if second.Position != 2 || len(second.Questions) != 1 || second.Questions[0].ID != q.Base || second.Answer != "" || second.Raw != "" || second.Unsure || read(false).Attempts[first.ID].Help != 2 {
		t.Fatal("切题后串答或原辅助记录丢失", second)
	}
	pause := domain.DrillCommand{ID: uuid.NewString(), Action: "pause", Base: first.ID}
	send(pause, scope, 200)
	download(pause.ID, "1", scope, 409)
}
