// 两个临时工作区重演同一条学习路径。导师使用本机替身，确认过的学习事实可接续，外发票据和临时回复不能迁移。
package practice

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestTutorLearningJourney 接收测试上下文 t（*testing.T），无返回值。无模型的主路径受阻或开启导师后结果越权时失败。
func TestTutorLearningJourney(t *testing.T) {
	t.Run("无模型", func(t *testing.T) { verifyLearningJourney(t, false) })
	t.Run("按次讲解", func(t *testing.T) { verifyLearningJourney(t, true) })
}

// verifyLearningJourney 接收测试上下文 t 和是否启用导师 enabled（bool）。无返回值，正式学习数据、跨端恢复或调用次数异常时失败。
func verifyLearningJourney(t *testing.T, enabled bool) {
	t.Helper()
	_, st := openTestPracticeStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	day := domain.Day{Date: now.Format(time.DateOnly), Zone: "UTC"}
	id, concept := uuid.NewString(), uuid.NewString()
	goal := domain.Goal{Title: "理解关闭流程", Subject: "Go", Criteria: "正确区分队列和关闭状态", Status: "active", Minutes: 10, Nodes: []domain.Node{{ID: uuid.NewString(), Title: "写出结果", Minutes: 10, ConceptID: concept, Concept: "关闭"}}}
	if err := application.ConfirmGoal(ctx, st, application.GoalEdit{ID: id, Operation: id, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	goals, err := st.StudyGoals()
	if err != nil {
		t.Fatal(err)
	}
	agenda, err := domain.ReplayStudy(day, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := agenda.Suggest(10, goals, nil).Plan
	if len(plan.Items) != 1 {
		t.Fatal("未生成本地计划", plan)
	}
	// 在与真实请求相同的写事务中采纳计划，核对来源和版本后统一提交事件与同步意图。
	_, err = localWrite(st, func(u *Store) (domain.StudyEvent, error) {
		return application.RecordStudy(ctx, u, domain.StudyEvent{ID: uuid.NewString(), Day: day, Plan: &plan}, now, uuid.NewString())
	})
	if err != nil {
		t.Fatal(err)
	}
	// submit 接收目标工作区 dst（*Store）和作答命令 cmd（domain.DrillCommand），返回已提交版本号。写入失败终止；逐次提交以便验证中途恢复。
	submit := func(dst *Store, cmd domain.DrillCommand) string {
		t.Helper()
		cmd.ID = uuid.NewString()
		// 工作单元持有当前版本，操作与证据要么同时提交，要么回滚。
		saved, err := localWrite(dst, func(u *Store) (domain.DrillEvent, error) { return application.SubmitDrill(u, cmd, now) })
		if err != nil {
			t.Fatal(err)
		}
		return saved.ID
	}
	set := domain.DrillSet{Scene: "Go", Title: "关闭", Concept: concept, Mode: "strict", Items: []string{domain.ChannelQuestions()[0].ID}}
	session := submit(st, domain.DrillCommand{Action: "start", Set: &set})
	hint := submit(st, domain.DrillCommand{Action: "hint", Base: session, Answer: "A"})
	revealed := submit(st, domain.DrillCommand{Action: "reveal", Base: hint, Answer: "A"})
	gate := &application.TutorGate{}
	defer gate.Close()
	model := &tutorDouble{}
	input := domain.TutorInput{Purpose: "guidance", Mode: "quick", Text: "未保存的首轮材料", Source: &domain.TutorSource{Kind: "revealed", ID: session, Heads: []string{revealed}}}
	if enabled {
		receipt := verifyGuidanceTurns(t, st, gate, model, input)
		// 同一题在保存进度后依然是已看过答案的可讲解题，但不能跨版本引用旧回答。先核实新版本本身确实可以获授权。
		revealed = submit(st, domain.DrillCommand{Action: "draft", Base: revealed, Answer: "B", Raw: "easy"})
		updated := input
		updated.Mode = "socratic"
		updated.Source = &domain.TutorSource{Kind: "revealed", ID: session, Heads: []string{revealed}}
		fresh, err := gate.Preview(st, model, "user", uuid.NewString(), updated)
		if err != nil {
			t.Fatal(err)
		}
		gate.Stop("user", fresh.ID)
		updated.Previous, updated.Quote = receipt, "解释你的选择"
		if _, err := gate.Preview(st, model, "user", uuid.NewString(), updated); err == nil {
			t.Fatal("同一题修订后仍可复用旧回答")
		}
	} else if _, err = gate.Preview(st, nil, "user", uuid.NewString(), input); err == nil {
		t.Fatal("无模型时允许预览")
	}
	first := submit(st, domain.DrillCommand{Action: "submit", Base: revealed, Answer: "B", Raw: "easy"})
	board, err := st.DrillBoard()
	if err != nil || board.Attempts[first].Grade != "again" || board.Attempts[first].Help != 2 {
		t.Fatal("切换教学方式后清除了辅助记录", err)
	}
	card, err := st.SavePracticeCard(PracticeCard{Front: "接收关闭的通道", Back: "先读出缓冲值", Kind: "qa", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.AddPracticeCardReview(PracticeCardReview{CardID: card.ID, Grade: "good", ReviewedAt: now}); err != nil {
		t.Fatal(err)
	}
	set.Mode, set.Retry = "retest", []string{first}
	retest := submit(st, domain.DrillCommand{Action: "start", Set: &set})
	// 首端停在复测中途。两端均为独占临时库；快照由适配器在一致读事务中导出，在接收端独立事务内整体还原。
	_, peer := openTestPracticeStore(t)
	records, err := NewPracticeAdapter(st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if bytes.Contains(r.Payload, []byte(input.Text)) || bytes.Contains(r.Payload, []byte("请解释你的选择")) {
			t.Fatal("未确认对话被同步", r.EntityType)
		}
	}
	if _, err = NewPracticeAdapter(peer).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if calls, err := peer.tutorCalls("user", false); err != nil || len(calls) != 0 {
		t.Fatal("本机账本跨设备恢复", err)
	}
	if reviews, err := peer.ListPracticeCardReviews(card.ID); err != nil || len(reviews) != 1 {
		t.Fatal("复习记录缺失", err)
	}
	// 首次采纳会同时创建学习日和计划修订。按真实读取路径重放，比较版本和任务，不能把事件总数当作计划条数。
	// 计划版本由整条修订历史计算。两端对同一组事实应得出相同版本，即使同步到达的顺序不同。
	source, err := st.StudyHistory()
	if err != nil {
		t.Fatal(err)
	}
	adopted, err := domain.ReplayStudy(day, source)
	if err != nil || adopted.Plan == nil || len(adopted.Plan.Items) != 1 {
		t.Fatal("原计划未采纳", err)
	}
	history, err := peer.StudyHistory()
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := domain.ReplayStudy(day, history)
	if err != nil || resumed.Plan == nil || resumed.Version != adopted.Version || !slices.Equal(resumed.Plan.Items, adopted.Plan.Items) {
		t.Fatal("已采纳计划未接续", err)
	}
	proof := submit(peer, domain.DrillCommand{Action: "submit", Base: retest, Answer: "B", Raw: "good"})
	completed, err := peer.drills(now)
	if err != nil || completed.Attempts[first].Resolution != proof {
		t.Fatal("接续复测未解决原题", err)
	}
	// 使用同一事务内的报告输入和保存操作，确保汇总与正式记录一致，禁用模型时仍可完成。
	report, err := localWrite(peer, func(u *Store) (domain.StudyReport, error) {
		in, e := u.PeriodInput(day)
		if e != nil {
			return domain.StudyReport{}, e
		}
		r, e := in.BuildReport(domain.ReportScope{Kind: "daily", Day: day}, now)
		if e == nil {
			_, e = u.SavePeriod(r)
		}
		return r, e
	})
	if err != nil || report.Stats.Attempts != 2 || report.Stats.Passed != 1 || report.Stats.Recalls != 1 {
		t.Fatal("日报与原始事实不符", report.Stats, err)
	}
	if saved, err := peer.storedReport(report.ID, false); err != nil || saved.Stats != report.Stats {
		t.Fatal("正式摘要无法读取", err)
	}
	if !enabled && model.count.Load() != 0 {
		t.Fatal("本地学习触发了模型")
	}
}

// verifyGuidanceTurns 接收测试上下文、隔离仓储、内存授权服务、替身和已揭晓题目的输入，返回最后一轮回执号（string）。冒用上轮授权或越界外发时失败。
func verifyGuidanceTurns(t *testing.T, st *Store, gate *application.TutorGate, model *tutorDouble, in domain.TutorInput) string {
	t.Helper()
	// ask 接收本次输入 q，返回独立回执号。预览与生成必须成功，每种方式都需单独确认。
	ask := func(q domain.TutorInput) string {
		t.Helper()
		p, err := gate.Preview(st, model, "user", uuid.NewString(), q)
		if err != nil {
			t.Fatal(err)
		}
		if q.Previous != "" && strings.Contains(p.Prompt.User, in.Text) {
			t.Fatal("追问附带了首轮正文")
		}
		out, err := gate.Run(t.Context(), st, model, "user", p.ID, q, uuid.NewString)
		if err != nil || out.Reply == nil {
			t.Fatal(err)
		}
		return p.ID
	}
	for _, mode := range []string{"socratic", "feynman", "principles", "analogy", "practice", "source", "interviewer", "strict", "quick"} {
		in.Mode = mode
		id := ask(in)
		if mode != "quick" {
			continue
		}
		next := in
		next.Text, next.Previous, next.Quote = "我来更正一个反例", id, "解释你的选择"
		invalid := next
		invalid.Quote = "非原文"
		if _, err := gate.Preview(st, model, "user", uuid.NewString(), invalid); err == nil {
			t.Fatal("接受伪造的上轮讲解")
		}
		invalid = next
		invalid.Mode = "socratic"
		if _, err := gate.Preview(st, model, "user", uuid.NewString(), invalid); err == nil {
			t.Fatal("切换方式复用了引文")
		}
		ask(next)
		pending, err := gate.Preview(st, model, "user", uuid.NewString(), next)
		if err != nil {
			t.Fatal(err)
		}
		gate.Stop("user", id)
		if _, err = gate.Run(t.Context(), st, model, "user", pending.ID, next, uuid.NewString); err == nil {
			t.Fatal("撤回后仍可发送")
		}
	}
	in.Mode = "socratic"
	last := ask(in)
	if model.count.Load() != 11 {
		t.Fatal("未经确认外发或授权未生效", model.count.Load())
	}
	return last
}
