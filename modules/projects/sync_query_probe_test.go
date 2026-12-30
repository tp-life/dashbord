// 单条同步的数据库观测只包裹独立测试库，不在生产连接上注册钩子，不收集真实用户参数。
package projects

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	wbstore "github.com/tp-life/workbench/store"
)

// syncProbe 只在一次串行适配器调用期间收集语句。单连接保证变更计数和观测语句来自同一 SQLite 会话。
type syncProbe struct {
	source  driver.Driver
	dsn     string
	active  bool
	queries []*probeQuery
}

// probeQuery 记录原始参数化语句和返回到 Go 的行数。绑定参数仅用于本轮查询计划，不进入日志。
type probeQuery struct {
	sql  string
	args []any
	rows int
}

// probeConn 沿用内核实际驱动的事务与取消语义，拦截普通查询和写入以核对调用范围。
type probeConn struct {
	driver.Conn
	driver.ConnBeginTx
	probe *syncProbe
}

// probeRows 仅统计调用方实际取得的行，内部索引访问和过滤由查询计划另行说明。
type probeRows struct {
	driver.Rows
	query *probeQuery
}

// Next 接收 dest（当前行的驱动值切片），返回底层读取结果。游标结束和失败均不能算作成功读取。
func (r *probeRows) Next(dest []driver.Value) error {
	err := r.Rows.Next(dest)
	if err == nil {
		r.query.rows++
	}
	return err
}

// Driver 无参数，返回独立库原有的 SQLite 驱动，不打开连接，无错误。
func (p *syncProbe) Driver() driver.Driver { return p.source }

// Connect 接收 ctx（建连上下文），返回包裹的测试连接或取消、驱动错误。缺失观测能力时停止，避免漏计语句。
func (p *syncProbe) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := p.source.Open(p.dsn)
	if err != nil {
		return nil, err
	}
	tx, begin := c.(driver.ConnBeginTx)
	_, query := c.(driver.QueryerContext)
	_, exec := c.(driver.ExecerContext)
	if !begin || !query || !exec {
		_ = c.Close()
		return nil, errors.New("测试驱动无法观测同步事务")
	}
	return &probeConn{Conn: c, ConnBeginTx: tx, probe: p}, nil
}

// Prepare 接收 query（预编译语句），返回原语句或驱动错误。计量中不允许静默切换到未观测的预编译执行路径。
func (c *probeConn) Prepare(query string) (driver.Stmt, error) {
	if c.probe.active {
		return nil, errors.New("同步基准出现未覆盖的预编译语句")
	}
	return c.Conn.Prepare(query)
}

// capture 接收 query（参数化 SQL）和 args（位置参数），返回本轮记录。采样关闭时直接跳过，不改动驱动参数。
func (c *probeConn) capture(query string, args []driver.NamedValue) *probeQuery {
	if !c.probe.active {
		return nil
	}
	q := &probeQuery{sql: query}
	for _, arg := range args {
		q.args = append(q.args, arg.Value)
	}
	c.probe.queries = append(c.probe.queries, q)
	return q
}

// QueryContext 接收 ctx（取消上下文）、query（查询）和 args（绑定值），返回计行游标或原始查询错误。沿用原事务快照。
func (c *probeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q := c.capture(query, args)
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	if q == nil || err != nil {
		return rows, err
	}
	return &probeRows{Rows: rows, query: q}, nil
}

// ExecContext 接收 ctx（取消上下文）、query（写语句）及 args（绑定值），返回执行结果或原始错误。写入只执行一次。
func (c *probeConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.capture(query, args)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

// observeSyncStore 接收 t（测试或基准）和 st（已经迁移的独立项目库），返回观测仓储和探针。
// 用同一文件的新连接串行操作，沿用外键、立即事务和内核账本。原仓储只在计时阶段使用，连接失败终止本组。
func observeSyncStore(t testing.TB, st *Store) (*Store, *syncProbe) {
	t.Helper()
	var file string
	if err := st.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file); err != nil || file == "" {
		t.Fatal("无法定位测试主库", err)
	}
	p := &syncProbe{source: st.db.Driver(), dsn: file + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_txlock=immediate"}
	db := sql.OpenDB(p)
	db.SetMaxOpenConns(1)
	// 无参清理函数只释放探针拥有的连接池。临时目录由测试框架在所有连接关闭后回收。
	t.Cleanup(func() { _ = db.Close() })
	wb, err := wbstore.Wrap(db, st.wb.Cipher())
	if err != nil {
		t.Fatal(err)
	}
	observed := NewStore(wb)
	// 生产计时库创建样本时已解析写保护文件。观测连接也预先解析，避免把仅首轮出现的路径查询计入每次合入。
	if err := observed.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	observed.endProjectWrite()
	return observed, p
}

// syncCost 汇总调用中返回的行数、任务主键读取次数、数据库实际变更行数和执行语句数。
type syncCost struct {
	rows, taskReads, writes, statements int
}

// countChanges 接收 t（测试上下文）和 db（单连接库），返回包含触发器写入在内的总变更数。读取失败立即终止。
func countChanges(t testing.TB, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// measure 接收 t（测试上下文）、db（观测库）及 action（单次适配器操作），返回实际开销。数据库读取或计划异常时失败。
// 结束原事务后再解释捕获的原语句，避免独占连接自锁。解释写语句不会再次执行写入，不向日志打印任何绑定值。
func (p *syncProbe) measure(t testing.TB, db *sql.DB, action func()) syncCost {
	t.Helper()
	before := countChanges(t, db)
	p.queries = nil
	p.active = true
	action()
	p.active = false
	cost := syncCost{writes: countChanges(t, db) - before, statements: len(p.queries)}
	for i, q := range p.queries {
		cost.rows += q.rows
		if strings.HasPrefix(q.sql, taskSelect(true)+" WHERE id=?") {
			cost.taskReads++
		}
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q.sql)), "PRAGMA ") {
			continue
		}
		rows, err := db.Query("EXPLAIN QUERY PLAN "+q.sql, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, parent, reserved int
			var detail string
			if err := rows.Scan(&id, &parent, &reserved, &detail); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			t.Logf("语句 %d，返回 %d 行，计划 %s", i+1, q.rows, detail)
			// 常量子查询不随项目规模增长。实体表和同步账本必须按键查找，覆盖索引全扫也算退化。
			if strings.HasPrefix(detail, "SCAN ") && detail != "SCAN CONSTANT ROW" {
				t.Errorf("单条同步出现扫描 %s", detail)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return cost
}
