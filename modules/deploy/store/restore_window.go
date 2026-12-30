// 部署实例属于部署仓储。宿主重建共享同步通道的账本时，所有同库入口必须共同保护可移植配置。
// 进程内登记配合主库旁的文件锁。重启后由持久恢复回执与待补登记录接管，锁不同步、不进入备份。
package deploystore

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"sync"

	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/hostkit/dbguard"
)

// ErrDeploymentRestoring 供编辑和交付入口提示用户保留输入。旧操作不能排队等到新版本恢复后自动执行。
var ErrDeploymentRestoring = errors.New("部署实例正在恢复，请保留当前内容，稍后刷新再操作")

// deploymentWindow 在单个连接池内合并普通操作的共享占用，跨池和跨进程用独立的部署文件锁协调。
type deploymentWindow struct {
	active      int
	restore     bool
	used        bool
	closed      bool
	releaseFile func()
}

// 短锁只保护名册，发布、网络、回执、SQLite 事务及其他所有者的回调都在锁外执行。
var deploymentWindows = struct {
	sync.Mutex
	byDB map[*sql.DB]*deploymentWindow
}{byDB: make(map[*sql.DB]*deploymentWindow)}

// claimDeploymentWindow 接收 ctx（当前请求）及 restore（是否独占恢复），返回登记或占用、文件错误。
// 相同连接池内的嵌套发布共用一个文件锁，避免命令执行时长期占用 SQLite 连接。
// 首次操作在互斥锁外打开文件，之后再核对名册，覆盖其他协程先登记的情况以及无文件的内存库。
func (s *Store) claimDeploymentWindow(ctx context.Context, restore bool) (*deploymentWindow, error) {
	var release func()
	for {
		deploymentWindows.Lock()
		current := deploymentWindows.byDB[s.db]
		if current != nil {
			if !restore && !current.restore {
				current.active++
			}
			deploymentWindows.Unlock()
			if release != nil {
				release()
			}
			if restore || current.restore {
				return nil, ErrDeploymentRestoring
			}
			return current, nil
		}
		if release != nil {
			w := &deploymentWindow{restore: restore, releaseFile: release}
			if !restore {
				w.active = 1
			}
			deploymentWindows.byDB[s.db] = w
			deploymentWindows.Unlock()
			return w, nil
		}
		deploymentWindows.Unlock()

		// 只申请一次非阻塞文件锁。循环第二次只完成名册登记，不等待占用者也不重试旧请求。
		file, err := s.writeLocation.Resolve(ctx, s.db, "deploy")
		if err != nil {
			return nil, err
		}
		release, err = file.Try(restore)
		if errors.Is(err, dbguard.ErrBusy) {
			return nil, ErrDeploymentRestoring
		}
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
	}
}

// leave 接收 db（主库连接池）和 closeRestore（是否关闭本次恢复），无返回值或错误。
// 操作返回和独占关闭各自只能调用一次。即使调用者提前关闭，必须等已经进入的事务退出才能释放文件。
func (w *deploymentWindow) leave(db *sql.DB, closeRestore bool) {
	deploymentWindows.Lock()
	if closeRestore {
		w.closed = true
	} else {
		w.active--
	}
	done := w.active == 0 && (!w.restore || w.closed)
	if done {
		delete(deploymentWindows.byDB, db)
	}
	deploymentWindows.Unlock()
	if done {
		w.releaseFile()
	}
}

// BeginDeploymentOperation 无参数，返回无参、无返回值的幂等释放函数，恢复已占用或文件不可用时返回错误。
// 发布和回滚在读取目标前登记，直到远端操作和出站回执结束。普通操作继续使用原有实例级互斥与版本校验。
func (s *Store) BeginDeploymentOperation() (func(), error) {
	w, err := s.claimDeploymentWindow(context.Background(), false)
	if err != nil {
		return nil, err
	}
	// 无参数与返回值。每个取得的份额只归还一次，避免旧操作清除新一轮登记。
	return sync.OnceFunc(func() { w.leave(s.db, false) }), nil
}

// BeginDeploymentRestoreV1 接收 ctx（本次恢复上下文）和 expected（安全副本的实例标识与完整摘要）。
// 返回一次性条件恢复函数、幂等释放函数或占用、缺失基线、待补登、版本冲突错误。
// 即使来源没有实例也要独占到通道账本确认，避免新增部署的出站在账本重置时一并丢失。
func (b *DeploymentSyncV1) BeginDeploymentRestoreV1(ctx context.Context, expected map[string]string) (
	func(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts) (int, error), func(), error,
) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if expected == nil {
		return nil, nil, errors.New("缺少部署安全副本的版本")
	}
	db := b.st.db
	window, err := b.st.claimDeploymentWindow(ctx, true)
	if errors.Is(err, ErrDeploymentRestoring) {
		return nil, nil, errors.New("部署实例仍有操作尚未完成，请稍后重新核对")
	}
	if err != nil {
		return nil, nil, err
	}
	// 无参关闭回调没有返回值或错误。已经进入的写事务会在退出后归还最后一份占用。
	release := sync.OnceFunc(func() { window.leave(db, true) })
	// 先在自身事务核对保护副本，避免等到另一所有者已提交才发现本机版本过期。
	// 固定摘要副本，交付时仍在实际写事务中复核，防止其他连接池在间隙更新。
	baseline := maps.Clone(expected)
	if err := b.verifyRestoreWindow(ctx, baseline); err != nil {
		release()
		return nil, nil, err
	}
	// apply 接收 op（交付上下文）、rows（部署分区记录）、opts（本机凭据授权）。
	// 只返回实际提交数及错误。释放后、重复使用或原请求取消时均拒绝执行，不自动重放。
	apply := func(op context.Context, rows []syncer.ChangeRecord, opts syncer.ApplyOpts) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		deploymentWindows.Lock()
		if window.closed || window.used {
			deploymentWindows.Unlock()
			return 0, errors.New("部署恢复确认已失效，请重新核对")
		}
		window.used = true
		window.active++
		deploymentWindows.Unlock()
		// 交付退出只归还事务份额，独占权由宿主完成账本和回执后另行释放。
		defer window.leave(db, false)
		return b.restoreSnapshot(op, rows, opts, baseline)
	}
	return apply, release, nil
}

// verifyRestoreWindow 接收 ctx（请求上下文）和 expected（本机全量实例摘要），返回读取、取消或版本错误。
// 只读事务保持待办和正文属于同一快照，函数返回前释放连接，避免后续项目事务在单连接库等待自身。
func (b *DeploymentSyncV1) verifyRestoreWindow(ctx context.Context, expected map[string]string) error {
	tx, err := b.st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = requireDeploymentReceipts(tx); err != nil {
		return err
	}
	return b.checkDeploymentBaseline(ctx, tx, expected)
}

// checkDeploymentBaseline 接收 ctx（取消上下文）、tx（当前读写事务）和 expected（保护摘要）。
// 返回完整性、版本或读取错误。摘要包含已有凭据，忽略运行状态和本机虚拟实例，避免普通探活干扰恢复。
func (b *DeploymentSyncV1) checkDeploymentBaseline(ctx context.Context, tx *sql.Tx, expected map[string]string) error {
	rows, err := b.st.deploymentRowsForSync(tx)
	if err != nil {
		return errors.New("无法复核本机部署保护记录")
	}
	changed := errors.New("生成安全副本后部署数据已变化，请重新核对")
	// 保护范围也覆盖自定义环境和已改名默认项，不能用旧副本覆盖确认期间的新名称。
	envs, err := readEnvironments(tx, "", "")
	if err != nil {
		return err
	}
	for _, e := range envs {
		if expected[e.ID] != environmentRecord(e).Hash {
			return changed
		}
	}
	if len(rows)+len(envs) != len(expected) {
		return changed
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := deploymentRecord(row, true)
		if err != nil || expected[row.ID] != r.Hash {
			return changed
		}
	}
	return ctx.Err()
}
