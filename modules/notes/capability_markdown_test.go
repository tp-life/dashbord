// 在线能力的重放与继承保护只使用本模块的临时数据库，模拟回执丢失后由用户再次确认同一意图。
package notes

import (
	"reflect"
	"testing"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/notes/contract"
)

// TestCapabilityMarkdownReplay 接收 t（独立测试环境），无返回值。重放修改时间、重复投递、返回不匹配正文或绕过祖先限制均失败。
func TestCapabilityMarkdownReplay(t *testing.T) {
	m, st := openPhase0TestModule(t)
	m.Events = events.New()
	st.wb.DB().SetMaxOpenConns(1)
	root := batchFixture(t, st, Note{Title: "资料"})
	parent := batchFixture(t, st, Note{Title: "目录", ParentID: root.ID})
	req := NoteCreateRequest{ID: "ad55c75d-f495-4b49-8e8e-53d014d57410", ParentID: parent.ID, Title: " 报告 ", Icon: "📘", Markdown: "正文\n\n", VerifyCreate: true}
	first, err := m.createNoteCapability(t.Context(), nil, req)
	if err != nil || first.ID != req.ID || first.Content != "正文\n" {
		t.Fatal("创建未确认", err)
	}
	before, err := st.wb.ListSyncOutbox(SyncModNotes)
	if err != nil || len(before) == 0 {
		t.Fatal("未交接出站", err)
	}
	second, err := m.createNoteCapability(t.Context(), nil, req)
	if err != nil || !second.UpdatedAt.Equal(first.UpdatedAt) || second.ID != first.ID {
		t.Fatal("重放改变原文版本", err)
	}
	// 每次只改变一项。复用标识不得泄露不匹配的原文，也不能悄悄覆盖。
	for _, field := range []string{"正文", "标题", "图标", "目录", "覆盖"} {
		changed := req
		switch field {
		case "正文":
			changed.Markdown = "另一份"
		case "标题":
			changed.Title = "改名"
		case "图标":
			changed.Icon = ""
		case "目录":
			changed.ParentID = root.ID
		case "覆盖":
			changed.Overwrite = true
		}
		if got, err := m.createNoteCapability(t.Context(), nil, changed); err == nil || got != nil {
			t.Fatal("未拒绝重用", field)
		}
	}
	after, err := st.wb.ListSyncOutbox(SyncModNotes)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("重放或冲突产生额外出站", err)
	}
	// 单连接测试中以原子更新模拟更高层被上锁，随后模拟回收。两次变更都在调用前提交，不需要另加锁。
	for _, update := range []string{"UPDATE notes_pages SET lock_iter=1 WHERE id=?", "UPDATE notes_pages SET lock_iter=0,deleted_at=CURRENT_TIMESTAMP WHERE id=?"} {
		if _, err := st.db.Exec(update, root.ID); err != nil {
			t.Fatal(err)
		}
		if got, err := m.createNoteCapability(t.Context(), nil, req); err == nil || got != nil {
			t.Fatal("受保护目录仍可重放")
		}
		child := req
		child.ID = "75a73904-8329-460f-9655-f4fd3ee36474"
		if got, err := m.createNoteCapability(t.Context(), nil, child); err == nil || got != nil {
			t.Fatal("受保护目录仍可创建")
		}
		if _, err := m.appendNoteCapability(t.Context(), nil, NoteAppendRequest{NoteID: first.ID, Markdown: "越权"}); err == nil {
			t.Fatal("受保护目录仍可追加")
		}
	}
}

// TestConditionalMarkdownAppend 接收 t（独立测试环境），无返回值。相同版本重复写入、混用普通正文或错误修改目标时失败。
func TestConditionalMarkdownAppend(t *testing.T) {
	m, st := openPhase0TestModule(t)
	m.Events = events.New()
	st.wb.DB().SetMaxOpenConns(1)
	note := batchFixture(t, st, Note{Title: "资料", Content: "原文"})
	req := NoteAppendRequest{NoteID: note.ID, Conditional: &contract.ConditionalAppend{ExpectedUpdatedAt: note.UpdatedAt, Markdown: "摘要"}}
	mixed := req
	mixed.Markdown = "不得降级"
	if _, err := m.appendNoteCapability(t.Context(), nil, mixed); err == nil {
		t.Fatal("允许两份正文")
	}
	receipt, err := m.appendNoteCapability(t.Context(), nil, req)
	if err != nil || !receipt.UpdatedAt.After(note.UpdatedAt) {
		t.Fatal("条件追加失败", err)
	}
	if _, err := m.appendNoteCapability(t.Context(), nil, req); err == nil {
		t.Fatal("旧版本被重复使用")
	}
	saved, err := st.GetNote(note.ID)
	if err != nil || saved.Content != "原文\n\n摘要\n" || !saved.UpdatedAt.Equal(receipt.UpdatedAt) {
		t.Fatal("追加结果错误", err)
	}
}
