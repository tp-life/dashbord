// 恢复提交回执只核对宿主同步账本。模块内部提交与暂停解除由对应所有者负责，宿主不读写业务表。
package syncer

import (
	"context"
	"errors"
	"strings"

	"dashbord/internal/store"
	wb "github.com/tp-life/workbench/syncer"
)

var errRecoveryPaused = errors.New("恢复尚未核实，相关模块已暂停同步，请在同步设置中重新核对来源或本机安全副本")

// restoreQueue 是宿主账本的只读边界，在本次请求中随预览摘要和提交复核使用。
type restoreQueue = store.RestoreQueue

// prepareRestoreLogs 接收 ctx（恢复请求）与 g（保护范围），返回远端清单、格式或取消错误。
// 需要替换账本时一次性冻结各模块的设备序号。后到的日志留给下一轮拉取，离线与局部恢复不访问清单。
func (e *Engine) prepareRestoreLogs(ctx context.Context, g *restoreGuard) error {
	if g.preservesLedger() {
		return nil
	}
	// 混合恢复只要包含一个持久恢复参与者，就会整体走宿主提交路径。预览没有独占写权限，
	// 仍须和提交核对完全相同的模块清单，避免未提供详细差异的分区被跳过。
	required := g.atomicLedger
	for _, ad := range g.targets {
		if _, ok := ad.(recoveryParticipant); ok {
			required = true
			break
		}
	}
	if !required {
		return nil
	}
	g.heads = make(map[string]map[string]int64)
	g.logs = make(map[string][]wb.ObjectInfo)
	for _, ad := range g.targets {
		if e.BackendOverride == nil {
			return errRestoreSource
		}
		id := ad.Module()
		prefix := "sync/" + id + "/logs/"
		rows, err := e.BackendOverride.List(ctx, prefix)
		if errors.Is(err, errReviewChanged) {
			return errReviewChanged
		}
		if errors.Is(err, errLogCollision) {
			return errLogCollision
		}
		if errors.Is(err, errLogFormat) {
			return errLogFormat
		}
		if err == nil {
			sortDatasetObjects(rows)
			g.rememberHeads(prefix, rows)
		}
		if err != nil || g.heads[id] == nil || ctx.Err() != nil {
			return errors.New("无法完整读取恢复所需的设备日志，已停止恢复")
		}
		// 旧目录仍有低序号日志时，新版高序号可能已压缩。保留已确认设备在账本中的进度下限，
		// 尤其不能让本机重新发送其他设备已读过的序号。这里只读一份快照，替换时在同一写事务中复核。
		cursors, err := e.st.ListSyncCursors(id)
		if err != nil {
			return errors.New("无法确认本机同步进度，已停止恢复")
		}
		for _, cursor := range cursors {
			if seq, tracked := g.heads[id][cursor.RemoteDeviceID]; tracked {
				if cursor.LastSeq < 0 {
					return errLogFormat
				}
				g.heads[id][cursor.RemoteDeviceID] = max(seq, cursor.LastSeq)
			}
		}
		g.logs[prefix] = rows
	}
	return nil
}

// rememberHeads 接收 prefix（逻辑日志目录）与 objects（内核收到的对象清单），无返回值。
// 只在当前串行恢复请求保存各设备的最大序号。未能列举和成功列举空目录必须区分，格式异常时不出具回执。
func (g *restoreGuard) rememberHeads(prefix string, objects []wb.ObjectInfo) {
	for _, ad := range g.targets {
		id := ad.Module()
		if prefix != "sync/"+id+"/logs/" {
			continue
		}
		heads := map[string]int64{g.device: 0}
		// 直接注入的后端不会经过版本化清单校验。重复的游标位置不能用 max 掩盖，否则恢复后会跳过其中一批。
		seen := map[logPosition]bool{}
		for _, obj := range objects {
			if !strings.HasSuffix(obj.Key, ".enc") {
				continue
			}
			pos, isLog, err := parseLogPosition(obj.Key)
			if err != nil || !isLog || pos.module != id || seen[pos] {
				delete(g.heads, id)
				return
			}
			seen[pos] = true
			heads[pos.device] = max(heads[pos.device], pos.seq)
		}
		g.heads[id] = heads
	}
}

// finishRemote 接收 ctx（恢复请求）和 id（完成的模块），返回回执或账本错误。
// 解除模块暂停前再次核对已提交的游标和基线。旧基线仍在、远端清单缺失或任一读取失败时保持暂停。
// 允许恢复提交后刚产生的本机编辑保留在待同步队列，不能删除这些新修改。
func (e *Engine) finishRemote(ctx context.Context, id string) error {
	p := e.participant(id)
	if p == nil {
		return nil
	}
	g, _ := ctx.Value(restoreIntent{}).(*restoreGuard)
	if g == nil || g.checkpoint == "" {
		return errRecoveryPaused
	}
	heads := g.heads[id]
	if heads == nil {
		return errRecoveryPaused
	}
	cursors, err := e.st.ListSyncCursors(id)
	if err != nil || len(cursors) == 0 || len(cursors) != len(heads) {
		return errRecoveryPaused
	}
	self := false
	for _, cursor := range cursors {
		seq, ok := heads[cursor.RemoteDeviceID]
		if cursor.LastSnapshot != g.key || !ok || seq != cursor.LastSeq {
			return errRecoveryPaused
		}
		self = self || cursor.RemoteDeviceID == g.device
	}
	states, err := e.st.ListSyncStates(id)
	if err != nil || !self {
		return errRecoveryPaused
	}
	for _, state := range states {
		if !state.LocalDirty || state.BaseHash != "" || state.BaseHLC != "" {
			return errRecoveryPaused
		}
	}
	// 即使游标和基线正确，仍要禁止旧队列中的墓碑在下一轮同步被重新发送。
	before, ok := g.outbox[id]
	queue, err := e.st.ListSyncOutbox(id)
	if !ok || err != nil || (len(queue) > 0 && queue[0].ID <= before.Last) {
		return errRecoveryPaused
	}
	if err := p.FinishRestoreV1(ctx, false); err != nil {
		return errRecoveryPaused
	}
	return nil
}
