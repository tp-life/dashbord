// 批量管理回归测试使用独立 SQLite 文件，覆盖范围确认、并发版本、保护规则和回收批次隔离。
package notes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/syncer"
)

// batchFixture 用 t（*testing.T，测试上下文）在 st（*Store，隔离库）新建 n（Note，页面初值）。
// 返回已保存的笔记，写入失败直接终止；各用例按顺序建库，无并发写入。
func batchFixture(t *testing.T, st *Store, n Note) *Note {
	t.Helper()
	saved, err := st.CreateNote(n)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// batchCommand 用 action（string，操作）和 notes（若干 *Note，确认快照）生成命令，返回 NoteBatch，无异常。
func batchCommand(action string, notes ...*Note) NoteBatch {
	b := NoteBatch{Action: action, Versions: map[string]time.Time{}}
	for _, n := range notes {
		b.Versions[n.ID] = n.UpdatedAt
	}
	return b
}

// TestNoteBatchHTTP 用 t（*testing.T）验证路由、去重、过期版本及无变化写入。无返回值，断言失败终止。
func TestNoteBatchHTTP(t *testing.T) {
	m, st := openPhase0TestModule(t)
	m.Events = events.New()
	router := chi.NewRouter()
	m.Mount(router)
	a := batchFixture(t, st, Note{Title: "甲", Tags: []string{"Go"}, Content: "保留正文"})
	b := batchFixture(t, st, Note{Title: "乙"})
	// post 提交 cmd（NoteBatch），核对 status（int，预期状态码），返回结果，序列化或状态错误时终止。
	post := func(cmd NoteBatch, status int) NoteBatchResult {
		t.Helper()
		data, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/notes/batch", bytes.NewReader(data)))
		if w.Code != status {
			t.Fatalf("期望 %d，得到 %d %s", status, w.Code, w.Body)
		}
		var res NoteBatchResult
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
		}
		return res
	}
	post(batchCommand("trash"), 400)
	post(batchCommand("purge", a), 400)
	cmd := batchCommand("add_tags", a, b)
	cmd.Tags = []string{"go", "#资料", "资料"}
	if r := post(cmd, 200); r.Changed != 2 || r.SyncFailures != 0 {
		t.Fatal(r)
	}
	post(batchCommand("pin", a, b), 409)
	a, _ = st.GetNote(a.ID)
	b, _ = st.GetNote(b.ID)
	if !slices.Equal(a.Tags, []string{"Go", "资料"}) || a.Content != "保留正文" || a.Pinned || b.Pinned {
		t.Fatal(a, b)
	}
	cmd = batchCommand("add_tags", a, b)
	cmd.Tags = []string{"GO"}
	if post(cmd, 200).Changed != 0 {
		t.Fatal("重复添加不应产生写入")
	}
	cmd.Action = "remove_tags"
	if post(cmd, 200).Changed != 2 {
		t.Fatal("应忽略大小写移除")
	}
	a, _ = st.GetNote(a.ID)
	if !slices.Equal(a.Tags, []string{"资料"}) {
		t.Fatal(a)
	}
}

// TestNoteBatchTree 用 t（*testing.T）验证整棵树的移动、并发新增、回收、撤销和旧批次隔离。
// 无返回值。测试刻意在确认与提交之间新增子页面，任何漏检、重复计数或误删均失败。
func TestNoteBatchTree(t *testing.T) {
	_, st := openPhase0TestModule(t)
	a := batchFixture(t, st, Note{Title: "甲"})
	b := batchFixture(t, st, Note{Title: "乙"})
	target := batchFixture(t, st, Note{Title: "目标"})
	old := batchFixture(t, st, Note{Title: "独立回收", ParentID: a.ID})
	prior, _, err := st.TrashNote(old.ID, "测试")
	if err != nil {
		t.Fatal(err)
	}
	cmd := batchCommand("move", a, b)
	cmd.ParentID = &target.ID
	child := batchFixture(t, st, Note{Title: "新子页面", ParentID: a.ID})
	if _, err := st.ManageNotes(t.Context(), cmd, ""); !errors.Is(err, errBatchStale) {
		t.Fatalf("未拒绝范围扩大 %v", err)
	}
	cmd.Versions[child.ID] = child.UpdatedAt
	cmd.ParentID = &child.ID
	if _, err := st.ManageNotes(t.Context(), cmd, ""); err == nil {
		t.Fatal("不应允许目录环")
	}
	cmd.ParentID = &target.ID
	if r, err := st.ManageNotes(t.Context(), cmd, ""); err != nil || r.Changed != 2 {
		t.Fatal(r, err)
	}
	a, _ = st.GetNote(a.ID)
	b, _ = st.GetNote(b.ID)
	child, _ = st.GetNote(child.ID)
	if a.ParentID != target.ID || b.ParentID != target.ID || child.ParentID != a.ID || a.SortOrder == b.SortOrder {
		t.Fatal(a, b, child)
	}
	for i := 0; i < 2; i++ {
		res, err := st.ManageNotes(t.Context(), batchCommand("trash", a, b, child), "测试")
		if err != nil || res.Changed != 3 || res.BatchID == "" {
			t.Fatal(res, err)
		}
		if i == 0 {
			if count, err := st.RestoreTrashBatch(res.BatchID); err != nil || count != 3 {
				t.Fatal(count, err)
			}
			a, _ = st.GetNote(a.ID)
			b, _ = st.GetNote(b.ID)
			child, _ = st.GetNote(child.ID)
			// 模拟另一端在清理读取列表后恢复本批次，写事务必须阻止误删。
			if _, _, err := st.purgeNoteIDsInBatch([]string{a.ID, b.ID, child.ID}, res.BatchID); err == nil {
				t.Fatal("已恢复的页面不应被旧批次清理")
			}
			if child.ParentID != a.ID || a.DeletedAt != nil || b.DeletedAt != nil {
				t.Fatal(a, b, child)
			}
		} else if count, _, err := st.PurgeTrashBatch(res.BatchID); err != nil || count != 3 {
			t.Fatal(count, err)
		}
	}
	if count, err := st.RestoreTrashBatch(prior); err != nil || count != 1 {
		t.Fatalf("其他批次损坏 %d %v", count, err)
	}
}

// TestNoteBatchGuards 用 t（*testing.T）模拟超限、锁定、继承保护和写到一半失败。无返回值，部分写入即失败。
func TestNoteBatchGuards(t *testing.T) {
	m, st := openPhase0TestModule(t)
	a := batchFixture(t, st, Note{Title: "甲"})
	var tags []string
	for i := 0; i < 20; i++ {
		tags = append(tags, fmt.Sprint(i))
	}
	b := batchFixture(t, st, Note{Title: "乙", Tags: tags})
	cmd := batchCommand("add_tags", a, b)
	cmd.Tags = []string{"额外"}
	if _, err := st.ManageNotes(t.Context(), cmd, ""); err == nil {
		t.Fatal("超限时不能截断标签")
	}
	hidden := batchFixture(t, st, Note{Title: "隐藏", AIExclude: true})
	child := batchFixture(t, st, Note{Title: "子页面", ParentID: hidden.ID})
	cmd = batchCommand("move", child)
	cmd.ParentID = &a.ID
	if _, err := st.ManageNotes(t.Context(), cmd, ""); err == nil {
		t.Fatal("不允许静默解除继承保护")
	}
	if err := m.LockNoteForTest(hidden.ID, "test-pass"); err != nil {
		t.Fatal(err)
	}
	cmd = batchCommand("move", a)
	cmd.ParentID = &hidden.ID
	if _, err := st.ManageNotes(t.Context(), cmd, ""); err == nil {
		t.Fatal("不能绕过加密移动流程")
	}
	// 仅在隔离库安装失败触发器。第二次更新报错后，第一条更新必须随同一事务回滚。
	if _, err := st.db.Exec(`CREATE TRIGGER reject_second BEFORE UPDATE OF pinned ON notes_pages
		WHEN EXISTS(SELECT 1 FROM notes_pages WHERE pinned=1) BEGIN SELECT RAISE(ABORT,'拒绝第二次更新'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ManageNotes(t.Context(), batchCommand("pin", a, b), ""); err == nil {
		t.Fatal("故障注入未生效")
	}
	a, _ = st.GetNote(a.ID)
	b, _ = st.GetNote(b.ID)
	if a.Pinned || b.Pinned || len(a.Tags) != 0 || len(b.Tags) != 20 {
		t.Fatal(a, b)
	}
}

// TestNoteBatchMixedSnapshot 用 t（*testing.T）验证新旧格式混合的快照不会拆散回收批次。
// 无返回值。独立临时库串行操作，任一记录无法解析时，恢复必须在第一次数据库写入前失败。
func TestNoteBatchMixedSnapshot(t *testing.T) {
	_, st := openPhase0TestModule(t)
	a := batchFixture(t, st, Note{Title: "甲"})
	b := batchFixture(t, st, Note{Title: "乙"})
	result, err := st.ManageNotes(t.Context(), batchCommand("trash", a, b), "本机")
	if err != nil {
		t.Fatal(err)
	}
	ad := NewNotesAdapter(st)
	for _, raw := range []string{`{"schema_version":2,"title":"未来版本"}`, `{"title":`, `null`} {
		records := []syncer.ChangeRecord{
			{EntityType: "note", EntityID: a.ID, Payload: json.RawMessage(`{"title":"不应覆盖"}`)},
			{EntityType: "note", EntityID: b.ID, Payload: json.RawMessage(raw)},
		}
		if _, err := ad.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err == nil {
			t.Errorf("未拒绝含不可读笔记的快照 %s", raw)
		}
		for _, original := range []*Note{a, b} {
			n, err := st.GetNote(original.ID)
			if err != nil || n.Title != original.Title || n.TrashBatch != result.BatchID || n.DeletedAt == nil {
				t.Errorf("原批次受到影响，页面 %s，读取错误 %v", original.Title, err)
			}
		}
	}
}
