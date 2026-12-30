// 使用可控模型与真实模块数据库验证单次授权。模型不会调用公网，测试输入和配置全部属于一次性目录。
package practice

import (
	"context"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"dashbord/modules/practice/infrastructure"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/syncer"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tutorDouble 是可挂起的模型端口。计数器跨调用协程共享，挂起通道用于在精确时刻撤权或切换模型。
type tutorDouble struct {
	version atomic.Int32
	count   atomic.Int32
	started chan struct{}
	finish  chan struct{}
	fail    bool
}

// Destination 无参数，返回原子读取的模型版本，不访问真实设置，无错误。
func (d *tutorDouble) Destination() (application.TutorRoute, error) {
	return application.TutorRoute{Provider: "test", Model: "model", Site: "http://localhost", Fingerprint: [32]byte{byte(d.version.Load())}}, nil
}

// Generate 接收可取消上下文、预览路由与问题。返回固定答复或中断错误，不根据用户正文改变测试行为。
func (d *tutorDouble) Generate(ctx context.Context, _ application.TutorRoute, _ domain.TutorPrompt) (application.TutorCompletion, error) {
	d.count.Add(1)
	if d.started != nil {
		close(d.started)
		select {
		case <-d.finish:
		case <-ctx.Done():
			return application.TutorCompletion{}, ctx.Err()
		}
	}
	if d.fail {
		return application.TutorCompletion{}, errors.New("供应商私密错误")
	}
	return application.TutorCompletion{Text: `{"answer":"请解释你的选择","basis":"伪造引文","next":"举例"}`, Input: 7, Output: 8}, nil
}

// TestTutorGate 接收测试上下文 t，无返回值。预览后更换身份、目标版本、用途、密钥或请求文本时不应产生外部调用。
func TestTutorGate(t *testing.T) {
	_, st := openTestPracticeStore(t)
	ctx := t.Context()
	d := &tutorDouble{}
	g := &application.TutorGate{}
	defer g.Close()
	id := uuid.NewString()
	goal := domain.Goal{Title: "目标", Subject: "Go", Criteria: "说明机制", Status: "active", Minutes: 10, Nodes: []domain.Node{{ID: "s", Title: "练习", Source: "私密资料", Minutes: 10}}}
	if err := application.ConfirmGoal(ctx, st, application.GoalEdit{ID: id, Operation: id, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	p, err := st.TutorGoal(id)
	if err != nil {
		t.Fatal(err)
	}
	input := domain.TutorInput{Purpose: "coach", Text: "本次手填需求", Mode: "socratic", Goal: id, Version: p.Version}
	// preview 无参数，返回授权号，检查最小资料范围。访问原始定位文字或生成失败立即终止。
	preview := func() string {
		t.Helper()
		v, err := g.Preview(st, d, "a", uuid.NewString(), input)
		if err != nil || strings.Contains(v.Prompt.User, "私密资料") || !strings.Contains(v.Prompt.User, goal.Criteria) {
			t.Fatal("预览范围错误", v, err)
		}
		return v.ID
	}
	// denied 接收身份、授权号与请求，验证未产生请求。无返回值，绕过授权时立即失败。
	denied := func(owner, key string, v domain.TutorInput) {
		t.Helper()
		before := d.count.Load()
		if _, err := g.Run(ctx, st, d, owner, key, v, uuid.NewString); err == nil || d.count.Load() != before {
			t.Fatal("未经授权产生调用")
		}
	}
	key := preview()
	denied("b", key, input)
	altered := input
	altered.Text += "增加材料"
	denied("a", key, altered)
	altered = input
	altered.Mode = "quick"
	denied("a", preview(), altered)
	key = preview()
	d.version.Add(1)
	denied("a", key, input)
	key = preview()
	g.Stop("a", key)
	denied("a", key, input)
	if d.count.Load() != 0 {
		t.Fatal("预览或拒绝导致外发")
	}
	key = preview()
	for range 2 {
		out, err := g.Run(ctx, st, d, "a", key, input, uuid.NewString)
		if err != nil || out.Reply == nil || out.Reply.Basis != "" || !strings.Contains(out.Reply.Inference, "待核对") {
			t.Fatal("回执或引文未校验", out, err)
		}
	}
	if d.count.Load() != 1 {
		t.Fatal("重放回执重复扣费")
	}
	key2 := preview()
	goal.Title = "变更目标"
	if err = application.ConfirmGoal(ctx, st, application.GoalEdit{ID: id, Operation: uuid.NewString(), Version: p.Version, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	denied("a", key2, input)
	denied("a", key, input)
	calls, err := st.tutorCalls("a", false)
	if err != nil || len(calls) != 1 || calls[0].State != "done" || calls[0].Input != 7 {
		t.Fatal(calls, err)
	}
	if other, err := st.tutorCalls("b", false); err != nil || len(other) != 0 {
		t.Fatal("历史跨身份可见")
	}
	// 完整归档和实时同步都不携带调用正文、回执或本机外发许可，正式目标仍在归档内。
	ad := NewPracticeAdapter(st)
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []context.Context{ctx, scope} {
		records, err := ad.ExportAll(c, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			if r.EntityID == key || strings.Contains(string(r.Payload), input.Text) || strings.Contains(string(r.Payload), "请解释你的选择") {
				t.Fatal("导师临时内容进入同步或备份")
			}
		}
	}
}

// TestTutorCancel 接收测试上下文 t，无返回值。用同步信号检查同一身份的并发、撤权和模型切换，不以睡眠猜测执行进度。
func TestTutorCancel(t *testing.T) {
	for _, change := range []string{"stop", "model", "close"} {
		_, st := openTestPracticeStore(t)
		g := &application.TutorGate{}
		d := &tutorDouble{started: make(chan struct{}), finish: make(chan struct{})}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		in := domain.TutorInput{Purpose: "coach", Mode: "strict", Text: "测试"}
		v, err := g.Preview(st, d, "a", uuid.NewString(), in)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		// 并发启动一次请求，返回最终错误到带缓冲通道。取消后不能把迟到的响应交给调用人。
		go func() { _, e := g.Run(ctx, st, d, "a", v.ID, in, uuid.NewString); done <- e }()
		select {
		case <-d.started:
		case <-ctx.Done():
			cancel()
			t.Fatal("未进入模型调用")
		}
		if _, err = g.Run(ctx, st, d, "a", v.ID, in, uuid.NewString); err == nil {
			cancel()
			t.Fatal("允许并发重复提交")
		}
		if !g.Running("a", v.ID) || g.Reconcile(st, "a", v.ID, false) == nil {
			cancel()
			t.Fatal("未结束调用被核销")
		}
		switch change {
		case "stop":
			g.Stop("a", v.ID)
		case "close":
			g.Close()
		case "model":
			d.version.Add(1)
			close(d.finish)
		}
		if err = <-done; err == nil || ctx.Err() != nil {
			cancel()
			t.Fatal("撤权后仍能得到结果或请求未及时取消", change)
		}
		cancel()
		g.Close()
		calls, err := st.tutorCalls("a", false)
		if err != nil || len(calls) != 1 || calls[0].State != "discarded" || d.count.Load() != 1 {
			t.Fatal(change, calls, err)
		}
	}
}

// TestTutorUnknown 接收测试上下文 t，无返回值。中断后保留未知流水，模拟重启后旧授权不能再发请求，供应商错误正文不能泄露。
func TestTutorUnknown(t *testing.T) {
	_, st := openTestPracticeStore(t)
	g := &application.TutorGate{}
	d := &tutorDouble{fail: true}
	in := domain.TutorInput{Purpose: "coach", Mode: "practice", Text: "模拟中断"}
	v, err := g.Preview(st, d, "a", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, gate := range []*application.TutorGate{g, g, {}} {
		if _, err = gate.Run(t.Context(), st, d, "a", v.ID, in, uuid.NewString); err == nil || strings.Contains(err.Error(), "私密") {
			t.Fatal(err)
		}
	}
	calls, err := st.tutorCalls("a", false)
	if err != nil || len(calls) != 1 || calls[0].State != "unknown" || d.count.Load() != 1 {
		t.Fatal(calls, err)
	}
	// 身份不匹配与重复核对不产生更新。合计只反映模型调用，不把手动核对当成第二次调用。
	if g.Reconcile(st, "b", v.ID, true) == nil || g.Reconcile(st, "a", v.ID, false) != nil || g.Reconcile(st, "a", v.ID, true) == nil {
		t.Fatal("核对未按身份或状态隔离")
	}
	if pending, err := st.tutorCalls("a", true); err != nil || len(pending) != 0 {
		t.Fatal("核对后仍待处理", err)
	}
	if calls, err := st.tutorCalls("a", false); err != nil || len(calls) != 1 || calls[0].State != "unknown_free" {
		t.Fatal("丢失中断状态", err)
	}
	totals, err := st.tutorTotals("a", time.Unix(calls[0].Started, 0))
	if err != nil || totals["today"].Missing != 1 || totals["month"].Calls != 1 {
		t.Fatal(totals, err)
	}
}

// tutorSettings 仅向临时内核 AI 实例返回回环测试配置。
type tutorSettings struct{ cfg ai.Settings }

// GetAISettings 无参数，返回本次用例配置，不访问用户数据库，无错误。
func (s tutorSettings) GetAISettings() (ai.Settings, error) { return s.cfg, nil }

// SaveAISettings 接收编辑值及清密钥标志，拒绝测试过程改写配置，返回固定错误。
func (tutorSettings) SaveAISettings(ai.Settings, bool) (ai.Settings, error) {
	return ai.Settings{}, errors.New("只读")
}

// TestTutorRedirect 接收测试上下文 t，无返回值。服务返回保留正文的 307 时不得转发授权或进行第二次尝试。
func TestTutorRedirect(t *testing.T) {
	var n atomic.Int32
	// 回环处理器接收 HTTP 写入器和请求。首次重定向到另一条路径，任何后续请求都会被计数。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1); http.Redirect(w, r, "/other", 307) }))
	defer srv.Close()
	h := infrastructure.HostTutor{Service: ai.New(tutorSettings{cfg: ai.Settings{BaseURL: srv.URL + "/v1", Model: "local", Provider: "openai", APIKey: "secret-value"}})}
	route, err := h.Destination()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(route)
	if err != nil || strings.Contains(string(raw), "secret-value") || strings.Contains(string(raw), "Fingerprint") {
		t.Fatal("预览包含凭据")
	}
	if _, err = h.Generate(t.Context(), route, domain.TutorPrompt{User: "需求", Limit: 10}); err == nil || n.Load() != 1 {
		t.Fatal("错误转发或重复调用", err, n.Load())
	}
}

// TestTutorFollowup 接收测试上下文 t，无返回值。只有同一身份、模型、用途及范围能引用上一轮，撤权后待发送的追问一并取消。
func TestTutorFollowup(t *testing.T) {
	_, st := openTestPracticeStore(t)
	d := &tutorDouble{}
	g := &application.TutorGate{}
	defer g.Close()
	in := domain.TutorInput{Purpose: "diagnose", Text: "如何开始学习 Go"}
	first, err := g.Preview(st, d, "a", uuid.NewString(), in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Run(t.Context(), st, d, "a", first.ID, in, uuid.NewString)
	if err != nil || out.Reply == nil {
		t.Fatal(err)
	}
	next := domain.TutorInput{Purpose: "diagnose", Text: "我的解释", Previous: first.ID, Quote: out.Reply.Answer}
	// check 接收身份与追问内容，确认拒绝不满足约束的请求。无返回值，错误放行时测试失败。
	check := func(owner string, v domain.TutorInput) {
		t.Helper()
		if _, err := g.Preview(st, d, owner, uuid.NewString(), v); err == nil {
			t.Fatal("追问范围校验失败")
		}
	}
	check("b", next)
	other := next
	other.Purpose, other.Mode = "coach", "quick"
	check("a", other)
	d.version.Add(1)
	check("a", next)
	d.version.Add(-1)
	proposed, err := g.Preview(st, d, "a", uuid.NewString(), next)
	if err != nil || !strings.Contains(proposed.Prompt.User, next.Quote) {
		t.Fatal("预览缺失引文", err)
	}
	g.Stop("a", first.ID)
	if _, err = g.Run(t.Context(), st, d, "a", proposed.ID, next, uuid.NewString); err == nil || d.count.Load() != 1 {
		t.Fatal("撤权后继续发送")
	}
}
