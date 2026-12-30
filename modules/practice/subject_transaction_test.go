// 学科模板在保存前读取旧版本与考试状态。使用延迟事务和独立连接，确保并发写入不能使快照失效。
package practice

import (
	"errors"
	"testing"
)

// TestSubjectWriteSnapshot 接收测试上下文 t（*testing.T），无返回值。若模板校验期间另一连接能提交，或提交后写锁未释放，测试失败。
func TestSubjectWriteSnapshot(t *testing.T) {
	wb := openUpgradeCopy(t, t.TempDir(), false)
	db := wb.DB()
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("practice", Migrations()); err != nil {
		t.Fatal(err)
	}
	st := NewStore(wb)
	// 先落库初始策略，否则首次保存自带的策略插入会掩盖后续保存才出现的锁升级问题。
	if err := st.SavePracticeDraft("two-sum", "初稿"); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(2)
	other, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// 独立连接只写临时库中的探针表。零等待让并发竞争的结果确定，无需依赖线程调度和计时。
	if _, err = other.ExecContext(t.Context(), "PRAGMA busy_timeout=0; CREATE TABLE practice_write_probe (n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	const insert = "INSERT INTO practice_write_probe VALUES (1)"
	// 事务回调接收 unit（*Store），返回模板查询或写入错误。使用同一调用栈交错执行两条独立连接。
	err = st.write(func(unit *Store) error {
		if _, err := unit.SubjectRows("version"); err != nil {
			return err
		}
		_, conflict := other.ExecContext(t.Context(), insert)
		var code interface{ Code() int }
		if !errors.As(conflict, &code) || code.Code() != 5 {
			t.Fatalf("模板读取期间第二个写者应收到 SQLITE_BUSY，实际为 %v", conflict)
		}
		_, err := unit.db().Exec(insert)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = other.ExecContext(t.Context(), insert); err != nil {
		t.Fatal("事务结束后未释放写锁", err)
	}
}
