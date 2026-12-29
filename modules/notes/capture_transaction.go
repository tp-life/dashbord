// 捕获和整理的本地事务。正文、段落、修订、动作和收件箱状态均归属 notes 模块并在同一次提交中生效。
package notes

import (
	"database/sql"

	"github.com/tp-life/workbench/module"
)

// captureChange 保存现有同步钩子的参数。只在当前事务内存中暂存，提交后按原实体 ID 投递。
type captureChange struct {
	module, kind, id string
	deleted          bool
}

// captureTransaction 是一次写入的临时状态。只允许事务持有者使用，不可复用或跨协程共享。
type captureTransaction struct {
	settings NotesSettings
	changes  map[captureChange]bool
	changed  map[string]bool
}

// migrateCaptureHash 接收模块迁移事务，幂等添加请求指纹字段。失败交给宿主回滚，绝不在读取时自动修改表。
func migrateCaptureHash(tx *sql.Tx) error {
	return ensureColumnTx(tx, "notes_captures", "request_hash", "TEXT NOT NULL DEFAULT ''")
}

// withCaptureTransaction 运行接收临时模块的写入函数。返回设置、业务校验、写入、提交或同步投递错误。
// 先锁住和普通编辑器共享的追加互斥锁，再开 SQLite 事务，保证检查、读改写与保存历史之间不被另一请求穿插。
func (m *Module) withCaptureTransaction(run func(*Module) error) error {
	if m.IsEnabled != nil && !m.IsEnabled() {
		return module.ErrModuleDisabled
	}
	appendMu.Lock()
	defer appendMu.Unlock()
	settings, err := m.st.GetNotesSettings()
	if err != nil {
		return err
	}
	tx, err := m.st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state := &captureTransaction{settings: settings, changes: map[captureChange]bool{}, changed: map[string]bool{}}
	scoped := &Module{st: &Store{wb: m.st.wb, db: restoreDB{tx}, captureTx: state}, unlock: m.unlock, assetsDir: m.assetsDir}
	if err := run(scoped); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 外部同步钩子独立使用宿主连接，不能持有数据库写锁调用。即使某条失败也继续处理其余实体。
	var first error
	for c := range state.changes {
		if err := m.st.RecordSyncChangeErr(c.module, c.kind, c.id, c.deleted); err != nil && first == nil {
			first = err
		}
	}
	for id := range state.changed {
		m.changed(id)
	}
	return first
}
