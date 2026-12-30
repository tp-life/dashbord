// 独立学习库中的资料交换验证。预检、失败回滚和重试都经正式的 HTTP 适配器，确保外部文件不能改写私有字段。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// TestMaterialExchange 接收测试上下文，无返回值。混合授权、损坏输入、危险链接、重放或整批失败保护不符合约定时失败。
func TestMaterialExchange(t *testing.T) {
	wb, s := openTestPracticeStore(t)
	m := Module{Store: s}
	// request 接收交换指令和预期状态码，返回解析后的响应。未预期错误或内部存储错误泄露时报告失败。
	request := func(c exchangeRequest, status int) exchangeResponse {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		m.handleMaterialExchange(w, httptest.NewRequest("POST", "/practice/materials/exchange", bytes.NewReader(raw)))
		if w.Code != status || strings.Contains(w.Body.String(), "原始错误") {
			t.Fatal(w.Code, w.Body.String())
		}
		var res exchangeResponse
		if err = json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	// 三种表格共用映射。重复表头需手动指定，文件内同名异版和共用链接的两行都不得自动写入。
	example := request(exchangeRequest{Action: "example", Format: "xlsx"}, 200)
	if view := request(exchangeRequest{Action: "preview", Format: "xlsx", Document: example.Document}, 200).Preview; len(view.Rows) != 1 || view.Rows[0].Item.Source.Page != 13 || view.Rows[0].Status != "new" {
		t.Fatal("工作簿样例无法直接使用")
	}
	ambiguous := exchangeRequest{Action: "preview", Format: "csv", Document: "title, TITLE ,subject,url\n甲,一,数学,\n甲,二,物理,\n乙,三,,https://example.org/a\n丙,四,,https://example.org/a"}
	if v := request(ambiguous, 200); v.Preview.Rows[0].Status != "invalid" {
		t.Fatal("同名表头被自动选择")
	}
	ambiguous.Mapping = map[string]int{"title": 0, "subject": 2, "url": 3}
	for _, row := range request(ambiguous, 200).Preview.Rows {
		if row.Status != "conflict" || row.Reason == "" {
			t.Fatal("忽略包内同名或同链接的冲突", row)
		}
	}
	const input = "title,subject,format,url,page,tags,ignored\n=2+2,算术,pdf,https://example.org/secret,12,计算,私有批注\n第二本,Go,book,,9,通道,私有批注\n危险,Go,web,javascript:alert(1),0,,x\n签名,Go,web,https://example.org/?token=private,0,,x\n位置,Go,pdf,,无效,,x"
	preview := exchangeRequest{Action: "preview", Document: input, Format: "csv"}
	view := request(preview, 200).Preview
	for i, row := range view.Rows {
		if (row.Status == "invalid") != (i >= 2) {
			t.Fatal(i, row.Status)
		}
	}
	submit := preview
	submit.Action, submit.Confirm, submit.Digest = "import", true, view.Digest
	submit.Choices = []domain.MaterialChoice{{Index: 0}, {Index: 1}}
	// 在同一写事务内模拟第二行存储失败。预先创建的保护点、第一行和所有出站意图须同时消失。
	if _, err := wb.DB().Exec(`CREATE TRIGGER reject_exchange BEFORE INSERT ON practice_materials WHEN json_extract(NEW.body,'$.value.title')='第二本' BEGIN SELECT raise(ABORT,'原始错误'); END`); err != nil {
		t.Fatal(err)
	}
	request(submit, 409)
	if _, err := wb.DB().Exec("DROP TRIGGER reject_exchange"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := wb.DB().QueryRow("SELECT (SELECT COUNT(*) FROM practice_material_batches)+(SELECT COUNT(*) FROM practice_materials)+(SELECT COUNT(*) FROM practice_pending WHERE kind LIKE 'material%')").Scan(&count); err != nil || count != 0 {
		t.Fatal("残留部分提交", count, err)
	}
	batch := request(submit, 200)
	retry := request(submit, 200)
	if batch.ID == "" || len(batch.Operations) != 2 || !retry.Replayed || !slices.Equal(retry.Operations, batch.Operations) || request(preview, 200).Preview.Rows[0].Status != "seen" {
		t.Fatal("重试重复写入")
	}
	rows, err := s.MaterialRevisions("")
	if err != nil || len(rows) != 2 {
		t.Fatal(err)
	}
	var scope []application.ShareMaterial
	for _, r := range rows {
		scope = append(scope, application.ShareMaterial{Material: r.Material, Heads: []string{r.ID}, Position: r.Value.Title == "第二本"})
	}
	for _, format := range []string{"json", "csv", "md", "xlsx"} {
		body := request(exchangeRequest{Action: "export", Format: format, Scope: scope}, 200).Document
		if strings.Contains(body, "secret") || strings.Contains(body, "私有批注") || format == "csv" && !strings.Contains(body, "'=2+2") {
			t.Fatal("定位泄露或公式未保护", format)
		}
		back := request(exchangeRequest{Action: "preview", Format: format, Document: body}, 200)
		for _, row := range back.Preview.Rows {
			if row.Item.Title == "第二本" && row.Item.Source.Page != 9 || row.Item.Title != "第二本" && (row.Item.Title != "=2+2" || row.Item.Source.Page != 0) {
				t.Fatal("往返不一致", row)
			}
		}
		if format == "json" {
			for _, broken := range []string{strings.Replace(body, "第二本", "伪造", 1), strings.Replace(body, "practice.materials.v1", "practice.materials.v2", 1), strings.Replace(body, "\"attachments\": []", "\"attachments\": [\"../x\"]", 1), body + "{}"} {
				request(exchangeRequest{Action: "preview", Format: "json", Document: broken}, 409)
			}
		}
	}
	undo := exchangeRequest{Action: "undo", Batch: batch.ID, Confirm: true}
	request(undo, 200)
	if !request(undo, 200).Replayed || !request(submit, 200).Replayed {
		t.Fatal("撤销后重复提交改变了资料")
	}
	request(exchangeRequest{Action: "export", Format: "json", Scope: scope}, 409)
}

// TestExchangeRecheck 接收测试上下文，无返回值。创建预览后编辑目标必须阻止陈旧合并，导入后再修订必须阻止旧保护点覆盖编辑。
func TestExchangeRecheck(t *testing.T) {
	_, s := openTestPracticeStore(t)
	// apply 接收编辑命令，返回提交后的资料修订。事务或规则校验失败立即终止，不保留单独同步意图。
	apply := func(c domain.MaterialCommand) domain.MaterialRevision {
		t.Helper()
		// 回调使用同一事务写入资料，返回最新修订与存储错误，模拟预览期间其他窗口的操作。
		r, err := localWrite(s, func(u *Store) (domain.MaterialRevision, error) { return application.ChangeMaterial(u, c, 1870000000) })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	const id = "4e3c059d-76c4-4d55-9478-f6d5ff272db1"
	create := domain.MaterialCommand{Material: id, ID: id, Value: domain.MaterialValue{Title: "系统学习", Source: domain.MaterialSource{Format: "book", Page: 7}, Progress: domain.MaterialProgress{State: "reading", Resume: "停点"}}}
	initial := apply(create)
	items := []domain.PublicMaterial{{Title: "系统学习", Subject: "数学", Tags: []string{"例题"}, Source: domain.MaterialSource{Format: "book", Page: 99}}}
	choices := []domain.MaterialChoice{{Index: 0, Target: id}}
	// exchange 接收指令、摘要与批次号，返回业务回执或版本冲突。使用与面板一致的事务边界，失败时恢复当前书目。
	exchange := func(action, digest, batch string) (application.ExchangeResult, error) {
		t.Helper()
		// 回调接收事务仓储，按已选择的合并目标验证实际版本。返回动作结果及可能的冲突错误。
		return localWrite(s, func(u *Store) (application.ExchangeResult, error) {
			return application.ExchangeMaterials(u, action, items, nil, choices, digest, batch)
		})
	}
	old, err := exchange("preview", "", "")
	if err != nil {
		t.Fatal(err)
	}
	create.ID = "f32c978e-efdb-4d2a-bc3b-c1958942c319"
	create.Parents = []string{initial.ID}
	create.Value.Tags = []string{"手动"}
	apply(create)
	if _, err = exchange("import", old.Preview.Digest, ""); err == nil {
		t.Fatal("接受了旧预览")
	}
	fresh, err := exchange("preview", "", "")
	if err != nil {
		t.Fatal(err)
	}
	done, err := exchange("import", fresh.Preview.Digest, "")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.MaterialRevisions(id)
	if err != nil {
		t.Fatal(err)
	}
	states, err := domain.MaterialHistory(rows)
	if err != nil || len(states) != 1 || states[0].Value.Source.Page != 7 || states[0].Value.Progress.Resume != "停点" || states[0].Value.Subject != "数学" || len(states[0].Value.Tags) != 2 {
		t.Fatal("合并覆盖原始定位或标签", err)
	}
	create.ID = "bf80402d-d42a-4994-ba8b-921fe1c27809"
	create.Value = states[0].Value
	create.Value.Progress.Resume = "后续手改"
	create.Parents = states[0].Heads
	apply(create)
	if _, err = exchange("undo", "", done.ID); err == nil {
		t.Fatal("错误回滚了新修改")
	}
	if rows, err = s.MaterialRevisions(id); err != nil || len(rows) != 4 {
		t.Fatal("拒绝撤销后额外写入", err)
	}
}
