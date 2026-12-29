// 复习撤销回归只使用本模块临时库，模拟未授权面试同步的设备收到无正文的删除消息。
package practice

import (
	"errors"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// TestReviewDeletionScope 接收 t（*testing.T），无返回值。普通撤销必须生效，面试复习即使被伪造父项也不能删除。
func TestReviewDeletionScope(t *testing.T) {
	_, st := openTestPracticeStore(t)
	ad := NewPracticeAdapter(st)
	for _, source := range []string{"note", "interview"} {
		card, err := st.SavePracticeCard(PracticeCard{Front: "测试", Back: "答案", SourceKind: source, SourceID: "isolated"})
		if err != nil {
			t.Fatal(err)
		}
		r, err := st.AddPracticeCardReview(PracticeCardReview{CardID: card.ID, Grade: "good"})
		if err != nil {
			t.Fatal(err)
		}
		rec := syncer.ChangeRecord{EntityType: "card_review", EntityID: r.ID, Deleted: true, HLC: "1900000000000-00001-b"}
		if source == "interview" {
			rec.Payload = []byte(`{"card_id":"other"}`)
		}
		res, err := ad.ApplyRemote(t.Context(), rec, nil, syncer.ApplyOpts{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.GetPracticeCardReview(r.ID)
		if source == "interview" && (res.Applied || err != nil) || source == "note" && (!res.Applied || !errors.Is(err, ErrNotFound)) {
			t.Fatal("复习撤销权限不符", source, res.Applied, err)
		}
	}
}
