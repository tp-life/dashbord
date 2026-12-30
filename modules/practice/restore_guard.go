// 学习恢复使用宿主公开的保护与回执协议。磁盘副本归宿主所有，本机模块只持有随机编号，永不写入来源路径或明文。
package practice

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// restoreGuardKey 将本次上下文限定到当前适配器。不会让另一个数据库的恢复使用本次许可。
type restoreGuardKey struct{ owner *PracticeAdapter }

// practiceGuard 按宿主的预览、绑定、写入、回执顺序仅在单次请求中使用。预览与确认使用各自的上下文。
type practiceGuard struct {
	digest, checkpoint, attempt, prior string
	local                              bool
	checkQueue                         func(context.Context) error
}

// WithRestorePolicyV1 接收请求上下文及凭据开关，返回隔离的恢复上下文，无错误。凭据开关不授予学习数据的模型调用权限。
func (a *PracticeAdapter) WithRestorePolicyV1(ctx context.Context, _ bool) context.Context {
	return context.WithValue(ctx, restoreGuardKey{a}, &practiceGuard{})
}

// restoreRequest 接收请求上下文，返回本次保护状态或空。直接调用适配器的旧宿主不具备本机副本恢复权限。
func (a *PracticeAdapter) restoreRequest(ctx context.Context) *practiceGuard {
	g, _ := ctx.Value(restoreGuardKey{a}).(*practiceGuard)
	return g
}

// WithLocalRestoreV1 接收宿主本机恢复请求，返回只允许保留额外本机记录的上下文，无磁盘操作或错误。
func (a *PracticeAdapter) WithLocalRestoreV1(ctx context.Context) context.Context {
	return context.WithValue(ctx, restoreGuardKey{a}, &practiceGuard{local: true})
}

// restorePending 接收只读或事务仓储，返回保护编号、操作编号及数据库错误。单行查询无需额外锁，写事务会重读确认。
func restorePending(s *Store) (string, string, error) {
	var key, attempt string
	err := s.db().QueryRow("SELECT checkpoint,attempt FROM practice_restore_guard WHERE id=1").Scan(&key, &attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return key, attempt, err
}

// PendingRestoreV1 接收宿主查询上下文，返回尚未核销的本机副本与操作编号，取消或读取失败时阻止同步。
func (a *PracticeAdapter) PendingRestoreV1(ctx context.Context) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	return restorePending(a.st)
}

// BindRestoreGuardV1 接收恢复上下文和本机保护记录，返回版本、摘要或存储错误。只保存摘要，写入前必须再次计算。
func (a *PracticeAdapter) BindRestoreGuardV1(ctx context.Context, records []syncer.ChangeRecord) error {
	g := a.restoreRequest(ctx)
	if g == nil || g.digest != "" {
		return errors.New("学习保护请求无效或已绑定")
	}
	private, err := validateSnapshot(records)
	if err != nil || !private {
		return errors.New("本机保护范围不完整")
	}
	manifest, err := describeArchive(records, true)
	if err != nil {
		return err
	}
	_, prior, err := a.PendingRestoreV1(ctx)
	if err != nil {
		return err
	}
	g.digest, g.prior = manifest.Digest, prior
	return nil
}

// ArmRestoreV1 接收宿主上下文、已验证副本编号、是否经交互核对、只读副本回调及远端队列检查回调，返回授权或取消错误。
// 学习表整体使用一个 SQLite 事务，无需在失败时另开连接回放副本。账本属于宿主，提交失败时保留人工恢复入口。
func (a *PracticeAdapter) ArmRestoreV1(ctx context.Context, key string, reviewed bool, _ func(context.Context) ([]syncer.ChangeRecord, error), check func(context.Context) error) error {
	g := a.restoreRequest(ctx)
	if g == nil || g.digest == "" || g.attempt != "" || key == "" || g.local != (check == nil) || g.local && !reviewed {
		return errors.New("学习恢复缺少本机保护或确认")
	}
	g.checkpoint, g.attempt, g.checkQueue = key, uuid.NewString(), check
	return ctx.Err()
}

// FinishRestoreV1 接收恢复上下文和是否为本机恢复，返回回执核销或出站登记错误。
// 先完成本地意图补登，再按唯一操作编号原子核销。旧回执不能解除后来一次恢复的暂停。
func (a *PracticeAdapter) FinishRestoreV1(ctx context.Context, local bool) error {
	g := a.restoreRequest(ctx)
	if g == nil || g.local != local || g.attempt == "" {
		return errors.New("无法核对学习恢复回执")
	}
	if local {
		if err := a.st.flushPending(); err != nil {
			return err
		}
	}
	res, err := a.st.wb.DB().ExecContext(ctx, "DELETE FROM practice_restore_guard WHERE id=1 AND attempt=? AND checkpoint=?", g.attempt, g.checkpoint)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("学习恢复回执已失效")
	}
	return nil
}

// guardRows 接收当前事务仓储及旧版偏好后备值，返回同一事务看到的全部本机保护记录或读取错误。
// 不能在事务中另取连接读旧设置，单连接宿主可能死锁。记忆需按保护用途读取，不受跨设备开关裁剪。
func guardRows(s *Store, cfg PracticeSettings) ([]syncer.ChangeRecord, error) {
	if _, err := s.readPreferences(&cfg); err != nil {
		return nil, err
	}
	rows, err := NewPracticeAdapter(s).collect(cfg, true)
	if err != nil {
		return nil, err
	}
	memories, err := s.memoryRecords("pre_restore_guard", "")
	if err != nil {
		return nil, err
	}
	return append(rows, memories...), nil
}

// planWrite 接收写事务、偏好、来源记录和面试覆盖标志，返回实际写入集、原始摘要索引与预检错误。
// 在同一快照中核对保护摘要并获取写锁，读写之间若发生其他提交，SQLite 会拒绝提升过期快照，停止覆盖。
func (g *practiceGuard) planWrite(s *Store, cfg PracticeSettings, source []syncer.ChangeRecord, private bool) ([]syncer.ChangeRecord, map[restoreKey]string, error) {
	_, prior, err := restorePending(s)
	if err != nil {
		return nil, nil, err
	}
	if g == nil {
		if prior != "" {
			return nil, nil, errors.New("上次学习恢复尚未完成，请先核对本机副本")
		}
		return source, nil, nil
	}
	if g.attempt == "" || prior != g.prior {
		return nil, nil, errors.New("学习恢复请求已变化，请重新确认")
	}
	rows, err := guardRows(s, cfg)
	if err != nil {
		return nil, nil, err
	}
	manifest, err := describeArchive(rows, true)
	if err != nil || manifest.Digest != g.digest {
		return nil, nil, errors.New("保护后学习数据已有变化，请重新核对")
	}
	_, records, err := restorePlan(source, rows, private, g.local || prior != "")
	if err != nil {
		return nil, nil, err
	}
	original := map[restoreKey]string{}
	if g.local && prior == "" {
		for _, r := range rows {
			original[restoreKey{r.EntityType, r.EntityID}] = r.Hash
		}
	}
	// 与所有学习表同事务。失败回滚时旧标志仍在，成功后只有宿主确认账本或本机登记才解除暂停。
	_, err = s.tx.Exec("INSERT OR REPLACE INTO practice_restore_guard(id,checkpoint,attempt) VALUES(1,?,?)", g.checkpoint, g.attempt)
	return records, original, err
}

// registerLocal 接收写事务及恢复前哈希表，返回本机修改登记错误。只对用户显式选择的本机副本执行，远端恢复不回传。
// 本机恢复保留所有独有键，不推断删除。中断恢复后的旧账本可能不可靠，重登全部现存记录，由同步适配器按实际授权过滤。
func (g *practiceGuard) registerLocal(s *Store, original map[restoreKey]string) error {
	if g == nil || !g.local {
		return nil
	}
	rows, err := guardRows(s, DefaultPracticeSettings())
	if err != nil {
		return err
	}
	for _, r := range rows {
		if original[restoreKey{r.EntityType, r.EntityID}] != r.Hash {
			s.recordSyncChange(r.EntityType, r.EntityID, false)
		}
	}
	return s.intentErr
}
