// 使用临时学习库和当前版本的真实模型验证日历，检查读取不会写回排期或泄露学习内容。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestPracticeReviewRisk 接收测试上下文，无返回值。同日重复、未来评分、跨日样本及模型降级不符合约定时失败。
func TestPracticeReviewRisk(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	events := []ReviewEvent{{ID: "a", At: now.AddDate(0, 0, -8), Grade: "good"}, {ID: "b", At: now.AddDate(0, 0, -4), Grade: "good"}, {ID: "c", At: now, Grade: "good"}}
	p := domain.DefaultPolicy(true)
	if st := replayUnit(p, events, now); st.Risk != "steady" {
		t.Fatal(st)
	}
	if st := replayUnit(p, events, now.AddDate(4, 0, 0)); st.Risk != "high" {
		t.Fatal(st)
	}
	if st := replayUnit(domain.DefaultPolicy(false), events, now); st.Risk != "" {
		t.Fatal("旧策略出现概率", st)
	}
	events[2].At = now.AddDate(0, 0, 1)
	if st := replayUnit(p, events, now); st.Risk != "" || st.Pending != 1 {
		t.Fatal(st)
	}
	events[2].At = events[1].At
	if st := replayUnit(p, events, now); st.Risk != "" || st.TotalCount != 3 {
		t.Fatal("同日重复计入独立观察", st)
	}
}

// TestPracticeReviewOutlook 接收测试上下文，无返回值。覆盖挖空、隐私、未来时钟、保护旧排期及同日风险排序，任一条件失败即停止。
func TestPracticeReviewOutlook(t *testing.T) {
	_, st := openTestPracticeStore(t)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	m := Module{Store: st, Now: func() time.Time { return now }}
	c, err := st.SavePracticeCard(PracticeCard{Front: "{{c1::题面甲}} {{c2::题面乙}} {{c3::题面丙}}", Kind: "cloze", SourceKind: "interview"})
	if err != nil {
		t.Fatal(err)
	}
	// 空一只有一次评分。空二经过三天独立练习，最后一次遗忘。两者均在七天前到期，风险较高的空二应先出现。
	for index, offsets := range [][]int{{-8}, {-14, -11, -8}, {-1, 3}} {
		for _, offset := range offsets {
			_, err = st.AddPracticeCardReview(PracticeCardReview{CardID: c.ID, Cloze: index + 1, Grade: "again", ReviewedAt: now.AddDate(0, 0, offset)})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	before := m.dailyCardQueue(now)
	if len(before) != 3 || before[0].Cloze != 2 || before[0].Schedule.Risk != "high" || before[2].Schedule.Pending != 1 {
		t.Fatal("队列分档不正确", before)
	}
	rec := httptest.NewRecorder()
	m.handleReviewOutlook(rec, httptest.NewRequest("GET", "/practice/review/outlook", nil))
	var result domain.ReviewOutlook
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || strings.Contains(rec.Body.String(), "题面") || strings.Contains(rec.Body.String(), c.ID) {
		t.Fatal("日历读取失败或泄露内容", rec.Code)
	}
	if len(result.Days) != 90 || result.Days[0].Due.Cards != 3 || result.Overdue.Cards != 2 || result.High.Cards != 1 || result.Pending.Cards != 1 {
		t.Fatal(result)
	}
	if !reflect.DeepEqual(before, m.dailyCardQueue(now)) {
		t.Fatal("读取日历改变队列")
	}
}
