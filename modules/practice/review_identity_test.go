// 验证同卡多个挖空的评分归属，以及离线更正与三种策略的回放规则。仅使用临时库，不引入额外同步实体。
package practice

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestClozeScheduleIdentity 接收测试上下文 t（*testing.T），无返回值。交换编号后撤销第一项，再将修改答案的版本另存。
// 每一步均通过正式写事务与独立读取核对，防止内存中的旧卡面掩盖持久化错误。身份漂移、串分或重复拆卡均失败。
func TestClozeScheduleIdentity(t *testing.T) {
	_, st := openTestPracticeStore(t)
	m := &Module{Store: st}
	deck, err := st.SavePracticeDeck(PracticeDeck{Name: "复习"})
	if err != nil {
		t.Fatal(err)
	}
	card, err := st.SavePracticeCard(PracticeCard{DeckID: deck.ID, Kind: "cloze", Front: "{{c1::甲}}和{{c2::乙}}", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	first := PracticeCardReview{ID: uuid.NewString(), CardID: card.ID, Cloze: 1, ReviewedAt: now.AddDate(0, 0, -60), Grade: "again"}
	second := PracticeCardReview{ID: uuid.NewString(), CardID: card.ID, Cloze: 2, ReviewedAt: first.ReviewedAt, Grade: "easy"}
	for _, r := range []PracticeCardReview{second, first, second} {
		if _, err = st.AddPracticeCardReview(r); err != nil {
			t.Fatal(err)
		}
	}
	// schedule 接收挖空号 n（int），从真实复习队列提取该单元排期。不存在或多计时终止测试。
	schedule := func(n int) ScheduleState {
		t.Helper()
		due, _, _, _, _, _ := m.cardReviewUnits(now, m.reviewWindow(now))
		for _, u := range due {
			if u.Card.ID == card.ID && u.Cloze == n && u.Schedule.TotalCount == 1 {
				return u.Schedule
			}
		}
		t.Fatal("排期丢失或重复", n, due)
		return ScheduleState{}
	}
	original := schedule(2)
	if original.LastGrade != "easy" || schedule(1).LastGrade != "again" {
		t.Fatal("同卡不同挖空的评分串用")
	}
	req := clozeRequest{Base: *card, Draft: *card}
	req.Draft.Front = "{{c1::乙::后者}}和{{c2::甲}}"
	plan, err := domain.PlanClozeEdit("cloze", card.Front, "cloze", req.Draft.Front)
	if err != nil || plan.Preserved != "{{c2::乙::后者}}和{{c1::甲}}" {
		t.Fatal(plan, err)
	}
	view, err := st.previewCloze(context.Background(), req, plan, "reorder")
	if err != nil || view.Total != 2 || view.Reviews[1] != 1 || view.Reviews[2] != 1 {
		t.Fatal(view, err)
	}
	updated, err := st.saveCloze(req, plan, "preserve", "reorder")
	if err != nil || updated.Front != plan.Preserved {
		t.Fatal(updated, err)
	}
	if _, err = st.saveCloze(req, plan, "preserve", "reorder"); err == nil {
		t.Fatal("旧预览覆盖了已经更新的卡面")
	}
	if err = st.DeletePracticeCardReview(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.AddPracticeCardReview(first); !errors.Is(err, errReviewVoided) {
		t.Fatal("重发复活撤销的评分", err)
	}
	if !reflect.DeepEqual(original, schedule(2)) {
		t.Fatal("撤销另一挖空改变了第二项的排期")
	}
	req = clozeRequest{Base: *updated, Draft: *updated}
	req.Draft.Front = "{{c2::丙}}和{{c1::甲}}"
	plan, err = domain.PlanClozeEdit("cloze", updated.Front, "cloze", req.Draft.Front)
	if err != nil || plan.Preserved != "" || plan.Reason == "" {
		t.Fatal(plan, err)
	}
	var id string
	for range 2 {
		split, err := st.saveCloze(req, plan, "split", "changed")
		if err != nil || split.ID == card.ID || id != "" && split.ID != id {
			t.Fatal(split, err)
		}
		id = split.ID
		if rows, err := st.ListPracticeCardReviews(id); err != nil || len(rows) != 0 {
			t.Fatal("拆分复制评分", rows, err)
		}
	}
}

// TestReviewBranchReplay 接收测试上下文 t（*testing.T），无返回值。两端离线更正同一成绩，核对后只允许一次正式评分。
// 三种策略均使用相同的同秒事件，反序并重发时必须复现同一排期。分支不全、重放计数或到期时间变化均失败。
func TestReviewBranchReplay(t *testing.T) {
	a := domain.RatingChanges{{ID: "a", Depth: 1, Grade: "again", Reason: "误触"}}
	b := domain.RatingChanges{{ID: "b", Depth: 1, Grade: "easy", Reason: "核对"}}
	left, err := a.Merge(b)
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.Merge(a)
	if err != nil || !reflect.DeepEqual(left, right) {
		t.Fatal(left, right, err)
	}
	grade, heads := left.Effective("good")
	if grade != "again" || !slices.Equal(heads, []string{"a", "b"}) {
		t.Fatal(grade, heads)
	}
	resolve := domain.RatingChange{ID: "c", Depth: 2, Parents: []string{"b"}, Grade: "hard", Reason: "重新核对两个分支"}
	if _, err = left.Append(resolve, "good"); err == nil {
		t.Fatal("允许旧页面覆盖未查看的分支")
	}
	resolve.Parents = heads
	left, err = left.Append(resolve, "good")
	if err != nil {
		t.Fatal(err)
	}
	grade, heads = left.Effective("good")
	if grade != "hard" || !slices.Equal(heads, []string{"c"}) {
		t.Fatal(grade, heads)
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	x := ReviewEvent{ID: "a", At: now.AddDate(0, 0, -1), Grade: grade}
	y := ReviewEvent{ID: "b", At: x.At, Grade: "good"}
	z := ReviewEvent{ID: "c", At: now, Grade: "easy"}
	for _, policy := range []domain.ReviewPolicy{domain.DefaultPolicy(false), domain.DefaultPolicy(true), {Algorithm: "fixed", Version: "1", Days: []int{1, 3, 7}, Failure: "step"}} {
		chronological := replayUnit(policy, []ReviewEvent{x, y, z}, now)
		merged := replayUnit(policy, []ReviewEvent{z, y, x, y, z}, now)
		if merged.TotalCount != 3 || merged.LastID != "c" || !reflect.DeepEqual(chronological, merged) {
			t.Fatal(policy.Algorithm, chronological, merged)
		}
	}
}
