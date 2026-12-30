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
	// 仅隔离库的交错读取用例在指定语句前同步触发另一连接。普通测量不设置回调。
	beforeQuery func(string)
	source      driver.Driver
	dsn         string
	active      bool
	queries     []*probeQuery
}

// probeQuery 记录原始参数化语句和返回到 Go 的行数。绑定参数仅用于本轮查询计划，不进入日志。
type probeQuery struct {
	sql  string
	args []any
	rows int
	plan []string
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

// probeStmt 保留原语句的关闭和参数数量约束。计量时以每次实际执行为单位，未执行的预编译不计入读写。
type probeStmt struct {
	driver.Stmt
	conn *probeConn
	sql  string
}

// Prepare 接收 query（预编译语句），返回观测语句或驱动错误。数据库连接由独占测试库管理。
// 看板批量登记会复用 INSERT RETURNING，必须在执行时才能得到各卡片的实际参数与返回行数。
func (c *probeConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	_, queryOK := stmt.(driver.StmtQueryContext)
	_, execOK := stmt.(driver.StmtExecContext)
	if !queryOK || !execOK {
		_ = stmt.Close()
		return nil, errors.New("测试驱动无法观测预编译语句")
	}
	return &probeStmt{Stmt: stmt, conn: c, sql: query}, nil
}

// QueryContext 接收 ctx（请求上下文）和 args（本次参数），返回计行游标或底层错误。写入带返回值时也只执行一次。
func (s *probeStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	q := s.conn.capture(s.sql, args)
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	if q == nil || err != nil {
		return rows, err
	}
	return &probeRows{Rows: rows, query: q}, nil
}

// ExecContext 接收 ctx（请求上下文）和 args（本次参数），返回原执行结果或错误。变更行数由同连接统一核算。
func (s *probeStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.conn.capture(s.sql, args)
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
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
	if c.probe.beforeQuery != nil {
		c.probe.beforeQuery(query)
	}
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
	return NewStore(wb), p
}

// syncCost 汇总调用中返回的行数、任务主键读取次数、数据库实际变更行数、执行语句数和非常量扫描节点数。
type syncCost struct {
	rows, taskReads, writes, statements, scans int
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

// inspect 接收 t（测试上下文）、db（观测库）及 action（单次适配器操作），返回实际开销。数据库读取或计划异常时失败。
// 结束原事务后再解释捕获的原语句，避免独占连接自锁。解释写语句不会再次执行写入，不向日志打印任何绑定值。
func (p *syncProbe) inspect(t testing.TB, db *sql.DB, action func()) syncCost {
	t.Helper()
	before := countChanges(t, db)
	p.queries = nil
	p.active = true
	action()
	p.active = false
	cost := syncCost{writes: countChanges(t, db) - before, statements: len(p.queries)}
	for i, q := range p.queries {
		cost.rows += q.rows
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
			q.plan = append(q.plan, detail)
			// 常量子查询不随项目规模增长。旧版对照需要保留扫描次数，新版由预算用例拒绝任何非常量扫描。
			if strings.HasPrefix(detail, "SCAN ") && detail != "SCAN CONSTANT ROW" {
				cost.scans++
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return cost
}
