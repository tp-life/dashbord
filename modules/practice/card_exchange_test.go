// 卡片交换回归使用临时数据库与真实路由处理函数，覆盖预览、确认、冲突和撤销，不接触私人牌组。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/practice/domain"
)

// TestCardExchange 接收测试环境，无返回值。原文丢失、越权导出、部分写入、预览失效后仍合并或误收回已评分卡均报告失败。
func TestCardExchange(t *testing.T) {
	wb, s := openTestPracticeStore(t)
	m := Module{Store: s}
	// send 接收交换动作与期望状态，返回真实响应。出现意外状态或原始数据库错误泄露时中断。
	send := func(req cardPackRequest, status int) cardPackResponse {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		m.handleCardExchange(w, httptest.NewRequest("POST", "/practice/cards/exchange", bytes.NewReader(raw)))
		if w.Code != status || strings.Contains(w.Body.String(), "原始错误") {
			t.Fatal(w.Code, w.Body.String())
		}
		var out cardPackResponse
		if err = json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	send(cardPackRequest{Text: "问\t答", Format: "tsv"}, 409)
	send(cardPackRequest{Action: "preview", Format: "apkg", Text: "bad!"}, 409)
	send(cardPackRequest{Action: "preview", Format: "tsv", Text: "\"未闭合\t答"}, 409)
	sample := "#html:true\n#deck column:1\n#tags column:4\n来源\t<b>问</b><img src=x>\t\"第一行\n第二行<script>隐藏</script>\"\t新\n"
	row := send(cardPackRequest{Action: "preview", Format: "tsv", Text: sample}, 200).Preview.Rows[0]
	if !row.Media || row.Front != "问" || row.Back != "第一行\n第二行" || row.Deck != "来源" || !slices.Equal(row.Tags, []string{"新"}) {
		t.Fatal(row)
	}
	req := cardPackRequest{Action: "preview", Format: "tsv", Text: "=公式\t第一行\t新\n{{c1::锁}}与{{c2::通道}}\t同步\t并发"}
	view := send(req, 200).Preview
	req.Action, req.Digest, req.Picks = "import", view.Digest, []domain.CardPick{{Index: 0}, {Index: 1}}
	send(req, 400)
	req.Confirm = true
	// 只在本测试库拒绝第二项。第一项、出站意图和保护点必须跟随同一事务回滚。
	if _, err := wb.DB().Exec("CREATE TRIGGER reject_second BEFORE INSERT ON practice_cards WHEN NEW.back='同步' BEGIN SELECT RAISE(ABORT,'原始错误'); END"); err != nil {
		t.Fatal(err)
	}
	send(req, 409)
	if cards, err := s.ListPracticeCards("", ""); err != nil || len(cards) != 0 || len(send(cardPackRequest{Action: "history"}, 200).History) != 0 {
		t.Fatal("写入没有整批回滚", err)
	}
	if _, err := wb.DB().Exec("DROP TRIGGER reject_second"); err != nil {
		t.Fatal(err)
	}
	saved := send(req, 200)
	if saved.ID == "" || len(saved.IDs) != 2 || !send(req, 200).Replayed {
		t.Fatal("重放失败")
	}
	concept, err := s.SavePracticeCard(PracticeCard{Kind: "concept", Front: "概念", Back: "<类型>\n下一行", SourceURL: "https://private.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.SavePracticeCard(PracticeCard{Front: "私密", SourceKind: "interview"})
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"tsv", "apkg", "markdown"} {
		send(cardPackRequest{Action: "export", Format: format, IDs: []string{secret.ID}}, 409)
		out := send(cardPackRequest{Action: "export", Format: format, IDs: append(slices.Clone(saved.IDs), concept.ID)}, 200)
		if strings.Contains(out.Document, "private.invalid") || strings.Contains(out.Document, "私密") {
			t.Fatal("导出包含私密来源")
		}
		rows := send(cardPackRequest{Action: "preview", Format: format, Text: out.Document}, 200).Preview.Rows
		if len(rows) != 3 {
			t.Fatal(format, rows)
		}
		for _, r := range rows {
			if r.Front == "概念" {
				if r.Kind != "concept" || r.Back != concept.Back || r.Status != "duplicate" {
					t.Fatal(format, r)
				}
			} else if r.Status != "seen" || format == "apkg" && r.Kind == "cloze" && r.Siblings != 2 {
				t.Fatal(format, r)
			}
		}
	}
	// 预览后在另一窗口更改原卡。就算问答内容仍一致，旧确认也不能把标签写到新的版本。
	merge := cardPackRequest{Action: "preview", Format: "tsv", Text: "概念\t\"<类型>\n下一行\"\t新"}
	v := send(merge, 200).Preview
	merge.Action, merge.Confirm, merge.Digest, merge.Picks = "import", true, v.Digest, []domain.CardPick{{Index: 0, Target: concept.ID}}
	concept.Tags = []string{"修改"}
	if _, err = s.SavePracticeCard(*concept); err != nil {
		t.Fatal(err)
	}
	send(merge, 409)
	if _, err = s.AddPracticeCardReview(PracticeCardReview{CardID: saved.IDs[0], Grade: "good"}); err != nil {
		t.Fatal(err)
	}
	send(cardPackRequest{Action: "undo", Confirm: true, Batch: saved.ID}, 409)
	if cards, err := s.ListPracticeCards("", ""); err != nil || len(cards) != 4 {
		t.Fatal("已有评分的批次被收回", err)
	}
}
