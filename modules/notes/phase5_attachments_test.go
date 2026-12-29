// 加密附件与恢复行为回归测试。
package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
)

// TestPhase5AttachmentProtectionIsolationAndAtomicWrite 验证：
// 1. 普通笔记与加密笔记共享文件时，受保护隔离创建独立副本且绝不破坏普通副本；
// 2. 校验和不匹配时拒绝落盘且不留下损坏临时文件；
// 3. 关闭附件同步开关时，整机备份恢复到空设备后仍能完整读取本地图片/音频/文件，且明确列出外部链接缺失。
func TestPhase5AttachmentProtectionIsolationAndAtomicWrite(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	applyAllMigrations(t, st)
	ctx := context.Background()

	// 1. 原子校验写入：校验和错误必须拒绝且不留下任何文件。
	imgBytes := []byte("fake-png-binary-content-12345")
	if _, err := WriteAttachmentAtomically(mod.assetsDir, "bad.png", imgBytes, "0000deadbeef"); err == nil {
		t.Fatalf("expected checksum mismatch error")
	}
	if _, err := os.Stat(filepath.Join(mod.assetsDir, "bad.png")); !os.IsNotExist(err) {
		t.Fatalf("failed write must not leave target file behind")
	}

	// 正常原子写入普通附件。
	sha, err := WriteAttachmentAtomically(mod.assetsDir, "shared.png", imgBytes, "")
	if err != nil {
		t.Fatalf("WriteAttachmentAtomically: %v", err)
	}
	plainNote, _ := st.CreateNote(Note{Title: "公开笔记", Content: "![img](/api/notes/assets/shared.png)"})
	secretNote, _ := st.CreateNote(Note{Title: "机密笔记", Content: "![img](/api/notes/assets/shared.png)"})
	if err := mod.LockNoteForTest(secretNote.ID, "secret123"); err != nil {
		t.Fatalf("lock secretNote: %v", err)
	}

	if _, err := st.RegisterAttachment(NoteAttachment{
		NoteID:          plainNote.ID,
		Filename:        "shared.png",
		OriginalName:    "shared.png",
		Kind:            "image",
		SizeBytes:       int64(len(imgBytes)),
		SHA256:          sha,
		ProtectionScope: "plain",
	}); err != nil {
		t.Fatalf("register plain attachment: %v", err)
	}
	// 登记一个外部图床链接，验证整机备份显式列缺。
	if _, err := st.RegisterAttachment(NoteAttachment{
		NoteID:          plainNote.ID,
		Kind:            "image",
		ExternalURL:     "https://cdn.example.com/remote-only.png",
		ProtectionScope: "plain",
	}); err != nil {
		t.Fatalf("register external attachment: %v", err)
	}

	// 2. 为加密笔记隔离受保护副本：普通副本 shared.png 必须完好无损。
	l, err := st.GetNoteLock(secretNote.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := openLock(secretNote.ID, "secret123", l)
	if err != nil {
		t.Fatal(err)
	}
	protAtt, err := mod.saveLocalAsset(secretNote.ID, ".png", "shared.png", imgBytes, key)
	if err != nil {
		t.Fatalf("saveLocalAsset: %v", err)
	}
	if protAtt.Filename == "shared.png" || protAtt.ProtectionScope != ProtectedScopeForNote(secretNote.ID) {
		t.Fatalf("unexpected isolated attachment: %+v", protAtt)
	}
	origRead, err := os.ReadFile(filepath.Join(mod.assetsDir, "shared.png"))
	if err != nil || !bytes.Equal(origRead, imgBytes) {
		t.Fatalf("plain copy must remain intact after isolation: err=%v", err)
	}

	// 3. 关闭附件同步的情况下，整机备份包含所有本地附件原件并明确列出外部链接。
	ns, _ := st.GetNotesSettings()
	if ns.SyncAttachments {
		t.Fatalf("expected SyncAttachments default false")
	}
	bundle, err := NewNotesAdapter(st).ExportBackup(ctx, BackupExportOpts{
		Purpose:          PurposeFullBackup,
		IncludeRevisions: true,
		IncludeAssets:    true,
		AssetsDir:        mod.assetsDir,
	})
	if err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	if len(bundle.Assets) != 2 {
		t.Fatalf("expected 2 local asset blobs (plain + protected), got %d", len(bundle.Assets))
	}
	if len(bundle.Manifest.ExternalAssetLinks) != 1 || bundle.Manifest.ExternalAssetLinks[0] != "https://cdn.example.com/remote-only.png" {
		t.Fatalf("expected external link explicitly listed in manifest, got %+v", bundle.Manifest.ExternalAssetLinks)
	}

	// 恢复到空设备 C，验证本地附件原件可完整读取。
	modC, stC := openPhase0TestModule(t)
	applyAllMigrations(t, stC)
	if _, err := NewNotesAdapter(stC).RestoreBackupWithAssets(ctx, bundle, RestoreBackupOpts{
		AssetsDir: modC.assetsDir,
	}); err != nil {
		t.Fatalf("RestoreBackupWithAssets: %v", err)
	}
	restoredPlain, err := os.ReadFile(filepath.Join(modC.assetsDir, "shared.png"))
	if err != nil || !bytes.Equal(restoredPlain, imgBytes) {
		t.Fatalf("restored plain asset mismatch: err=%v", err)
	}
	restoredProt, err := os.ReadFile(filepath.Join(modC.assetsDir, protAtt.Filename))
	if err != nil || bytes.Contains(restoredProt, imgBytes) {
		t.Fatal("备份恢复的受保护原件必须保持密文")
	}
	restoredRaw, err := openProtectedAsset(secretNote.ID, protAtt.Filename, key, restoredProt)
	if err != nil || !bytes.Equal(restoredRaw, imgBytes) {
		t.Fatalf("restored protected asset mismatch: err=%v", err)
	}
}

// attachmentCall 模拟页面请求。传入路由器 h、方法、路径、请求体、会话和页面 ID（均为 string）。
// 返回完整录制响应，业务错误交给测试按预期状态码断言。
func attachmentCall(h http.Handler, method, path, body, token, id string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(unlockHeader, token)
	req.Header.Set("X-Note-ID", id)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestPhase5ProtectedAssetLifecycle 用 t（*testing.T）验证共享原件、历史、鉴权、改密与去锁，不返回值。
// 走真实路由与磁盘，避免仅按 protection_scope 标签误判文件已经加密。
func TestPhase5ProtectedAssetLifecycle(t *testing.T) {
	m, s := openPhase0TestModule(t)
	m.Events = events.New()
	router := chi.NewRouter()
	m.Mount(router)
	raw := []byte("original shared byte content")
	plain, err := m.saveLocalAsset("", ".txt", "reading.txt", raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	original := "[原件](" + localAssetPrefix + plain.Filename + ")"
	ordinary, _ := s.CreateNote(Note{Title: "普通页", Content: original})
	n, _ := s.CreateNote(Note{Title: "受保护页", Content: original})
	rev, _, err := s.SaveNoteRevision(n.ID, n.Title, "", original, nil, "manual", "测试")
	if err != nil {
		t.Fatal(err)
	}
	page := "/notes/" + n.ID
	var opened unlockedNote
	previous, previousToken := "", ""
	for _, step := range []struct{ op, json string }{{"/lock", `{"password":"secret123"}`}, {"/password", `{"password":"secret123","new_password":"secret456"}`}} {
		response := attachmentCall(router, "POST", page+step.op, step.json, "", "")
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &opened) != nil || opened.Note == nil {
			t.Fatalf("change state: %d %s", response.Code, response.Body)
		}
		names := localAssets(opened.Note.Content)
		if len(names) != 1 || !protectedAssetNameRe.MatchString(names[0]) || previous == names[0] {
			t.Fatalf("bad rewrite: %s", opened.Note.Content)
		}
		name := names[0]
		protected, err := os.ReadFile(filepath.Join(m.assetsDir, name))
		if err != nil || bytes.Contains(protected, raw) || !bytes.HasPrefix(protected, []byte(protectedAssetMagic)) {
			t.Fatalf("missing ciphertext: %v", err)
		}
		if _, err := openProtectedAsset(ordinary.ID, name, m.unlock.key(opened.Token, n.ID), protected); err == nil {
			t.Fatal("附件不能跨页解密")
		}
		for _, token := range []string{"", "invalid", opened.Token} {
			r := attachmentCall(router, "GET", "/notes/assets/"+name, "", token, n.ID)
			if token == opened.Token {
				if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), raw) || !strings.Contains(r.Header().Get("Cache-Control"), "no-store") {
					t.Fatalf("read: %d %s", r.Code, r.Body)
				}
			} else if r.Code != http.StatusLocked || bytes.Contains(r.Body.Bytes(), raw) {
				t.Fatalf("unexpected response: %d", r.Code)
			}
		}
		_, revData, err := s.GetNoteRevision(n.ID, rev.ID)
		if err != nil {
			t.Fatal(err)
		}
		dec, err := unseal(m.unlock.key(opened.Token, n.ID), revData, noteAAD(n.ID))
		if err != nil || string(dec) != opened.Note.Content {
			t.Fatalf("revision rewrite: %s %v", dec, err)
		}
		shared, err := s.GetNote(ordinary.ID)
		if err != nil || shared.Content != original {
			t.Fatal("普通笔记引用被改写")
		}
		source, err := os.ReadFile(filepath.Join(m.assetsDir, plain.Filename))
		if err != nil || !bytes.Equal(source, raw) {
			t.Fatal("共享原件被破坏")
		}
		if previousToken != "" {
			stale := attachmentCall(router, "GET", "/notes/assets/"+previous, "", previousToken, n.ID)
			if stale.Code != 423 {
				t.Fatalf("旧会话失效后仍能读取原件: %d", stale.Code)
			}
		}
		previous, previousToken = name, opened.Token
	}
	// 历史另存必须保留密文并重绑定新页，不能把原页附件地址或解锁范围原样复制。
	cloneRes := attachmentCall(router, "POST", page+"/revisions/"+rev.ID+"/restore-new", "{}", opened.Token, n.ID)
	var clone Note
	if cloneRes.Code != 200 || json.Unmarshal(cloneRes.Body.Bytes(), &clone) != nil || !clone.Locked || clone.ID == n.ID {
		t.Fatalf("另存失败: %d %s", cloneRes.Code, cloneRes.Body)
	}
	names := localAssets(clone.Content)
	if len(names) != 1 || names[0] == previous {
		t.Fatalf("未重绑定附件: %s", clone.Content)
	}
	if file := attachmentCall(router, "GET", "/notes/assets/"+names[0], "", opened.Token, clone.ID); file.Code != 200 || !bytes.Equal(file.Body.Bytes(), raw) {
		t.Fatalf("另存后不可读: %d %s", file.Code, file.Body)
	}
	response := attachmentCall(router, "POST", page+"/lock/remove", `{"password":"secret456"}`, "", "")
	if response.Code != 200 {
		t.Fatalf("remove: %d %s", response.Code, response.Body)
	}
	current, e := s.GetNote(n.ID)
	if e != nil || current.Locked || current.Content != original {
		t.Fatalf("remove: %+v %v", current, e)
	}
	detail, _, err := s.GetNoteRevision(n.ID, rev.ID)
	if err != nil || detail.Content != original {
		t.Fatalf("restored history: %+v, %v", detail, err)
	}
}

// TestPhase5LegacyAttachmentMigrationRollback 用 t（*testing.T）验证旧页预览和真实事务错误。
// 无返回值。注入页面更新失败，确认已准备的密文文件、元信息和历史更新不会残留。
func TestPhase5LegacyAttachmentMigrationRollback(t *testing.T) {
	m, s := openPhase0TestModule(t)
	m.Events = events.New()
	router := chi.NewRouter()
	m.Mount(router)
	plain, err := m.saveLocalAsset("", ".txt", "reading.txt", []byte("legacy secret"), nil)
	if err != nil {
		t.Fatal(err)
	}
	body := "![文件](" + localAssetPrefix + plain.Filename + ") https://example.com/example"
	n, _ := s.CreateNote(Note{Title: "旧版", Content: body})
	l, key, err := lockNote(n.ID, "secret123", body)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNoteLock(n.ID, l); err != nil {
		t.Fatal(err)
	}
	token := m.unlock.open(n.ID, key)
	path := "/notes/attachments/isolate"
	res := attachmentCall(router, "POST", path, `{"note_id":"`+n.ID+`","preview":true}`, token, n.ID)
	var preview struct {
		Files     []string `json:"files"`
		UpdatedAt string   `json:"updated_at"`
		External  int      `json:"external_count"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &preview); err != nil || len(preview.Files) != 1 || preview.External != 1 {
		t.Fatalf("preview: %s %v", res.Body, err)
	}
	if _, err := s.db.Exec("CREATE TRIGGER reject_lock BEFORE UPDATE ON notes_pages BEGIN SELECT RAISE(ABORT, 'expected'); END"); err != nil {
		t.Fatal(err)
	}
	input := `{"note_id":"` + n.ID + `","updated_at":"` + preview.UpdatedAt + `"}`
	res = attachmentCall(router, "POST", path, input, token, n.ID)
	if res.Code == 200 {
		t.Fatal("未回滚失败迁移")
	}
	files, _ := os.ReadDir(m.assetsDir)
	metas, _ := s.ListAllAttachmentsForSync()
	l2, _ := s.GetNoteLock(n.ID)
	if len(files) != 1 || len(metas) != 1 || !bytes.Equal(l.Sealed, l2.Sealed) {
		t.Fatalf("回滚不完整: %v %+v", files, metas)
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_lock"); err != nil {
		t.Fatal(err)
	}
	res = attachmentCall(router, "POST", path, input, token, n.ID)
	if res.Code != 200 {
		t.Fatalf("migration: %d %s", res.Code, res.Body)
	}
	if _, err := os.Stat(filepath.Join(m.assetsDir, plain.Filename)); !os.IsNotExist(err) {
		t.Fatalf("迁移后不应残留未共享的明文原件: %v", err)
	}
	if r := attachmentCall(router, "GET", "/notes/assets/"+plain.Filename, "", "", ""); r.Code != 404 {
		t.Fatalf("旧明文地址未撤回: %d", r.Code)
	}
	l2, _ = s.GetNoteLock(n.ID)
	migrated, err := unseal(key, l2.Sealed, noteAAD(n.ID))
	if err != nil || !strings.Contains(string(migrated), "assets/prot_") {
		t.Fatalf("migration %v: %s", err, migrated)
	}
}

// TestPhase5UploadWithSession 使用 t（*testing.T）模拟录音上传。无返回值，校验认证失败不落盘且元信息不含私密文件名。
func TestPhase5UploadWithSession(t *testing.T) {
	m, s := openPhase0TestModule(t)
	m.Events = events.New()
	n, _ := s.CreateNote(Note{Title: "上传"})
	l, key, err := lockNote(n.ID, "secret123", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNoteLock(n.ID, l); err != nil {
		t.Fatal(err)
	}
	token := m.unlock.open(n.ID, key)
	raw := []byte("confidential voice data")
	for _, tok := range []string{"", token} {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		f, err := writer.CreateFormFile("file", "private.mp3")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(raw)
		_ = writer.Close()
		req := httptest.NewRequest("POST", "/notes/files", &buf)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set(unlockHeader, tok)
		req.Header.Set("X-Note-ID", n.ID)
		rec := httptest.NewRecorder()
		m.handleUploadFile(rec, req)
		if tok == "" {
			if rec.Code != 423 {
				t.Fatalf("unauthorized: %d", rec.Code)
			}
			continue
		}
		if rec.Code != 200 {
			t.Fatalf("upload: %d %s", rec.Code, rec.Body)
		}
	}
	list, err := s.ListAllAttachmentsForSync()
	if err != nil || len(list) != 1 || list[0].OriginalName != "" || list[0].ProtectionScope != ProtectedScopeForNote(n.ID) {
		t.Fatalf("metadata %+v: %v", list, err)
	}
	b, err := os.ReadFile(filepath.Join(m.assetsDir, list[0].Filename))
	if err != nil || bytes.Contains(b, raw) || SHA256Hex(b) != list[0].SHA256 {
		t.Fatalf("bad file: %v", err)
	}
}
