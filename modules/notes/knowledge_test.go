// 知识页面回归通过本模块的原生协议和仓储模拟人工编辑，无外部模块、模型或网络依赖。
package notes

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/syncer"
)

// TestKnowledgeApproval 接收 t（*testing.T），无返回值。模板越权、草稿误采纳、遗漏版本检查或替代后原文丢失均报错。
func TestKnowledgeApproval(t *testing.T) {
	ctx := t.Context()
	wb, st := openTestNotesStore(t)
	m := New(wb, filepath.Join(t.TempDir(), "assets"))
	m.Events = events.New()
	root, err := st.CreateNote(Note{Title: "项目资料"})
	if err != nil {
		t.Fatal(err)
	}
	// draft 接收字符串标题，返回一次完整编辑后的人工确认参数及草稿标识。测试消息与真实调用一样只能请求模板。
	draft := func(title string) (decisionApproval, string) {
		t.Helper()
		raw, err := json.Marshal(knowledgeCreate{Kind: "adr", Title: title, Parent: root.ID, Version: root.UpdatedAt, Operation: uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = m.createKnowledge(ctx, broker.BuiltinCaller("other"), json.RawMessage(raw)); err == nil {
			t.Fatal("越权生成模板")
		}
		var receipt struct {
			ID string `json:"id"`
		}
		for range 2 {
			res, err := m.createKnowledge(ctx, broker.BuiltinCaller("projects"), json.RawMessage(raw))
			old := receipt.ID
			if err != nil || json.Unmarshal(res.([]byte), &receipt) != nil || receipt.ID == "" || old != "" && receipt.ID != old {
				t.Fatal("模板重复创建", err)
			}
		}
		page, err := st.GetNote(receipt.ID)
		if err != nil {
			t.Fatal(err)
		}
		empty := decisionApproval{Confirm: true, Title: title, Content: page.Content, Version: page.UpdatedAt}
		if _, err = m.adoptDecision(ctx, page.ID, empty); err == nil {
			t.Fatal("空白模板被采纳")
		}
		body := page.Content
		for _, section := range []string{"背景", "约束", "备选方案", "取舍", "结论", "后果", "关联任务"} {
			body = strings.Replace(body, "## "+section+"\n", "## "+section+"\n\n已核对 "+section+" #12\n", 1)
		}
		saved, err := st.UpdateNote(page.ID, NotePatch{Content: &body})
		if err != nil {
			t.Fatal(err)
		}
		approval := decisionApproval{Title: title, Content: saved.Content, Version: saved.UpdatedAt}
		if _, err = m.adoptDecision(ctx, page.ID, approval); err == nil {
			t.Fatal("未确认即采纳")
		}
		approval.Confirm = true
		stale := approval
		stale.Version = root.UpdatedAt
		if _, err = m.adoptDecision(ctx, page.ID, stale); err == nil {
			t.Fatal("过期版本被采纳")
		}
		return approval, page.ID
	}
	first, id := draft("第一版")
	accepted, err := m.adoptDecision(ctx, id, first)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := m.adoptDecision(ctx, id, first); err != nil || again != accepted || st.CountNoteRevisions(accepted) != 1 {
		t.Fatal("重复操作未收敛", err)
	}
	old, err := st.GetNote(accepted)
	if err != nil {
		t.Fatal(err)
	}
	next, nextID := draft("第二版")
	next.Previous = accepted
	if _, err = m.adoptDecision(ctx, nextID, next); err == nil {
		t.Fatal("缺少替代版本")
	}
	next.PreviousVersion = old.UpdatedAt
	replacement, err := m.adoptDecision(ctx, nextID, next)
	if err != nil {
		t.Fatal(err)
	}
	preserved, err := st.GetNote(accepted)
	if err != nil || preserved.Content != old.Content || !preserved.UpdatedAt.Equal(old.UpdatedAt) {
		t.Fatal("覆盖了旧结论", err)
	}
	// 以新设备恢复所有页面。只依赖稳定链接，不要求重新调用项目能力或再次确认。
	otherWB, other := openTestNotesStore(t)
	a, b := NewNotesAdapter(st), NewNotesAdapter(other)
	var records []syncer.ChangeRecord
	for _, key := range []string{root.ID, id, accepted, nextID, replacement} {
		record, err := a.ExportEntity(ctx, "note", key, syncer.ExportOpts{})
		if err != nil || record == nil {
			t.Fatal(err)
		}
		records = append(records, *record)
	}
	if _, err = b.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	restored, err := other.GetNote(replacement)
	if err != nil || !strings.Contains(restored.Content, "(#notes/"+accepted+")") {
		t.Fatal("替代关系未还原", err)
	}
	if count, err := otherWB.PendingOutboxCount(SyncModNotes); err != nil || count != 0 {
		t.Fatal("恢复产生回环", count, err)
	}
	// 先回收根页，再申请子页标题或重放确认。祖先已不可见时不能通过幂等路径返回旧回执。
	if _, _, err = st.TrashNote(root.ID, "测试设备"); err != nil {
		t.Fatal(err)
	}
	if view, err := st.visibleSubtree(ctx, subtreeRequest{ID: id, Header: true}); err != nil || view.Root != nil {
		t.Fatal("回收后泄漏标题", err)
	}
	if _, err = m.adoptDecision(ctx, id, first); err == nil {
		t.Fatal("回收后仍能重放")
	}
}

// TestKnowledgeSearchScope 接收 t（测试上下文），无返回值。复核共享页不递归、主树去重与祖先排除即时生效，错误即失败。
func TestKnowledgeSearchScope(t *testing.T) {
	_, st := openTestNotesStore(t)
	root, err := st.CreateNote(Note{Title: "目录"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := st.CreateNote(Note{ParentID: root.ID, Title: "内页", Content: "检索依据"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateNote(Note{ParentID: page.ID, Title: "子页", Content: "检索依据"}); err != nil {
		t.Fatal(err)
	}
	req := knowledgeScope{Pages: []string{page.ID}, Query: "检索依据"}
	ctx := t.Context()
	if hits, err := st.knowledgeHits(ctx, req); err != nil || len(hits) != 1 || hits[0].ID != page.ID {
		t.Fatal(hits, err)
	}
	req.Roots = []string{root.ID}
	hits, err := st.knowledgeHits(ctx, req)
	if err != nil || len(hits) != 2 {
		t.Fatal(hits, err)
	}
	// 复用第一页的精确排序位置，下一次调用仍须重查祖先权限，排除根页后同一游标也不能继续使用旧结果。
	req.AfterAt, req.AfterID = &hits[0].At, hits[0].ID
	if rest, err := st.knowledgeHits(ctx, req); err != nil || len(rest) != 1 || rest[0].ID != hits[1].ID {
		t.Fatal("资料游标错位", rest, err)
	}
	if _, _, err = st.SetNoteAIExclude(root.ID, true); err != nil {
		t.Fatal(err)
	}
	if hits, err := st.knowledgeHits(ctx, req); err != nil || len(hits) != 0 {
		t.Fatal("继承排除后仍有命中", hits, err)
	}
}

// TestKnowledgeSelection 接收 t（*testing.T），无返回值。核对选页时的归属、版本、父级排除与整批拒绝，任何部分返回都视为越权。
func TestKnowledgeSelection(t *testing.T) {
	wb, st := openTestNotesStore(t)
	ctx := t.Context()
	m := New(wb, filepath.Join(t.TempDir(), "assets"))
	root, err := st.CreateNote(Note{Title: "授权目录"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateNote(Note{Title: "可见页面", ParentID: root.ID, Content: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	shared, err := st.CreateNote(Note{Title: "直接引用", Content: "另一篇"})
	if err != nil {
		t.Fatal(err)
	}
	choices := []knowledgeChoice{{ID: child.ID, Root: root.ID, At: child.UpdatedAt}, {ID: shared.ID, Root: shared.ID, At: shared.UpdatedAt}}
	raw, err := json.Marshal(choices)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.readKnowledgeSelection(ctx, broker.BuiltinCaller("other"), json.RawMessage(raw)); err == nil {
		t.Fatal("非项目调用者读取正文")
	}
	result, err := m.readKnowledgeSelection(ctx, broker.BuiltinCaller("projects"), json.RawMessage(raw))
	data, ok := result.([]byte)
	var docs []knowledgeDocument
	if err != nil || !ok || json.Unmarshal(data, &docs) != nil || len(docs) != 2 || docs[0].Content != "正文" || docs[1].Content != "另一篇" {
		t.Fatal("选择顺序或版本不符", err)
	}
	// deny 接收选页请求，断言整组拒绝且无部分正文，无返回值。各次调用都重新开启只读事务。
	deny := func(in []knowledgeChoice) {
		t.Helper()
		if partial, err := st.selectedKnowledge(ctx, in); err == nil || partial != nil {
			t.Fatal("授权失效仍返回资料")
		}
	}
	deny([]knowledgeChoice{choices[0], choices[0]})
	stale := choices[1]
	stale.At = stale.At.Add(1)
	deny([]knowledgeChoice{choices[0], stale})
	// 移动后以页面的新版本发起请求，必须仅凭祖先链变化就能拒绝旧目录授权。
	moved, err := st.MoveNote(child.ID, shared.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	choices[0].At = moved.UpdatedAt
	deny(choices)
	choices[0].Root = child.ID
	if _, _, err = st.SetNoteAIExclude(shared.ID, true); err != nil {
		t.Fatal(err)
	}
	deny(choices[:1])
}
