// 学习工作单元将业务写入和待登记意图一起提交。内核钩子使用独立连接，只能在提交后调用。
package practice

import (
	"context"
	"database/sql"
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

// localWrite 接收 s（仓储）和 fn（使用事务仓储的写操作），返回类型 T 的业务结果。
// 业务或意图落库失败时整个事务回滚。已提交后登记失败不重做业务，留给补偿队列。
func localWrite[T any](s *Store, fn func(*Store) (T, error)) (T, error) {
	var zero T
	// 旧键只在事务外读取，避免单连接宿主死锁。首个本地业务写入与初始策略共用事务，失败时一并回滚。
	env, err := s.reviewEnv()
	if err != nil {
		return zero, err
	}
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	// 部分宿主使用延迟事务。模板保存等操作要先读取策略和旧版本，
	// 若另一连接在首次读取后提交，SQLite 无法把旧快照升级为写事务（517）。
	// 用恒假条件在读取前取得写权限，沿用连接的等待上限，不改行、不产生同步意图。
	// 已使用立即事务的宿主保持原锁；不得重放业务回调，以免重复计分或登记。
	if _, err = tx.Exec("UPDATE practice_pending SET deleted=deleted WHERE 0"); err != nil {
		return zero, err
	}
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
