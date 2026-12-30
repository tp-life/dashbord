// 学习工作单元将业务写入和待登记意图一起提交。内核钩子使用独立连接，只能在提交后调用。
package practice

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// practiceDB 让同一组仓储方法可在普通查询、快照读事务和恢复写事务间复用。
type practiceDB interface {
	// QueryContext 接收上下文、SQL 和绑定参数，返回当前工作单元的游标或查询错误。取消时由驱动释放只读查询。
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// 同一数据库可能有多个 Store 包装器。只串行分发意图，避免较早删除的回执盖过较晚的新建。
var dispatchMu sync.Mutex

// beginLocalWrite 接收本机主库 db（*sql.DB），返回独占连接、已取得写权限的事务或原始数据库错误。
// 业务尚未执行时才处理旧快照和立即返回的写锁冲突。已按宿主超时等待的普通锁竞争直接返回。
func beginLocalWrite(db *sql.DB) (*sql.Conn, *sql.Tx, error) {
	ctx := context.Background()
	for attempt := 0; ; attempt++ {
		conn, err := db.Conn(ctx)
		if err != nil {
			return nil, nil, err
		}
		started := time.Now()
		tx, err := conn.BeginTx(ctx, nil)
		if err == nil {
			// 延迟事务必须在首个查询前取得写权限。恒假条件不修改任何行，也不产生同步事件。
			_, err = tx.Exec("UPDATE practice_pending SET deleted=deleted WHERE 0")
			if err == nil {
				return conn, tx, nil
			}
			_ = tx.Rollback()
		}
		// WAL 上过期的读快照不能升级。立即事务在 BeginTx 就可能返回该错误，仅重试同一连接没有意义。
		// 部分连接在锁升级时直接返回普通 SQLITE_BUSY，不会执行宿主的等待策略。只在快速失败时换一次连接，
		// 防止再次等待完整的 busy_timeout。此处尚未读取业务状态，不会重复执行版本写入、回调或同步登记。
		var sqlite interface{ Code() int }
		retry := errors.As(err, &sqlite) && (sqlite.Code() == 517 || (sqlite.Code() == 5 && time.Since(started) < 100*time.Millisecond))
		if retry {
			// Raw 回调不访问底层驱动对象，返回标准错误让连接池移除失效连接。
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
		if !retry || attempt != 0 {
			return nil, nil, err
		}
	}
}

// localWrite 接收 s（仓储）和 fn（使用事务仓储的写操作），返回类型 T 的业务结果。
// 业务或意图落库失败时整个事务回滚。已提交后登记失败不重做业务，留给补偿队列。
func localWrite[T any](s *Store, fn func(*Store) (T, error)) (T, error) {
	var zero T
	// 旧键只在事务外读取，避免单连接宿主死锁。首个本地业务写入与初始策略共用事务，失败时一并回滚。
	env, err := s.reviewEnv()
	if err != nil {
		return zero, err
	}
	conn, tx, err := beginLocalWrite(s.wb.DB())
	if err != nil {
		return zero, err
	}
	defer conn.Close()
	defer tx.Rollback()
	unit := &Store{wb: s.wb, tx: tx}
	if err = unit.freezeReview(env); err != nil {
		return zero, err
	}
	result, err := fn(unit)
	if err != nil {
		return zero, err
	}
	if unit.intentErr != nil {
		return zero, unit.intentErr
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	// 释放连接后才能分发意图。单连接宿主的登记钩子要借用同一个库，不能一直等到函数返回。
	_ = conn.Close()
	// 成绩等追加型记录提交后不能向用户报告写入失败，否则重试会重复计分。
	// 失败的登记仍在本机主库，设置页和同步前检查会明确报告未完成状态。
	if err = s.flushPending(); err != nil {
		slog.Warn("学习记录已保存在本机，等待重试同步登记")
	}
	return result, nil
}

// write 接收 fn（仅返回错误的本地操作），返回业务或事务错误。与带返回值的写入共用提交规程。
func (s *Store) write(fn func(*Store) error) error {
	_, err := localWrite(s, func(unit *Store) (struct{}, error) { return struct{}{}, fn(unit) })
	return err
}

// recordSyncChange 接收实体类型、稳定键（string）和删除标记（bool），无返回值。
// 同键仅保留最新意图。首个写入错误交给事务统一回滚，远端合入路径不调用本方法。
func (s *Store) recordSyncChange(kind, id string, deleted bool) {
	if s.intentErr != nil {
		return
	}
	if s.tx == nil {
		s.intentErr = errors.New("缺少学习写入事务")
		return
	}
	_, s.intentErr = s.tx.Exec(`INSERT OR REPLACE INTO practice_pending(kind,entity_id,deleted) VALUES(?,?,?)`, kind, id, deleted)
}

// flushPending 无参数，按提交顺序登记并返回首个错误。先关闭读取游标，避免单连接宿主死锁。
// 自增序号只用于本机确认，钩子永远使用业务键。崩溃后按相同键重发只会更新同一条出站记录。
func (s *Store) flushPending() error {
	dispatchMu.Lock()
	defer dispatchMu.Unlock()
	rows, err := s.db().Query(`SELECT seq,kind,entity_id,deleted FROM practice_pending ORDER BY seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct {
		seq      int64
		kind, id string
		deleted  bool
	}
	var batch []change
	for rows.Next() {
		var c change
		if err = rows.Scan(&c.seq, &c.kind, &c.id, &c.deleted); err != nil {
			return err
		}
		batch = append(batch, c)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, c := range batch {
		if err = s.wb.RecordSyncChange(SyncModPractice, c.kind, c.id, c.deleted); err != nil {
			return fmt.Errorf("学习记录已保存在本机，等待同步登记：%w", err)
		}
		if _, err = s.db().Exec("DELETE FROM practice_pending WHERE seq=?", c.seq); err != nil {
			return err
		}
	}
	return nil
}

// retryPending 以 ctx（模块上下文）控制生命周期，无返回值。失败保留原意图，每分钟补偿一次，关闭模块后停止。
func (s *Store) retryPending(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := s.flushPending(); err != nil {
			continue
		}
	}
}
