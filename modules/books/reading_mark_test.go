// 验证监视目录原件在位置不变时也必须核对内容和权限，不读取工作区外的任何真实图书。
package books

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/broker"
)

// TestReadingMarkWatch 接收测试上下文，无返回值。文件替换、目录撤销、请求取消或调用者越权后仍可解析时终止。
func TestReadingMarkWatch(t *testing.T) {
	wb, s := openTestBooksStore(t)
	m := New(wb, t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.pdf")
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	sha, _, err := hashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RegisterBookFile(sha, "watch", path); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveBooksLocalSettings(BooksLocalSettings{WatchDir: dir}); err != nil {
		t.Fatal(err)
	}
	if !m.currentWatchBook(t.Context(), sha) {
		t.Fatal("无法核对已授权原件")
	}
	// 关闭文件能力前后使用同一数据库记录，确保没有复用已成功的旧授权。回调无参数，固定返回拒绝，无错误。
	m.LocalFS = func() bool { return false }
	if m.currentWatchBook(t.Context(), sha) {
		t.Fatal("撤权后仍可定位")
	}
	m.LocalFS = nil
	if _, err = s.SaveBooksLocalSettings(BooksLocalSettings{WatchDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if m.currentWatchBook(t.Context(), sha) {
		t.Fatal("目录切换后仍可定位")
	}
	if _, err = s.SaveBooksLocalSettings(BooksLocalSettings{WatchDir: dir}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if m.currentWatchBook(ctx, sha) {
		t.Fatal("取消后仍在读取")
	}
	if err = os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.currentWatchBook(t.Context(), sha) {
		t.Fatal("同尺寸文件替换后复用了旧书签")
	}
	for _, caller := range []broker.Caller{broker.BuiltinCaller("other"), {ID: "practice", Kind: "builtin"}} {
		if _, err = m.readingMarks(t.Context(), caller, bookMarkRequest{Action: "find"}); err != broker.ErrCapabilityDenied {
			t.Fatal("错误身份读到了标记")
		}
	}
}
