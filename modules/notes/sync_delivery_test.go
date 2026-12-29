// 待投递故障注入测试通过事务直接模拟“提交已完成但尚未进入宿主钩子”的进程退出窗口。
package notes

import (
	"testing"
)

// TestNotesDurableDelivery 用 t（测试上下文）验证未确认项重启补交、旧回执隔离、回滚和远端防回环，无返回值。
func TestNotesDurableDelivery(t *testing.T) {
	_, s := openPhase0TestModule(t)
	n := batchFixture(t, s, Note{Title: "编辑前"})
	// 只读取当前笔记的待交序号，零表示已交付或从未登记。查询失败中止测试。
	pending := func() int64 {
		var seq int64
		if err := s.db.QueryRow("SELECT COALESCE(MAX(seq),0) FROM notes_delivery WHERE kind='note' AND entity=?", n.ID).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		return seq
	}
	if pending() != 0 {
		t.Fatal("创建后的即时交接未完成")
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("UPDATE notes_pages SET title='未提交' WHERE id=?", n.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil || pending() != 0 {
		t.Fatal("回滚产生幽灵投递")
	}
	if _, err = s.db.Exec("UPDATE notes_pages SET title='中断一' WHERE id=?", n.ID); err != nil {
		t.Fatal(err)
	}
	old := pending()
	if old == 0 {
		t.Fatal("中断后丢失投递")
	}
	if _, err = s.db.Exec("UPDATE notes_pages SET title='中断二' WHERE id=?", n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DELETE FROM notes_delivery WHERE seq=?", old); err != nil || pending() <= old {
		t.Fatal("旧回执删除了新投递")
	}
	restarted := NewStore(s.wb)
	if err = restarted.retryDelivery(); err != nil || pending() != 0 {
		t.Fatalf("重启未补投 %v", err)
	}
	before, err := s.wb.ListSyncOutbox(SyncModNotes)
	if err != nil || len(before) == 0 {
		t.Fatalf("宿主未收到投递 %v", err)
	}
	if err = restarted.SyncUpsertNote(NoteSyncRow{ID: n.ID, Title: "远端"}); err != nil {
		t.Fatal(err)
	}
	if err = restarted.SyncDeleteNote(n.ID); err != nil {
		t.Fatal(err)
	}
	if err = restarted.retryDelivery(); err != nil || pending() != 0 {
		t.Fatalf("远端操作产生本地待交 %v", err)
	}
	after, err := s.wb.ListSyncOutbox(SyncModNotes)
	if err != nil || len(after) != len(before) {
		t.Fatal("远端操作被反发")
	}
}
