// 使用临时工作台验证批量写入不会污染原题、泄露答案或将半包登记到同步队列。
package practice

import (
	"bytes"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"github.com/google/uuid"
	"net/http/httptest"
	"testing"
)

// TestExercisePack 接收测试上下文 t，无返回值。拒绝非法格式、部分提交、重复写入及未确认的新冲突，失败时输出对应阶段。
func TestExercisePack(t *testing.T) {
	wb, store := openTestPracticeStore(t)
	m := Module{Store: store}
	// post 接收题包原文 document、选择项 choices 和预期响应状态 status，返回预览或新增编号。响应包含隐私字段时失败。
	post := func(document string, choices []application.PackChoice, status int) application.PackResult {
		t.Helper()
		body, err := json.Marshal(map[string]any{"document": document, "choices": choices})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		m.handleDrills(rec, httptest.NewRequest("POST", "/practice/training?pack=1", bytes.NewReader(body)))
		if rec.Code != status || bytes.Contains(rec.Body.Bytes(), []byte("私有解析")) {
			t.Fatal(rec.Code, rec.Body.String())
		}
		if status == 503 && (!bytes.Contains(rec.Body.Bytes(), []byte("第 2 题")) || bytes.Contains(rec.Body.Bytes(), []byte("测试中断"))) {
			t.Fatal("写入失败应只显示题号和恢复建议", rec.Body.String())
		}
		var result application.PackResult
		if err = json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	q := domain.Exercise{Kind: "judge", Prompt: "第一题", Key: "对", Reason: "私有解析", Hint: "检查"}
	r := q
	r.Prompt = "第二题"
	alt := r
	alt.Key = "错"
	pack := domain.ExercisePack{Format: "practice.exercises.v1", Items: []domain.Exercise{q, r, q, alt, {Kind: "invalid"}}}
	raw, err := json.Marshal(pack)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	post(doc+"{}", nil, 400)
	post(`{"format":"practice.exercises.v1","items":[{"path":"/etc/example"}]}`, nil, 400)
	post(`{"format":"practice.exercises.v2","items":[{}]}`, nil, 409)
	preview := post(doc, nil, 200)
	if len(preview.Rows) != 5 {
		t.Fatal(preview)
	}
	for i, status := range []string{"new", "new", "duplicate", "conflict", "invalid"} {
		if preview.Rows[i].Status != status {
			t.Fatal(i, preview.Rows[i])
		}
	}
	both := []application.PackChoice{{Row: 1, Status: "new"}, {Row: 2, Status: "new"}}
	post(doc, append(both, application.PackChoice{Row: 4, Status: "new"}), 409)
	// 只在隔离测试库安装触发器，在第二条写入时注入真实数据库异常。用独立查询确认整个事务和同步意图均回滚。
	if _, err = wb.DB().Exec(`CREATE TRIGGER reject_second BEFORE INSERT ON practice_drills WHEN (SELECT COUNT(*) FROM practice_drills)>0 BEGIN SELECT RAISE(ABORT,'测试中断'); END`); err != nil {
		t.Fatal(err)
	}
	post(doc, both, 503)
	var count int
	if err = wb.DB().QueryRow("SELECT (SELECT COUNT(*) FROM practice_drills)+(SELECT COUNT(*) FROM practice_pending)").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err = wb.DB().Exec("DROP TRIGGER reject_second"); err != nil {
		t.Fatal(err)
	}
	if len(post(doc, both, 200).Added) != 2 || len(post(doc, both, 200).Added) != 0 {
		t.Fatal("重试改变题库")
	}
	if len(post(doc, []application.PackChoice{{Row: 4, Status: "conflict"}}, 200).Added) != 1 {
		t.Fatal("明确另存未生效")
	}
	board, err := store.DrillBoard()
	if err != nil || len(board.Catalog) != 3 || len(board.Attempts) != 0 {
		t.Fatal(board, err)
	}
}

// TestPackHistory 接收测试上下文 t，无返回值。修订、共享、缺少保护点或撤销方向错误时失败，不产生持久化数据。
func TestPackHistory(t *testing.T) {
	// row 接收操作类型 action 和父项 base，返回独立测试事件，无外部错误。
	row := func(action string, base *domain.DrillEvent) domain.DrillEvent {
		v := domain.DrillEvent{DrillCommand: domain.DrillCommand{ID: uuid.NewString(), Action: action}, Seq: 1, At: 1}
		if base != nil {
			v.Base, v.Seq = base.ID, base.Seq+1
		}
		return v
	}
	one := row("exercise", nil)
	one.Imported = true
	one.Exercise = &domain.Exercise{Kind: "judge", Prompt: "第一题", Key: "对", Hint: "思路", Reason: "说明"}
	other := row("exercise", nil)
	other.Imported = true
	other.Exercise = &domain.Exercise{Kind: "judge", Prompt: "第二题", Key: "错", Hint: "思路", Reason: "说明"}
	updated := row("exercise", &one)
	updated.Exercise = &domain.Exercise{Kind: "judge", Prompt: "新版第一题", Key: "错", Hint: "思路", Reason: "说明"}
	batch := row("pack", nil)
	batch.PackItems = []string{one.ID, other.ID}
	parallel := row("pack", nil)
	parallel.PackItems = []string{other.ID}
	hide := row("pack_hide", &batch)
	b, err := domain.ReplayDrills([]domain.DrillEvent{hide, parallel, batch, other, one, updated})
	if err != nil || b.Incomplete || len(b.Catalog) != 2 || len(b.Packs) != 2 {
		t.Fatal(b, err)
	}
	for _, item := range b.Packs {
		if item.Hidden && (!item.Items[0].Revised || !item.Items[1].Shared) {
			t.Fatal(item)
		}
	}
	incomplete, err := domain.ReplayDrills([]domain.DrillEvent{one})
	if err != nil || !incomplete.Incomplete || len(incomplete.Catalog) != 0 {
		t.Fatal("缺少保护点时提前开放", err)
	}
	if _, err = domain.ReplayDrills([]domain.DrillEvent{batch, other, one, hide, row("pack_hide", &hide)}); err == nil {
		t.Fatal("同一路径重复撤销")
	}
}
