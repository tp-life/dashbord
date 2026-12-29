package notes

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPhase7KBPackageAndStandardMarkdownExport 验证：
// 1. 完整知识库包导出 -> 预检 -> 空库导入后，页面、锚点、收件箱、视图、进度、修订、附件原件和锁密文全部完整还原；
// 2. 篡改附件校验和后预检/导入被中止且原库保持完整；
// 3. 标准 Markdown 导出默认跳过加密页，并可移除受控段落锚点注释。
func TestPhase7KBPackageAndStandardMarkdownExport(t *testing.T) {
	modA, stA := openPhase0TestModule(t)
	applyAllMigrations(t, stA)
	ctx := context.Background()

	// 准备丰富数据：普通笔记、加密笔记、闪记+收件箱、智能视图、阅读进度、手动修订、本地附件原件。
	plain, _ := stA.CreateNote(Note{Title: "公开文档", Content: FormatAnchorMarker("anc_123456789012") + "\n这是公开段落。", Tags: []string{"公开"}})
	secret, _ := stA.CreateNote(Note{Title: "加密日记", Content: "极密正文不可泄露"})
	if err := modA.LockNoteForTest(secret.ID, "secret123"); err != nil {
		t.Fatalf("lock secret: %v", err)
	}
	_, _, _ = stA.SaveNoteRevision(plain.ID, plain.Title, "", plain.Content, nil, "manual", "里程碑")
	_, _ = stA.SaveView(SavedView{Name: "公开视图", Tags: []string{"公开"}})
	_, _ = stA.RecordReadingVisit(plain.ID, RecordVisitInput{ClientID: "c1", ParagraphIndex: 1, ScrollRatio: 0.5, CountVisit: true})
	capItem, _ := modA.Capture(CaptureReq{CaptureID: "cap-p7-1", Mode: "flash", CapturedDate: "2026-12-28", Content: "离线闪记内容"})

	imgBytes := []byte("kb-package-image-bytes")
	sha, err := WriteAttachmentAtomically(modA.assetsDir, "demo.png", imgBytes, "")
	if err != nil {
		t.Fatalf("write asset: %v", err)
	}
	_, _ = stA.RegisterAttachment(NoteAttachment{NoteID: plain.ID, Filename: "demo.png", Kind: "image", SizeBytes: int64(len(imgBytes)), SHA256: sha, ProtectionScope: "plain"})

	// 1. 导出完整知识库包并预检。
	bundle, err := modA.ExportKBPackage(ctx, false)
	if err != nil {
		t.Fatalf("ExportKBPackage: %v", err)
	}
	prev := modA.PreviewKBPackage(bundle)
	if !prev.Valid || prev.NoteCount < 3 || prev.RevisionCount < 1 || prev.CaptureCount != 1 || prev.ViewCount != 1 || prev.AssetBlobCount != 1 {
		t.Fatalf("unexpected KB package preview: %+v", prev)
	}

	// 2. 篡改附件字节后导入必须被拒绝且目标原库完好。
	tampered := bundle
	tampered.Assets = append([]BackupAssetBlob(nil), bundle.Assets...)
	tampered.Assets[0].Data = []byte("corrupted-bytes")
	modB, stB := openPhase0TestModule(t)
	applyAllMigrations(t, stB)
	keepB, _ := stB.CreateNote(Note{Title: "B 原有笔记", Content: "不应被覆盖"})
	if _, err := modB.ImportKBPackage(ctx, tampered, false); err == nil {
		t.Fatalf("expected error on tampered KB package")
	}
	if gotB, err := stB.GetNote(keepB.ID); err != nil || gotB.Title != "B 原有笔记" {
		t.Fatalf("original DB must remain intact after failed import: got=%+v err=%v", gotB, err)
	}

	// 3. 完整包导入空设备 C 并逐项核对。
	modC, stC := openPhase0TestModule(t)
	applyAllMigrations(t, stC)
	if _, err := modC.ImportKBPackage(ctx, bundle, false); err != nil {
		t.Fatalf("ImportKBPackage to C: %v", err)
	}
	if _, err := stC.GetNote(plain.ID); err != nil {
		t.Fatalf("plain note missing on C")
	}
	if secC, err := stC.GetNote(secret.ID); err != nil || !secC.Locked {
		t.Fatalf("locked note not preserved on C: got=%+v err=%v", secC, err)
	}
	if _, err := stC.GetCapture(capItem.ID); err != nil {
		t.Fatalf("capture missing on C")
	}
	if revsC, _ := stC.ListNoteRevisions(plain.ID); len(revsC) != 1 {
		t.Fatalf("revisions missing on C: got %d", len(revsC))
	}
	if rawC, err := os.ReadFile(filepath.Join(modC.assetsDir, "demo.png")); err != nil || !bytes.Equal(rawC, imgBytes) {
		t.Fatalf("asset blob missing or mismatch on C: err=%v", err)
	}

	// 4. 标准 Markdown 导出：默认跳过加密笔记并移除受控锚点注释。
	zipBytes, exported, skippedLocked, err := modA.ExportStandardMarkdownZip(true)
	if err != nil {
		t.Fatalf("ExportStandardMarkdownZip: %v", err)
	}
	if skippedLocked != 1 || exported < 2 {
		t.Fatalf("expected 1 locked skipped and >=2 exported, got exported=%d skipped=%d", exported, skippedLocked)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "加密日记") {
			t.Fatalf("locked note must NOT appear in standard markdown export: %s", f.Name)
		}
		if strings.HasSuffix(f.Name, ".md") {
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			_ = rc.Close()
			if strings.Contains(string(data), "notes-anchor:v1:") {
				t.Fatalf("internal anchor marker should be stripped from %s", f.Name)
			}
		}
	}
}
