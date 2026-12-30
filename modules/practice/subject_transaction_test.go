// 学科模板在保存前读取旧版本与考试状态。使用延迟事务和独立连接，确保并发写入不能使快照失效。
package practice

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"sync/atomic"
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

// snapshotConnector 在临时库复现旧快照，或令首次开启事务遇到已占用的写锁。
type snapshotConnector struct {
	base   driver.Driver
	path   string
	other  *sql.DB
	opened atomic.Int32
	held   *sql.Tx
}

// Driver 无参数，返回测试库使用的 SQLite 驱动，无错误。连接实际由 Connect 控制。
func (c *snapshotConnector) Driver() driver.Driver { return c.base }

// Connect 接收连接上下文 ctx（context.Context），返回连接或取消、打开错误。第二次起使用无干扰的真实连接。
func (c *snapshotConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := c.opened.Add(1)
	if c.held != nil {
		// 首次连接不等待锁。只有第二次真实建连时才释放另一事务，确保换连接而非复用冲突的连接。
		if n == 2 {
			if err := c.held.Rollback(); err != nil {
				return nil, err
			}
		}
		return c.base.Open(c.path)
	}
	conn, err := c.base.Open(c.path)
	if err != nil || n != 1 {
		return conn, err
	}
	return &snapshotConnection{Conn: conn, other: c.other}, nil
}

// snapshotConnection 包装首条真实连接。本测试不直接构造驱动错误，由数据库根据两个版本判定冲突。
type snapshotConnection struct {
	driver.Conn
	other *sql.DB
}

// Begin 无参数，返回已经读取旧版本的延迟事务。读取或竞争写入失败时回滚并上报实际错误。
func (c *snapshotConnection) Begin() (driver.Tx, error) {
	tx, err := c.Conn.Begin()
	if err != nil {
		return nil, err
	}
	// 先在当前事务读取，再让独立连接提交。即便游标关闭，延迟事务仍固定在旧快照。
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(context.Background(), "SELECT count(*) FROM practice_pending", nil)
	if err == nil {
		err = rows.Next(make([]driver.Value, 1))
		_ = rows.Close()
	}
	if err == nil {
		_, err = c.other.Exec("INSERT INTO practice_pending VALUES (1)")
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// TestSubjectStaleConnection 接收测试上下文 t（*testing.T），无返回值。
// 首次预占写锁应触发真实的 517，再次取得的事务必须能读到另一连接的新版本，且没有重复业务写入。
func TestSubjectStaleConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stale.db")
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err = other.Exec("PRAGMA journal_mode=WAL; CREATE TABLE practice_pending(deleted INTEGER)"); err != nil {
		t.Fatal(err)
	}
	pool := &snapshotConnector{base: other.Driver(), path: path, other: other}
	db := sql.OpenDB(pool)
	db.SetMaxOpenConns(1)
	defer db.Close()
	conn, tx, err := beginLocalWrite(db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer tx.Rollback()
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM practice_pending").Scan(&count); err != nil || count != 1 || pool.opened.Load() != 2 {
		t.Fatal("未切换到最新快照", err, count, pool.opened.Load())
	}
}

// TestLibraryBusyBeforeWrite 接收测试上下文 t（*testing.T），无返回值。
// 用真实即时事务制造普通忙错误，换连接后仅写入一行；锁未释放、写入重复或未换连接时报告失败。
func TestLibraryBusyBeforeWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.db")
	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(0)"
	other, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err = other.Exec("PRAGMA journal_mode=WAL; CREATE TABLE practice_pending(deleted INTEGER)"); err != nil {
		t.Fatal(err)
	}
	held, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	pool := &snapshotConnector{base: other.Driver(), path: dsn, held: held}
	db := sql.OpenDB(pool)
	defer db.Close()
	conn, tx, err := beginLocalWrite(db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO practice_pending VALUES (0)"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = other.QueryRow("SELECT count(*) FROM practice_pending").Scan(&count); err != nil || count != 1 || pool.opened.Load() != 2 {
		t.Fatal("瞬时写锁冲突未按预期恢复", err, count, pool.opened.Load())
	}
}
