// 笔记恢复使用单独的事务仓储。普通操作仍使用原连接池，不全局切换数据库连接。
package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/syncer"
	"os"
	"path/filepath"
	"strings"
)

// noteDatabase 限定仓储实际使用的数据库操作。恢复时所有读写必须使用同一事务快照。
type noteDatabase interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
 // QueryRowContext 输入取消上下文、查询和绑定值，返回单行，错误在 Scan 暴露。权限复核沿用当前事务，不能切回连接池读取旧权限。
 QueryRowContext(context.Context, string, ...any) *sql.Row
	Begin() (*sql.Tx, error)
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

// restoreDB 在已有事务中调用仓储，禁止误开第二条连接或在恢复期间提交内层事务。
type restoreDB struct{ *sql.Tx }

// Begin 无参数，返回空事务和嵌套事务错误，由最外层决定提交或回滚。
func (restoreDB) Begin() (*sql.Tx, error) {
	return nil, errors.New("笔记事务内不能再次开启事务")
}

// BeginTx 接收上下文和隔离选项，返回空事务与错误。内部写入必须复用外层事务。
func (r restoreDB) BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error) { return r.Begin() }

// restoreRows 将 records（快照记录）按 opts（合入策略）写到同一 SQLite 事务，ctx 控制取消。
// 返回恢复统计与错误。独立宿主设置、摘要及跨模块通知只能在事务提交后调用，避免回滚期间泄漏临时状态。
func (a *NotesAdapter) restoreRows(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	if len(records) == 0 {
		return syncer.RestoreResult{}, errors.New("空快照不能用于清空本机知识库")
	}
	var local, external []syncer.ChangeRecord
	for _, r := range records {
		if r.EntityType == "settings" || r.EntityType == "note_digest" {
			external = append(external, r)
		} else {
			local = append(local, r)
		}
	}
	if len(local) == 0 && len(records) > 0 {
		return a.applySnapshotRows(external, opts)
	}
	tx, err := a.st.db.BeginTx(ctx, nil)
	if err != nil {
		return syncer.RestoreResult{}, err
	}
	defer tx.Rollback()
	guarded, err := beginRemoteWrite(tx)
	if err != nil {
		return syncer.RestoreResult{}, err
	}
	// 在事务取得写锁后再次核对，封住保存保护副本时另一窗口提交编辑的时间窗口。
	if a.importBaseline != "" {
		_, version, err := importBaseline(tx)
		if err != nil {
			return syncer.RestoreResult{}, err
		}
		if version != a.importBaseline {
			return syncer.RestoreResult{}, errors.New("保护副本生成期间本机内容已变化，请重新预检")
		}
	}
	var pending []events.Event
	var purged []string
	// 回调捕获的列表仅由当前恢复协程使用，提交前不触发任何外部调用。
	staged := &Store{wb: a.st.wb, db: restoreDB{tx}, publish: func(e events.Event) { pending = append(pending, e) }}
	temp := &NotesAdapter{st: staged, OnNotePurged: func(id string) { purged = append(purged, id) }}
	res, err := temp.applySnapshotRows(local, opts)
	if err != nil {
		return syncer.RestoreResult{}, err
	}
	if res.Skipped > 0 {
		return syncer.RestoreResult{}, fmt.Errorf("有 %d 条不可恢复的记录，本次操作已回滚", res.Skipped)
	}
	if guarded {
		if _, err = tx.Exec("DELETE FROM notes_remote_write"); err != nil {
			return syncer.RestoreResult{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return syncer.RestoreResult{}, err
	}
	for _, id := range purged {
		if a.OnNotePurged != nil {
			a.OnNotePurged(id)
		}
	}
	if len(purged) > 0 {
		a.st.purgeDigests(purged, true)
	}
	if a.st.publish != nil {
		for _, e := range pending {
			a.st.publish(e)
		}
	}
	if len(external) > 0 {
		result, err := a.applySnapshotRows(external, opts)
		res.Restored += result.Restored
		res.Skipped += result.Skipped
		if err != nil || result.Skipped > 0 {
			res.Warnings = append(res.Warnings, "笔记已恢复，部分外部摘要或排版设置无法恢复")
		}
	}
	if a.st.hasNoteDigestsTable() || a.st.hooks.DigestBridge != nil {
		if protections, e := a.st.EffectiveProtectionMap(); e == nil {
			for id, p := range protections {
				if !p.AllowedForAI() {
					a.st.purgeDigests([]string{id}, true)
				}
			}
		}
	}
	return res, nil
}

// restoreFiles 预检并安装 bundle（归档）的附件，opts 指定目标和权限，ctx 用于中止在途恢复。
// 返回恢复统计与错误。使用同盘临时目录暂存，禁止符号链接和同名冲突，失败只撤销本次新装的原件。
func (a *NotesAdapter) restoreFiles(ctx context.Context, bundle BackupBundle, opts RestoreBackupOpts) (syncer.RestoreResult, error) {
	var empty syncer.RestoreResult
	if len(bundle.Assets) == 0 {
		return a.restoreRows(ctx, bundle.Records, opts.ApplyOpts)
	}
	dir := opts.AssetsDir
	if dir == "" {
		return empty, errors.New("归档含附件原件，缺少本机恢复目录")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return empty, err
	}
	stage, err := os.MkdirTemp(dir, ".restore-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(stage)
	seen := map[string]bool{}
	for _, b := range bundle.Assets {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		if seen[b.Filename] || strings.HasPrefix(b.Filename, ".") || b.SHA256 == "" {
			return empty, errors.New("附件名称重复、隐藏或缺少校验和")
		}
		seen[b.Filename] = true
		if _, err := WriteAttachmentAtomically(stage, b.Filename, b.Data, b.SHA256); err != nil {
			return empty, err
		}
	}
	assetMu.Lock()
	defer assetMu.Unlock()
	var installed []string
	committed := false
	defer func() {
		if !committed {
			for _, name := range installed {
				_ = os.Remove(name)
			}
		}
	}()
	for _, b := range bundle.Assets {
		name := filepath.Join(dir, b.Filename)
		// 已存在的同名文件只允许复用相同内容。硬链接创建具备排他性，避免并发上传被重命名覆盖。
		if info, err := os.Lstat(name); err == nil {
			if !info.Mode().IsRegular() || info.Size() != b.SizeBytes {
				return empty, fmt.Errorf("本机附件 %s 同名冲突", b.Filename)
			}
			raw, err := os.ReadFile(name)
			if err != nil || SHA256Hex(raw) != b.SHA256 {
				return empty, fmt.Errorf("本机附件 %s 校验冲突", b.Filename)
			}
			continue
		} else if !os.IsNotExist(err) {
			return empty, err
		}
		if err := os.Link(filepath.Join(stage, b.Filename), name); err != nil {
			return empty, err
		}
		installed = append(installed, name)
	}
	res, err := a.restoreRows(ctx, bundle.Records, opts.ApplyOpts)
	committed = err == nil
	return res, err
}
