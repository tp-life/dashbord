// 历史引用回归使用临时独占数据库，只通过学习仓储和应用用例创建来源，不使用真实学习记录。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"testing"
	"time"
)

// TestGoalRecordLifecycle 接收测试上下文 t，无返回值。检查选择、保存、重试和来源撤回的先后顺序，错误立即终止。
func TestGoalRecordLifecycle(t *testing.T) {
	_, s := openTestPracticeStore(t)
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	// review 接收卡片来源类别，返回评分的稳定引用。仓储负责串行写入，临时实例无需外层锁，错误即终止测试。
	review := func(kind string) domain.GoalRecord {
		t.Helper()
		c, err := s.SavePracticeCard(PracticeCard{Front: "隐私卡", Back: "原答案", SourceKind: kind})
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.AddPracticeCardReview(PracticeCardReview{CardID: c.ID, Grade: "good", ReviewedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		return domain.GoalRecord{Kind: "card_review", ID: r.ID}
	}
	excluded, visible := review("interview"), review("manual")
	for _, q := range []recordQuery{{}, {Refs: []domain.GoalRecord{visible, excluded}}} {
		rows, err := s.goalRecordsForReview(q)
		if err != nil || len(rows) != 1 || rows[0].GoalRecord != visible {
			t.Fatal("可见范围错误", rows, err)
		}
	}
	id := uuid.NewString()
	cmd := application.GoalEdit{ID: id, Operation: id, Goal: domain.Goal{Title: "复习", Subject: "并发", Criteria: "独立完成", Status: "active", Minutes: 30, Nodes: []domain.Node{{ID: "n", Title: "闭卷回忆", Minutes: 5, Record: &excluded}}}}
	// confirm 接收预期是否成功，与应用层校验和事务检查的结果比较，无返回值，不符合预期即失败。
	confirm := func(ok bool) {
		t.Helper()
		if err := application.ConfirmGoal(t.Context(), s, cmd); (err == nil) != ok {
			t.Fatal("关联检查结果错误", ok, err)
		}
	}
	confirm(false)
	cmd.Goal.Nodes[0].Record = &visible
	confirm(true)
	if err := s.DeletePracticeCardReview(visible.ID); err != nil {
		t.Fatal(err)
	}
	// 丢失回执后即使来源已撤回，同号重发也应认出之前已写入的内容。再修改标题不能追加另一份原成绩。
	confirm(true)
	all, err := s.StudyGoals()
	if err != nil || len(all) != 1 || len(all[0].History) != 1 {
		t.Fatal(all, err)
	}
	cmd.Version, cmd.Operation = all[0].Version, uuid.NewString()
	cmd.Goal.Title = "改名保留引用"
	confirm(true)
	all, err = s.StudyGoals()
	if err != nil || len(all) != 1 || len(all[0].History) != 2 {
		t.Fatal(all, err)
	}
	cmd.Version, cmd.Operation = all[0].Version, uuid.NewString()
	cmd.Goal.Nodes[0].Record = nil
	confirm(true)
	all, err = s.StudyGoals()
	if err != nil || len(all) != 1 || len(all[0].History) != 3 {
		t.Fatal(all, err)
	}
	cmd.Version, cmd.Operation = all[0].Version, uuid.NewString()
	cmd.Goal.Nodes[0].Record = &visible
	confirm(false)
	if rows, err := s.goalRecordsForReview(recordQuery{}); err != nil || len(rows) != 0 {
		t.Fatal("撤销评分被重建", rows, err)
	}
}
