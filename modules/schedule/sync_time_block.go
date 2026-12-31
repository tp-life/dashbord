// 日程时间块同步以块标识定位。旧端只认识部分确认信息，编辑时需要保留同一批次已知的来源与段数。
package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// retainConfirmation 接收 b（*TimeBlock，胜出记录）与 other（TimeBlock，另一端记录），
// 仅填补同一确认记录缺失的信息，返回是否有字段补入。纯内存比较，不产生错误。
func (b *TimeBlock) retainConfirmation(other TimeBlock) bool {
	// 操作号可生成确定性标识。整批清除后可能重用同一个标识，因此还要核对来源和创建时间。
	// 便携格式的创建时间只精确到秒，来源版本则保留纳秒，二者不能混用精度。
	if b.ID != other.ID || b.ExternalSource == "" || b.ExternalRef == "" ||
		b.ExternalSource != other.ExternalSource || b.ExternalRef != other.ExternalRef ||
		b.CreatedAt.IsZero() || b.CreatedAt.Unix() != other.CreatedAt.Unix() {
		return false
	}
	// 新端若已经给出互相矛盾的版本或数量，沿用胜出记录整组值，防止拼出未经确认的批次。
	if b.ExternalVersion != nil && other.ExternalVersion != nil && !sameTime(b.ExternalVersion, other.ExternalVersion) ||
		b.ExternalBatchSize != 0 && other.ExternalBatchSize != 0 && b.ExternalBatchSize != other.ExternalBatchSize {
		return false
	}
	changed := false
	if b.ExternalVersion == nil && other.ExternalVersion != nil {
		b.ExternalVersion = other.ExternalVersion
		changed = true
	}
	if b.ExternalBatchSize == 0 && other.ExternalBatchSize != 0 {
		b.ExternalBatchSize = other.ExternalBatchSize
		changed = true
	}
	return changed
}

// confirmationReplayBase 接收 base（*wbstore.SyncState，可能为空的账本）、rec（syncer.ChangeRecord，下一条日志）、
// local、incoming（TimeBlock，本机块及输入副本）与 hash（string，本机完整摘要）。
// 返回本次比较的基线或规范化错误。仅调整副本，事务提交前不能改变引擎持有的账本或输入。
func confirmationReplayBase(base *wbstore.SyncState, rec syncer.ChangeRecord, local, incoming TimeBlock, hash string) (*wbstore.SyncState, error) {
	// 同轮读到旧端编辑时，引擎已为待补齐的记录分配了本机时钟。仅考虑直接承接
	// 该编辑的后续日志。其他分支和乱序日志仍需按原始时钟判断是否存在离线竞争。
	if base == nil || !base.LocalDirty || base.Deleted || base.BaseHash == "" || base.BaseHLC == "" ||
		rec.BaseHLC != base.BaseHLC || syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 ||
		hash == "" || base.BaseHash == hash || local.ExternalSource == "" || local.ExternalRef == "" {
		return base, nil
	}
	if rec.Deleted || hash != rec.Hash {
		// 完整补发的摘要与本机相同，可来自其他新端。内容不同或已删除时，只允许
		// 同一旧端连续发布的后续操作。墓碑没有正文，必须从两个时钟核对发布设备。
		parent, parentOK := syncer.ParseHLC(base.BaseHLC)
		next, nextOK := syncer.ParseHLC(rec.HLC)
		if !parentOK || !nextOK || rec.DeviceID == "" || parent.DeviceID != rec.DeviceID || next.DeviceID != rec.DeviceID {
			return base, nil
		}
		// 用输入副本验证新旧两块确属同一确认。实际填补留到胜方确定之后，否则会漏掉补发。
		if !rec.Deleted && !incoming.retainConfirmation(local) {
			return base, nil
		}
	}
	// 逐一核对 v5（无段数）与 v4（同时无版本）的摘要。任一业务字段有本机编辑，
	// 即使另一端碰巧写出相同结果，也不能据此撤销较新的本机时钟。
	p := toTimeBlockPayload(local)
	p.ExternalBatchSize = 0
	previous, err := syncer.CanonicalHash(p)
	if err != nil {
		return nil, err
	}
	if previous != base.BaseHash && p.ExternalVersion != nil {
		p.ExternalVersion = nil
		previous, err = syncer.CanonicalHash(p)
		if err != nil {
			return nil, err
		}
	}
	if previous != base.BaseHash {
		return base, nil
	}
	// 通用冲突判定还会直接比较摘要。前面已证实两者仅差确认字段，按完整摘要比较，
	// 避免把同一旧端的下一次编辑判成本机胜出，或因编辑优先而复活已经明确移除的块。
	clean := *base
	clean.BaseHash, clean.LocalDirty, clean.LocalHLC = hash, false, ""
	return &clean, nil
}

// applyTimeBlock 接收 ctx（context.Context，操作周期）、rec（syncer.ChangeRecord，输入记录）、
// base（*wbstore.SyncState，可空基线）、opts（syncer.ApplyOpts，设备选项）和 chosen（bool，用户已选定冲突结果）。
// 返回合入结果或解码、校验、事务错误。快照恢复走独立的替换路径，不能从本机补入快照当时没有的字段。
func (a *SyncAdapter) applyTimeBlock(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts, chosen bool) (syncer.ApplyResult, error) {
	var incoming TimeBlock
	if !rec.Deleted {
		var p timeBlockPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		incoming = fromTimeBlockPayload(rec.EntityID, p, syncer.RecordTime(rec))
		if err := incoming.validateReference(); err != nil {
			return syncer.ApplyResult{}, err
		}
	}

	// 决定胜方、补全字段及落库共用一个 SQLite 快照。并发编辑造成写入冲突时整笔退回，
	// 不能用事务外读取的旧状态覆盖刚刚完成的释放，也不能在事务中另借连接。
	tx, err := a.st.db().BeginTx(ctx, nil)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	defer tx.Rollback()
	local, err := scanTimeBlock(tx.QueryRowContext(ctx, "SELECT "+timeBlockCols+" FROM schedule_time_blocks WHERE id=?", rec.EntityID))
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return syncer.ApplyResult{}, err
	}

	var localRaw json.RawMessage
	var localHash string
	if exists && !chosen {
		localRaw, localHash = marshalAndHash(toTimeBlockPayload(local))
		base, err = confirmationReplayBase(base, rec, local, incoming, localHash)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	var enriched bool
	var echo bool
	// save 无参数，保存输入版本，返回是否成功及数据库错误。只有实际采纳输入时才计算需要补发的字段。
	save := func() (bool, error) {
		enriched = incoming.retainConfirmation(local)
		if enriched && !chosen {
			// 旧端可能刚收到完整块就按旧格式原样导出。若补齐后等同本机，双方都没有业务修改。
			// 这时再次上传完整块会触发下一轮旧格式写回，也不应让页面上的块版本无端过期。
			hash, err := syncer.CanonicalHash(toTimeBlockPayload(incoming))
			if err != nil {
				return false, err
			}
			if hash == localHash {
				echo = true
				return true, nil
			}
		}
		err := syncUpsertTimeBlockExec(tx, incoming)
		return err == nil, err
	}
	// remove 在当前事务物理移除选中的块，返回数据库错误。删除不继承任何来源字段。
	remove := func() error { return syncDeleteTimeBlockExec(tx, rec.EntityID) }
	if chosen {
		// 冲突中心的明确选择优先于旧的时钟顺序。出站由调用方在提交成功后统一登记一次。
		if rec.Deleted {
			err = remove()
		} else {
			_, err = save()
		}
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{}, tx.Commit()
	}

	result, err := applyLWW(lwwEntitySpec{
		EntityType: "time_block", Rec: rec, Base: base, Opts: opts,
		// 读取原始本机投影，返回存在性、摘要、载荷、标题和错误。先比较原摘要，避免把补全误判成本机修改。
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			return exists, localHash, localRaw, local.Title, nil
		},
		// 无参返回冲突中心显示的远端标题，无错误。
		RemoteLabel: func() string { return incoming.Title },
		ApplyRemote: save, DeleteLocal: remove,
	})
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	if echo {
		// 下一轮引擎比较全量导出与基线摘要。记入完整投影的摘要，保留远端时钟以跳过迟到的旧日志。
		result.NewHash, result.NotifyChange = localHash, false
	} else if enriched {
		// 保留远端摘要作为基线，交给引擎推送一次完整版本。相同摘要再次到达时直接收敛，不登记出站。
		result.NeedsPush = true
	} else if !result.Applied && result.NeedsPush && !rec.Deleted && local.retainConfirmation(incoming) {
		// 旧端升级后可能还有离线编辑。本机胜出也要吸收对端确认信息，保留本机时段、标题与编辑时间。
		if err := syncUpsertTimeBlockExec(tx, local); err != nil {
			return syncer.ApplyResult{}, err
		}
		result.Applied, result.NotifyChange = true, true
	}
	if err := tx.Commit(); err != nil {
		return syncer.ApplyResult{}, err
	}
	return result, nil
}
