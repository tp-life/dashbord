package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// openPhase0TestModule 用 t（测试上下文）创建隔离工作区，返回模块与仓储，建库失败中止测试。
func openPhase0TestModule(t *testing.T) (*Module, *Store) {
	t.Helper()
	dir := t.TempDir()
	wb, err := wbstore.Open(filepath.Join(dir, "notes_phase0.db"), nil)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	// 和生产注册共用迁移执行器，同时覆盖 SQL、函数迁移和同库缓存投影。
	if err := wb.MigrateModule(SyncModNotes, Migrations()); err != nil {
		t.Fatalf("迁移笔记测试库: %v", err)
	}
	st := NewStore(wb)
	mod := NewWithStore(st, filepath.Join(dir, "assets"))
	return mod, st
}

// TestPhase0SyncProtocolGuards 验证未知实体类型（含墓碑）、高版本载荷和损坏快照不会破坏原库。
func TestPhase0SyncProtocolGuards(t *testing.T) {
	_, st := openPhase0TestModule(t)
	ad := NewNotesAdapter(st)
	ctx := context.Background()

	orig, err := st.CreateNote(Note{Title: "基线笔记", Content: "原始内容"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	// 1. 未知实体类型普通写入与墓碑（复用既有笔记 ID）均不得影响原笔记。
	res, err := ad.ApplyRemote(ctx, syncer.ChangeRecord{
		EntityType: "future_v9_entity",
		EntityID:   orig.ID,
		Payload:    json.RawMessage(`{"title":"被篡改","content":"恶意覆盖"}`),
		HLC:        "9999999999999-0001-peer",
	}, nil, syncer.ApplyOpts{})
	if err != nil || res.Applied {
		t.Fatalf("unknown entity write must be ignored, got applied=%v err=%v", res.Applied, err)
	}
	res, err = ad.ApplyRemote(ctx, syncer.ChangeRecord{
		EntityType: "future_v9_entity",
		EntityID:   orig.ID,
		Deleted:    true,
		HLC:        "9999999999999-0002-peer",
	}, nil, syncer.ApplyOpts{})
	if err != nil || res.Applied {
		t.Fatalf("unknown entity tombstone must be ignored, got applied=%v err=%v", res.Applied, err)
	}

	// 2. 高版本 note 载荷不得覆盖当前旧端。
	res, err = ad.ApplyRemote(ctx, syncer.ChangeRecord{
		EntityType: "note",
		EntityID:   orig.ID,
		Payload:    json.RawMessage(`{"schema_version":2,"title":"新版格式","content":"不应覆盖"}`),
		HLC:        "9999999999999-0003-peer",
	}, nil, syncer.ApplyOpts{})
	if err != nil || res.Applied {
		t.Fatalf("future schema_version payload must be skipped, got applied=%v err=%v", res.Applied, err)
	}

	// 3. ExportEntity 对未知实体类型必须返回 nil，而非误查 notes_pages。
	exp, err := ad.ExportEntity(ctx, "future_v9_entity", orig.ID, syncer.ExportOpts{})
	if err != nil || exp != nil {
		t.Fatalf("unknown ExportEntity must return nil, got %+v err=%v", exp, err)
	}

	// 4. 损坏快照（全未知类型）与循环父链快照均必须中止恢复并保护原库完整。
	if _, err := ad.RestoreSnapshot(ctx, []syncer.ChangeRecord{
		{EntityType: "future_entity", EntityID: "x1", Payload: json.RawMessage(`{"a":1}`)},
	}, syncer.ApplyOpts{}); err == nil {
		t.Fatalf("expected error on unknown-only snapshot")
	}
	if _, err := ad.RestoreSnapshot(ctx, []syncer.ChangeRecord{
		{EntityType: "note", EntityID: "a", Payload: json.RawMessage(`{"parent_id":"b","title":"A"}`)},
		{EntityType: "note", EntityID: "b", Payload: json.RawMessage(`{"parent_id":"a","title":"B"}`)},
	}, syncer.ApplyOpts{}); err == nil {
		t.Fatalf("expected error on cyclic note tree snapshot")
	}

	// 核对原笔记完好无损。
	got, err := st.GetNote(orig.ID)
	if err != nil || got.Title != "基线笔记" || got.Content != "原始内容" {
		t.Fatalf("original note was mutated: got=%+v err=%v", got, err)
	}
}

// TestPhase0BackupManifestAndRestore 验证显式备份用途、缺项报告与损坏清单拦截。
func TestPhase0BackupManifestAndRestore(t *testing.T) {
	_, st := openPhase0TestModule(t)
	ad := NewNotesAdapter(st)
	ctx := context.Background()

	n, err := st.CreateNote(Note{Title: "中文文件-归档.md", Content: "保留原文"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	if _, err := ad.ExportBackup(ctx, BackupExportOpts{}); err == nil {
		t.Fatalf("expected error when Purpose is empty")
	}
	bundle, err := ad.ExportBackup(ctx, BackupExportOpts{
		Purpose:          PurposeFullBackup,
		IncludeRevisions: true,
		IncludeAssets:    true,
	})
	if err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	if bundle.Manifest.FormatVersion != NotesSyncProtocolVersion || len(bundle.Manifest.MissingItems) != 1 || bundle.Manifest.MissingItems[0].Category != "attachment_blob" {
		t.Fatalf("unexpected manifest: %+v", bundle.Manifest)
	}

	// 损坏清单版本必须被拒绝，原库保持不变。
	badBundle := bundle
	badBundle.Manifest.FormatVersion = NotesSyncProtocolVersion + 1
	if _, err := ad.RestoreBackup(ctx, badBundle, syncer.ApplyOpts{}); err == nil {
		t.Fatalf("expected error for unsupported manifest version")
	}

	// 恢复到空库可完整还原。
	_, st2 := openPhase0TestModule(t)
	ad2 := NewNotesAdapter(st2)
	if _, err := ad2.RestoreBackup(ctx, bundle, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("RestoreBackup to empty store: %v", err)
	}
	got, err := st2.GetNote(n.ID)
	if err != nil || got.Title != "中文文件-归档.md" || got.Content != "保留原文" {
		t.Fatalf("restored note mismatch: got=%+v err=%v", got, err)
	}
}

type stubDiagramLLM struct{ called bool }

func (s *stubDiagramLLM) Configured() bool { return true }
func (s *stubDiagramLLM) Complete(_ context.Context, _, _ string) (string, string, error) {
	s.called = true
	return `{"title":"x","nodes":[],"edges":[]}`, "stub", nil
}

// TestPhase0ProtectionInheritanceAndAIDiagramGuard 验证统一继承保护判定与 AI 绘图封堵。
func TestPhase0ProtectionInheritanceAndAIDiagramGuard(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	llm := &stubDiagramLLM{}
	mod.AI = llm

	root, err := st.CreateNote(Note{Title: "私密目录", Content: "根内容"})
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	child, err := st.CreateNote(Note{ParentID: root.ID, Title: "子笔记", Content: "子内容"})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	if _, _, err := st.SetNoteAIExclude(root.ID, true); err != nil {
		t.Fatalf("set ai_exclude on root: %v", err)
	}

	prot, err := st.NoteProtection(child.ID)
	if err != nil {
		t.Fatalf("NoteProtection: %v", err)
	}
	if !prot.AncestorAIExclude || !prot.EffectiveAIExclude || prot.AllowedForAI() {
		t.Fatalf("expected child to inherit ai_exclude, got %+v", prot)
	}

	// AI 绘图必须拦截继承 AI 排除的子笔记，且不得调用 LLM。
	r := chi.NewRouter()
	mod.Mount(r)
	body, _ := json.Marshal(aiDiagramReq{
		Prompt:      "画个流程图",
		ContextText: "敏感上下文",
		NoteID:      child.ID,
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/notes/diagrams/ai-generate", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ancestor ai_exclude note, got %d body=%s", rec.Code, rec.Body.String())
	}
	if llm.called {
		t.Fatalf("LLM must not be called for AI-excluded note")
	}

	// 锁定祖先同样禁止子笔记 AI 绘图。
	root2, _ := st.CreateNote(Note{Title: "加密目录", Content: "秘密"})
	child2, _ := st.CreateNote(Note{ParentID: root2.ID, Title: "加密子笔记", Content: "子秘密"})
	if err := mod.LockNoteForTest(root2.ID, "secret123"); err != nil {
		t.Fatalf("lock root2: %v", err)
	}
	prot2, _ := st.NoteProtection(child2.ID)
	if !prot2.AncestorLocked || !prot2.EffectiveLocked || prot2.AllowedForAI() {
		t.Fatalf("expected child2 to inherit lock, got %+v", prot2)
	}
	body2, _ := json.Marshal(aiDiagramReq{Prompt: "画图", NoteID: child2.ID})
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/notes/diagrams/ai-generate", bytes.NewReader(body2)))
	if rec2.Code != http.StatusForbidden || llm.called {
		t.Fatalf("expected 403 and zero LLM calls for ancestor-locked note, got %d called=%v", rec2.Code, llm.called)
	}
}

// TestNotesContentLimitRoundTrip 用 t（测试上下文）经过实际创建、编辑路由检查正文边界，无返回值。
// 转义后的请求超过旧的八兆上限。按解码后的字节计量，越界写入不能改变原有版本或部分落库。
func TestNotesContentLimitRoundTrip(t *testing.T) {
	m, st := openPhase0TestModule(t)
	r := chi.NewRouter()
	m.Mount(r)
	// send 接收 verb（请求方法）、path（模块路径）和 content（正文），返回测试响应。序列化错误中止用例。
	send := func(verb, path, content string) *httptest.ResponseRecorder {
		raw, err := json.Marshal(map[string]string{"title": "正文边界", "content": content})
		if err != nil {
			t.Fatal(err)
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(verb, path, bytes.NewReader(raw)))
		return res
	}
	body := string(bytes.Repeat([]byte("a\n\\\""), maxNoteContent/4))
	if len(body) != maxNoteContent {
		t.Fatal("边界样本大小不符")
	}
	created := send(http.MethodPost, "/notes", body)
	var n Note
	if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &n) != nil || n.Content != body {
		t.Fatalf("边界创建失败 %d", created.Code)
	}
	escaped := string(bytes.Repeat([]byte("\\"), maxNoteContent))
	updated := send(http.MethodPut, "/notes/"+n.ID, escaped)
	if updated.Code != 200 {
		t.Fatalf("转义正文失败 %d", updated.Code)
	}
	if rejected := send(http.MethodPut, "/notes/"+n.ID, escaped+"x"); rejected.Code != 400 {
		t.Fatalf("超限正文未被拒绝 %d", rejected.Code)
	}
	if got, err := st.GetNote(n.ID); err != nil || got.Content != escaped {
		t.Fatal("超限提交影响原版本", err)
	}
}
