// 项目正文写入、冲突决议、永久清理与宿主恢复互斥。只保存当前进程中尚未结束的操作，重启后的同步暂停仍以恢复记录为准。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// projectWriteState 的 owner 仅允许本次受保护的恢复进入，writers 统计尚未返回的写入调用。exclusive 标记清理或决议独占的账本复核与登记窗口。
type projectWriteState struct {
	owner     *restoreSession
	writers   int
	exclusive error
}

// 同一个连接池可通过多个仓储实例访问，独立库之间不能互相阻塞。
// 仅在登记和释放时持有互斥锁，数据库事务、外部所有者回调及出站登记均在锁外执行。
var projectWrites = struct {
	sync.Mutex
	active map[*sql.DB]projectWriteState
}{active: make(map[*sql.DB]projectWriteState)}

var errProjectRestoring = errors.New("项目正在恢复，请保留编辑内容，恢复结束后刷新再提交")

// beginProjectWrite 无参数，返回是否因恢复或清理占用而拒绝写入的错误。成功后必须配对调用 endProjectWrite。
// 普通编辑之间仍按原事务和版本规则并发。不能等待恢复完成再自动执行旧草稿，否则会覆盖刚恢复的版本。
func (s *Store) beginProjectWrite() error {
	return s.enterProjectWrite(nil)
}

// enterProjectWrite 接收 session（*restoreSession，普通写入为空），返回占用错误或 nil。
// 直接调用适配器的兼容路径也要登记，不能在另一仓储正为宿主恢复时从旁写入。
func (s *Store) enterProjectWrite(session *restoreSession) error {
	projectWrites.Lock()
	defer projectWrites.Unlock()
	state := projectWrites.active[s.db]
	if state.exclusive != nil {
		return state.exclusive
	}
	if state.owner != nil && state.owner != session {
		return errProjectRestoring
	}
	state.writers++
	projectWrites.active[s.db] = state
	return nil
}

var errProjectCleaning = errors.New("正在核对项目永久清理，请保留编辑内容并稍后重试")

// beginCleanupWrite 无参数，返回清理窗口占用错误或 nil，成功后由 endProjectWrite 释放。
// 同一连接池可能有多个仓储和互不共享的删除锁。先排除已入库但还在登记的编辑，
// 再读取冲突和出站，避免在读取后到事务提交前新增本机修改。互斥锁只保护计数，不跨越数据库或能力调用。
func (s *Store) beginCleanupWrite() error {
	return s.beginExclusiveProjectWrite(errProjectCleaning)
}

// beginExclusiveProjectWrite 接收 reason（error，本次独占操作的占用提示），返回占用错误或 nil。
// 仅在连接池空闲时登记。临界区不执行数据库操作，调用方在账本登记完成后释放，避免嵌套调用阻塞。
func (s *Store) beginExclusiveProjectWrite(reason error) error {
	projectWrites.Lock()
	defer projectWrites.Unlock()
	if state, busy := projectWrites.active[s.db]; busy {
		if state.owner != nil {
			return errProjectRestoring
		}
		if state.exclusive != nil {
			return state.exclusive
		}
		return reason
	}
	projectWrites.active[s.db] = projectWriteState{writers: 1, exclusive: reason}
	return nil
}

// endProjectWrite 无参数和返回值，普通写入完成后释放一次登记，不访问数据库。
// 嵌套的冲突决议和仓储操作分别计数，直到最外层完成同步登记才允许恢复。空闲时移除连接池引用。
func (s *Store) endProjectWrite() {
	projectWrites.Lock()
	defer projectWrites.Unlock()
	state := projectWrites.active[s.db]
	state.writers--
	if state.writers == 0 && state.owner == nil {
		delete(projectWrites.active, s.db)
	} else {
		projectWrites.active[s.db] = state
	}
}

// BeginRestoreWriteV1 接收 ctx（绑定保护副本的恢复请求），返回幂等释放函数或取消、缺失保护、写入冲突错误。
// 从复核队列前一直保留到宿主核对账本或确认失败。已有编辑可能还在提交出站，必须先退出、刷新再预览。
func (a *ProjectsAdapter) BeginRestoreWriteV1(ctx context.Context) (func(), error) {
	session, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if session == nil || session.checkpoint == "" || session.owned == nil {
		return nil, errRestorePending
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db := a.st.db
	projectWrites.Lock()
	defer projectWrites.Unlock()
	if _, busy := projectWrites.active[db]; busy {
		return nil, errors.New("项目有写入尚未结束，请稍后重新核对")
	}
	projectWrites.active[db] = projectWriteState{owner: session}
	// 无参释放函数不返回错误。重复调用不得解除下一次恢复的独占状态，失败退出也要允许用户处理现场。
	return sync.OnceFunc(func() {
		projectWrites.Lock()
		delete(projectWrites.active, db)
		projectWrites.Unlock()
	}), nil
}
