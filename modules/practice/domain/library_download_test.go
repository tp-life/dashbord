// 单项交换的许可不随版本、学习场次或文件传递。预览不会直接生成私人内容交换包。
package domain

import (
	"github.com/google/uuid"
	"testing"
)

// TestLibraryDownloadScope 接收测试上下文 t，无返回值。确认十类内容的范围、私有额外许可及无效版本，任一违反即失败。
func TestLibraryDownloadScope(t *testing.T) {
	for _, kind := range []string{"route", "course", "question", "solution", "interview", "design", "research", "project", "deck", "custom"} {
		c := LibraryContent{Kind: kind, Title: "证据", Units: []LibraryUnit{{Prompt: "怎么做", Reference: "记录过程"}}}
		row, err := NewLibraryEvent(LibraryInput{ID: uuid.NewString(), Action: "save", Content: &c}, LibraryEvent{}, 1700000000)
		if err != nil {
			t.Fatal(err)
		}
		rows := []LibraryEvent{row}
		preview := c.ExportPreview()
		private := kind == "design" || kind == "interview"
		if (preview.Check() != nil) != private {
			t.Fatal("预览范围错误", kind)
		}
		d := LibraryDownload{ID: row.ID, Checksum: preview.Checksum, Reviewed: true, Private: private}
		pack, err := d.Package(rows)
		if err != nil || pack.Check() != nil || pack.Content.Kind != kind {
			t.Fatal("导出失败", kind, err)
		}
		for _, bad := range []LibraryDownload{
			{ID: row.ID, Checksum: preview.Checksum, Private: private},
			{ID: row.ID, Checksum: preview.Checksum, Reviewed: true, Private: !private},
			{ID: uuid.NewString(), Checksum: preview.Checksum, Reviewed: true, Private: private},
			{ID: row.ID, Checksum: "已变化", Reviewed: true, Private: private},
		} {
			if _, err = bad.Package(rows); err == nil {
				t.Fatal("错误复用许可", kind)
			}
		}
		if _, err = d.Package(nil); err == nil {
			t.Fatal("恢复后原件缺失仍导出", kind)
		}
	}
}
