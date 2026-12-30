// 用真实训练仓储和本地替身校验揭晓前的提示授权，覆盖越级、冲突、失效及不可信输出。
package practice

import (
	"context"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// guideModel 使用既有测试路由，只返回测试给定的编号或违规文本，不访问外部服务。
type guideModel struct {
	tutorDouble
	output string
}

// Generate 接收可取消的上下文 ctx、测试路由和提示。核对发送时授权后返回测试响应，失效时拒绝计数并返回错误。
func (m *guideModel) Generate(ctx context.Context, _ application.TutorRoute, _ domain.TutorPrompt) (application.TutorCompletion, error) {
	if err := application.CheckTutorSend(ctx); err != nil {
		return application.TutorCompletion{}, err
	}
	m.count.Add(1)
	return application.TutorCompletion{Text: m.output}, nil
}

// TestTutorHintGate 接收测试上下文 t，无返回值。提前披露、重复计费、越级申请或辅助未降级时立即失败。
func TestTutorHintGate(t *testing.T) {
	_, st := openTestPracticeStore(t)
	ctx := t.Context()
	var gate application.TutorGate
	defer gate.Close()
	model := &guideModel{}
	// submit 接收训练意图 cmd，在单次真实写事务中登记事件及同步意图，返回版本号。持久化或校验失败即终止。
	submit := func(cmd domain.DrillCommand) string {
		t.Helper()
		cmd.ID = uuid.NewString()
		// 写入回调接收当前事务 u，返回事件和写入错误，提交后才允许开放该版本的引导。
		saved, err := localWrite(st, func(u *Store) (domain.DrillEvent, error) { return application.SubmitDrill(u, cmd, time.Now()) })
		if err != nil {
			t.Fatal(err)
		}
		return saved.ID
	}
	q := domain.ChannelQuestions()[0]
	session := submit(domain.DrillCommand{Action: "start", Set: &domain.DrillSet{Scene: "Go", Title: "推演", Mode: "strict", Items: []string{q.ID}}})
	in := domain.TutorInput{Purpose: "hint", Text: "我不确定关闭的时机", Source: &domain.TutorSource{Kind: "hint_focus", ID: session, Heads: []string{session}}}
	// preview 接收是否应当成功的标志 ok，返回单次授权号，资料越界或错误接受请求时失败。
	preview := func(ok bool) string {
		t.Helper()
		p, err := gate.Preview(st, model, "user", uuid.NewString(), in)
		if (err == nil) != ok || ok && (p.Prompt.User != in.Text || p.Prompt.Limit != 128) {
			t.Fatal(p, err)
		}
		return p.ID
	}
	preview(false)
	hint := submit(domain.DrillCommand{Action: "hint", Base: session, Answer: "B"})
	in.Source.Heads = []string{hint}
	in.Source.Kind = "hint_check"
	preview(false)
	in.Source.Kind = "hint_focus"
	in.Mode = "quick"
	preview(false)
	in.Mode = ""
	in.Memories = []domain.MemoryRef{{ID: uuid.NewString()}}
	preview(false)
	in.Memories = nil
	for _, bad := range []string{`{"guide":"trace","answer":"B"}`, `{"guide":"minimal"}`, `{"guide":"答案是 B"}`} {
		model.output = bad
		if result, err := gate.Run(ctx, st, model, "user", preview(true), in, uuid.NewString); err == nil || result.Guide != "" || result.Reply != nil {
			t.Fatal("展示了不合法的推荐", result)
		}
	}
	model.output = `{"guide":"trace"}`
	id := preview(true)
	n := model.count.Load()
	for range 2 {
		result, err := gate.Run(ctx, st, model, "user", id, in, uuid.NewString)
		if err != nil || result.Guide != "trace" || result.Reply != nil || model.count.Load() != n+1 {
			t.Fatal(result, err)
		}
	}
	// 模型只推荐方法。主动确认训练步骤后，旧预览及其缓存结果都不能在新分支重用。
	stale := preview(true)
	focus := submit(domain.DrillCommand{Action: "hint", Guide: "trace", Base: hint, Answer: "B"})
	for _, old := range []string{id, stale} {
		if _, err := gate.Run(ctx, st, model, "user", old, in, uuid.NewString); err == nil || model.count.Load() != n+1 {
			t.Fatal("旧分支仍可取得推荐或重新发送")
		}
	}
	in.Source.Heads = []string{focus}
	preview(false)
	in.Source.Kind = "hint_check"
	model.output = `{"guide":"minimal"}`
	result, err := gate.Run(ctx, st, model, "user", preview(true), in, uuid.NewString)
	if err != nil || result.Guide != "minimal" {
		t.Fatal(result, err)
	}
	check := submit(domain.DrillCommand{Action: "hint", Guide: result.Guide, Base: focus, Answer: "B"})
	in.Source.Heads = []string{check}
	preview(false)
	finished := submit(domain.DrillCommand{Action: "submit", Base: check, Answer: "B", Raw: "easy"})
	b, err := st.DrillBoard()
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Attempts[finished]; got == nil || got.Status != "assisted" || got.Grade != "hard" || len(got.Guides) != 2 {
		t.Fatal(got)
	}
}
