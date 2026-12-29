package adapters_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/search"
	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
)

// TestNotesPhase0UnknownEntityZeroByteConvergence 验证未知实体不影响旧端且二次同步 0 字节。
func TestNotesPhase0UnknownEntityZeroByteConvergence(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)

	n, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "兼容基线", Content: "正文 V1"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync B: %v", err)
	}

	// 直接向 B 的适配器投递未知类型记录与墓碑，不应触发修改或脏标记。
	adB := newNotesAdapter(devB.st)
	if res, err := adB.ApplyRemote(ctx, syncer.ChangeRecord{
		EntityType: "future_v9_entity",
		EntityID:   n.ID,
		Deleted:    true,
		Payload:    json.RawMessage(`{"schema_version":2}`),
		HLC:        "9999999999999-0001-future",
	}, nil, syncer.ApplyOpts{}); err != nil || res.Applied {
		t.Fatalf("expected unknown future_v9_entity tombstone ignored, got applied=%v err=%v", res.Applied, err)
	}

	// 再次同步 A、B，验证业务上传为 0 字节（0 pushed / 0 pulled）。
	repB, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatalf("second sync B: %v", err)
	}
	if m := repB.Modules[store.SyncModNotes]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0 pushed/pulled after convergence, got pushed=%d pulled=%d", m.Pushed, m.Pulled)
	}
	got, err := devB.st.NotesStore().GetNote(n.ID)
	if err != nil || got.Title != "兼容基线" || got.Content != "正文 V1" {
		t.Fatalf("note on B damaged: got=%+v err=%v", got, err)
	}
}

// TestNotesPhase0ForAISearchHidesExcludedAndLockedMetadata 验证全局搜索 ForAI=true 不泄露隐藏元数据。
func TestNotesPhase0ForAISearchHidesExcludedAndLockedMetadata(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	dev := newTestDevice(t, be, "Mac-A", map[string]bool{store.SyncModNotes: true})
	ns := dev.st.NotesStore()

	visible, _ := ns.CreateNote(modnotes.Note{Title: "公开预算草案", Content: "公开可见", Tags: []string{"财务"}})
	exclRoot, _ := ns.CreateNote(modnotes.Note{Title: "机密目录", Content: "不可见"})
	exclChild, _ := ns.CreateNote(modnotes.Note{ParentID: exclRoot.ID, Title: "预算秘密子文档", Content: "机密正文", Tags: []string{"财务"}})
	_, _, _ = ns.SetNoteAIExclude(exclRoot.ID, true)
	lockedNote, _ := ns.CreateNote(modnotes.Note{Title: "预算加密笔记", Content: "加密正文"})
	mod := modnotes.NewWithStore(ns, t.TempDir())
	if err := mod.LockNoteForTest(lockedNote.ID, "pass1234"); err != nil {
		t.Fatalf("lock note: %v", err)
	}

	// 与宿主组合根相同，全文检索仅通过已授权的版本化能力获取笔记，禁止直接读取笔记仓储。
	b := broker.New(func(string) bool { return true }, nil)
	mod.RegisterCapabilities(b)
	eng := search.New(search.DefaultProviders(dev.st, nil, b)...)
	res := eng.Search(ctx, search.SearchQuery{Term: "预算", Modules: []string{"notes"}, ForAI: true, Limit: 20})
	if len(res.Hits) != 1 || res.Hits[0].Entity.ID != visible.ID {
		t.Fatalf("ForAI search must only return visible note %s, got %+v (excluded=%s locked=%s)", visible.ID, res.Hits, exclChild.ID, lockedNote.ID)
	}
}
