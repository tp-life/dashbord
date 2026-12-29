// 原件集成测试只使用临时目录和内存加密存储，覆盖中断续传、损坏校验、固定与按需下载。
package notes

import (
	"bytes"
	"context"
	"github.com/tp-life/workbench/syncer"
	"os"
	"path/filepath"
	"testing"
)

// TestNotesBlobTransferRoundTrip 用 t（测试上下文）验证原件传输，不返回值，任一不变量失败即终止。
func TestNotesBlobTransferRoundTrip(t *testing.T) {
	m, s := openPhase0TestModule(t)
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	remote := syncer.NewSealedBlobStore(be, make([]byte, 32))
	// 内存后端不需要联网，固定密钥仅在此用例中使用。返回适配器及空错误。
	m.blobOpen = func(context.Context, string) (*syncer.SealedBlobStore, error) { return remote, nil }
	data := bytes.Repeat([]byte("本机大文件"), 210000)
	name := assetName(data, "bin")
	sha, err := WriteAttachmentAtomically(m.assetsDir, name, data, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.RegisterAttachment(NoteAttachment{Filename: name, Kind: "file", SizeBytes: int64(len(data)), SHA256: sha})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.transferAttachment(ctx, *a, "upload"); err == nil || be.PutCalls > 0 {
		t.Fatal("开关关闭时不允许上传")
	}
	ns := DefaultNotesSettings()
	ns.SyncAttachments = true
	if err = s.SaveNotesSettings(ns); err != nil {
		t.Fatal(err)
	}
	prefix, err := blobPrefix(*a)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟首个分片已经上传。重试只写剩余块，重复同步没有新增写入。
	if err = remote.Put(ctx, prefix+"000000", data[:blobPartSize]); err != nil {
		t.Fatal(err)
	}
	be.ResetStats()
	if err = m.transferAttachment(ctx, *a, "upload"); err != nil || be.PutCalls != 1 {
		t.Fatalf("续传错误 %v 次数 %d", err, be.PutCalls)
	}
	be.ResetStats()
	if err = m.transferAttachment(ctx, *a, "upload"); err != nil || be.UploadedBytes != 0 {
		t.Fatalf("重复上传 %v %d", err, be.UploadedBytes)
	}
	a, err = s.GetAttachment(a.ID)
	if err != nil || !a.BlobSynced {
		t.Fatal("未记本机回执")
	}
	if err = s.SetAttachmentOfflinePinned(a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = m.transferAttachment(ctx, *a, "release"); err == nil {
		t.Fatal("误释放固定附件")
	}
	if err = s.SetAttachmentOfflinePinned(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if err = m.transferAttachment(ctx, *a, "release"); err != nil {
		t.Fatal(err)
	}
	if err = m.fetchMissingAsset(ctx, name); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(m.assetsDir, name))
	if err != nil || !bytes.Equal(raw, data) {
		t.Fatalf("按需下载损坏 %v", err)
	}
	if err = os.WriteFile(filepath.Join(m.assetsDir, name), bytes.Repeat([]byte{0}, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.transferAttachment(ctx, *a, "upload"); err == nil || be.UploadedBytes != 0 {
		t.Fatal("损坏文件不可上传")
	}
}

// TestNotesRollbackAfterFileInstall 用 t（测试上下文）注入后段写入失败。无返回值，验证撤销本次文件和数据库改动。
func TestNotesRollbackAfterFileInstall(t *testing.T) {
	m, s := openPhase0TestModule(t)
	dest, d := openPhase0TestModule(t)
	batchFixture(t, s, Note{Title: "第一篇"})
	batchFixture(t, s, Note{Title: "故障点"})
	before := batchFixture(t, d, Note{Title: "原有内容"})
	data := []byte("文件回滚")
	name := assetName(data, "txt")
	if _, err := WriteAttachmentAtomically(m.assetsDir, name, data, ""); err != nil {
		t.Fatal(err)
	}
	b, err := NewNotesAdapter(s).ExportBackup(context.Background(), BackupExportOpts{Purpose: PurposeFullBackup, IncludeAssets: true, AssetsDir: m.assetsDir})
	if err != nil || len(b.Assets) != 1 {
		t.Fatalf("准备归档 %v", err)
	}
	if _, err = d.db.Exec("CREATE TRIGGER test_restore_failure BEFORE INSERT ON notes_pages WHEN NEW.title='故障点' BEGIN SELECT RAISE(ABORT,'stop'); END;"); err != nil {
		t.Fatal(err)
	}
	if _, err = NewNotesAdapter(d).RestoreBackupWithAssets(context.Background(), b, RestoreBackupOpts{AssetsDir: dest.assetsDir}); err == nil {
		t.Fatal("写入错误必须中止恢复")
	}
	if list, err := d.ListNotes(""); err != nil || len(list) != 1 || list[0].ID != before.ID {
		t.Fatalf("数据库未回滚 %v %v", list, err)
	}
	if _, err = os.Stat(filepath.Join(dest.assetsDir, name)); !os.IsNotExist(err) {
		t.Fatal("安装的文件未撤销")
	}
}
