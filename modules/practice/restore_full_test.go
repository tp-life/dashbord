// 恢复期间的真实 SQLite 页数限制只作用于一次性设备，不对宿主磁盘或用户数据库施加压力。
package practice

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// TestRestoreDatabaseFull 接收测试上下文 t，无返回值。验证写满后原稿未丢、错误可辨认、释放空间可重试，任一步失败即停止。
func TestRestoreDatabaseFull(t *testing.T) {
	ctx := t.Context()
	_, source := openTestPracticeStore(t)
	wb, target := openTestPracticeStore(t)
	old := "恢复前本人草稿"
	next := strings.Repeat("学习内容", 8192)
	if err := source.SavePracticeDraft("two-sum", next); err != nil {
		t.Fatal(err)
	}
	if err := target.SavePracticeDraft("two-sum", old); err != nil {
		t.Fatal(err)
	}
	src := NewPracticeAdapter(source)
	dst := NewPracticeAdapter(target)
	scope, err := src.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := src.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	// 页数限制为连接级参数。独占临时库、固定连接，确保替换事务插入长稿时真实触发 SQLITE_FULL。
	db := wb.DB()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	var pages, limit int
	if err = db.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("PRAGMA max_page_count").Scan(&limit); err != nil {
		t.Fatal(err)
	}
	// setLimit 接收正整数页数 n，无返回值。通过 SQLite 返回值核对限制，不手动开启事务或使用外部故障替身。
	setLimit := func(n int) {
		t.Helper()
		var got int
		if err := db.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", n)).Scan(&got); err != nil || got != n {
			t.Fatal(got, err)
		}
	}
	setLimit(pages)
	_, err = dst.RestoreSnapshot(ctx, rows, syncer.ApplyOpts{})
	var sqlite interface{ Code() int }
	if !errors.As(err, &sqlite) || sqlite.Code()&255 != 13 || !strings.Contains(err.Error(), "空间不足") {
		t.Fatal("未得到可诊断的写满错误", err)
	}
	// check 接收预期草稿 want，无返回值。使用独立只读查询核对已提交状态，事务部分提交时失败。
	check := func(want string) {
		t.Helper()
		draft, err := target.GetPracticeDraft("two-sum")
		if err != nil || draft == nil || draft.Code != want {
			t.Fatal("恢复前后草稿不符合预期", err)
		}
	}
	check(old)
	setLimit(limit)
	if _, err = dst.RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	check(next)
}
