// 在真实事务和本地模型替身之间验证依据授权。所有原题、卡面和手写内容均为临时数据。
package practice

import (
	"context"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"
)

// TestMemoryBasisLifecycle 接收测试上下文 t，无返回值。覆盖版本绑定、在途撤回、混合依据重建、禁止改写原始记录和全部撤回后的降级。
func TestMemoryBasisLifecycle(t *testing.T) {
	_, s := openTestPracticeStore(t)
	model := &tutorDouble{started: make(chan struct{}), finish: make(chan struct{})}
	m := Module{Store: s, Tutor: model}
	defer m.Close()
	// change 接收明确指令和预期结果，返回当前许可。模拟与 HTTP 入口相同的事务边界，失败不得改变已确认的许可。
	change := func(c application.MemoryCommand, ok bool) application.MemoryAccess {
		t.Helper()
		// 写事务回调接收仓储 u，返回应用用例结果，生成操作号与当前时间，不在事务内调用模型。
		err := s.write(func(u *Store) error { return application.ManageMemory(u, "owner", c, uuid.NewString(), time.Now()) })
		if (err == nil) != ok {
			t.Fatal("保存结果错误", err)
		}
		a, err := s.MemoryAccess("owner")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	access := change(application.MemoryCommand{Action: "access", Access: application.MemoryAccess{Enabled: true}}, true)
	var refs []domain.MemorySource
	for _, grade := range []string{"hard", "good"} {
		card, err := s.SavePracticeCard(PracticeCard{Front: "不应外发的卡面" + grade, Back: "答案原文", SourceKind: "manual"})
		if err != nil {
			t.Fatal(err)
		}
		review, err := s.AddPracticeCardReview(PracticeCardReview{CardID: card.ID, Grade: grade, ReviewedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.goalRecordsForReview(recordQuery{Refs: []domain.GoalRecord{{Kind: "card_review", ID: review.ID}}})
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		refs = append(refs, domain.MemorySource{GoalRecord: rows[0].GoalRecord, Version: rows[0].Stamp})
	}
	id := uuid.NewString()
	edit := application.MemoryCommand{Action: "review", ID: id, Access: access, Days: 1, Fact: domain.MemoryFact{Text: "我希望先练边界", Source: "自写依据", Purpose: "coach", Category: "habit", Records: refs}, Allow: []string{refs[0].Version, refs[1].Version}}
	// 错误版本不能静默绑定。未授权的新来源也必须在当前可见集合内。
	bad := edit
	bad.Fact.Records = []domain.MemorySource{refs[0], refs[0]}
	change(bad, false)
	bad.Allow = nil
	bad.Fact.Records = []domain.MemorySource{{GoalRecord: refs[0].GoalRecord, Version: refs[1].Version}}
	change(bad, false)
	change(edit, true)
	// selectOne 无参数，返回当前可用版本。选择器不得把来源、标识或卡面附加给模型。
	selectOne := func() memoryItem {
		t.Helper()
		rows, err := s.memoryItems("owner", "coach", "")
		if err != nil || len(rows) != 1 || len(rows[0].Heads[0].Records) > 0 || rows[0].Heads[0].Source != "" {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	both := selectOne()
	in := domain.TutorInput{Purpose: "coach", Text: "下一步", Mode: "quick", Access: access.Revision, Memories: []domain.MemoryRef{{ID: id, Version: both.Version}}}
	p, err := m.tutorGate.Preview(s, model, "owner", uuid.NewString(), in)
	if err != nil || !strings.Contains(p.Prompt.User, "2 次有效评级，其中 1 次困难") || strings.Contains(p.Prompt.User, "卡面") || strings.Contains(p.Prompt.User, "自写依据") {
		t.Fatal(p, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	// 无参协程运行本地可取消调用，结果经通道传回。只有服务确实开始接收后才撤回，避免计时碰运气。
	go func() { _, err := m.tutorGate.Run(ctx, s, model, "owner", p.ID, in, uuid.NewString); stopped <- err }()
	select {
	case <-model.started:
	case <-ctx.Done():
		t.Fatal("模型没有启动")
	}
	if err = s.DeletePracticeCardReview(refs[0].ID); err != nil {
		t.Fatal(err)
	}
	m.emitChanged()
	if err = <-stopped; err == nil || ctx.Err() != nil {
		t.Fatal("撤回评分没有取消在途请求", err)
	}
	if _, err = m.tutorGate.Preview(s, model, "owner", uuid.NewString(), in); err == nil {
		t.Fatal("旧版本在来源失效后仍允许使用")
	}
	remaining := selectOne()
	if remaining.Version == both.Version || !strings.Contains(remaining.Insight, "1 次有效评级，其中 0 次困难") {
		t.Fatal(remaining)
	}
	all, _, err := s.MemoryList()
	if err != nil || len(all) != 1 {
		t.Fatal(err)
	}
	cmd := application.MemoryCommand{Access: access, ID: id, Action: "revoke", Version: all[0].Version(), Stamp: refs[1].Version}
	updated := change(cmd, true)
	cmd.Action = "grant"
	change(cmd, false)
	if rows, err := s.memoryItems("owner", "coach", ""); err != nil || len(rows) != 0 {
		t.Fatal("全部依据失效仍可召回", err)
	}
	if rows, err := s.memoryItems("owner", "", ""); err != nil || len(rows) != 1 || rows[0].Insight != "" || rows[0].Heads[0].Text != edit.Fact.Text {
		t.Fatal("手写内容丢失或旧推断残留", err)
	}
	if _, err = s.GetPracticeCardReview(refs[1].ID); err != nil {
		t.Fatal("撤权删除了原版评分", err)
	}
	cmd.Access = updated
	cmd.Stamp = refs[0].Version
	change(cmd, false)
	cmd.Stamp = refs[1].Version
	updated = change(cmd, true)
	if selectOne().Version != remaining.Version {
		t.Fatal("同一份合法依据没有确定性重建")
	}
	updated.Enabled = false
	updated = change(application.MemoryCommand{Action: "access", Access: updated}, true)
	updated.Enabled = true
	change(application.MemoryCommand{Action: "access", Access: updated}, true)
	if rows, err := s.memoryItems("owner", "coach", ""); err != nil || len(rows) != 0 {
		t.Fatal("全局开关恢复了旧许可", err)
	}
}
