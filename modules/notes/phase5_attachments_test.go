package notes

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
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
	protAtt, err := st.IsolateProtectedAttachment(mod.assetsDir, secretNote.ID, "shared.png")
	if err != nil {
		t.Fatalf("IsolateProtectedAttachment: %v", err)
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
	if err != nil || !bytes.Equal(restoredProt, imgBytes) {
		t.Fatalf("restored protected asset mismatch: err=%v", err)
	}
}
