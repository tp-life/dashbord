// 交付任务先核对本机受理回执，再启动后台执行。请求正文只用于计算摘要，不在磁盘存储可重放的命令。
package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/hostkit/model"
)

// ErrReceiptUnavailable 表示受理结果无法确认。调用方只能查询原确认标识，不能自动换号重发。
var ErrReceiptUnavailable = errors.New("无法核对本机交付回执，请先检查任务和发布历史，勿重复提交")

// inputDigest 对接收者 DeployTaskRequest 的原始字段生成规范摘要，无额外参数。返回十六进制摘要或时间序列化错误。
// 请求号用于区分两次独立的用户确认。保留批量目标顺序，改变滚动顺序、覆盖范围或回滚版本都要重新确认。
func (req DeployTaskRequest) inputDigest() (string, error) {
	// 确认号是短期能力，重复读取原回执不要求该能力仍有效，也不能把它的值写入持久回执。
	req.Confirmation = ""
	req.AcknowledgeWarnings = false
	req.AuthorizeOnce = false
	raw, err := json.Marshal(req)
	if err != nil {
		return "", errors.New("无法读取发布确认参数")
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}

// StartAuthorized 接收 ctx（受理上下文）、req（DeployTaskRequest，用户确认的原始输入）和 authorized（delivery.TargetVersions，授权时的目标版本）。
// 返回新任务、同一请求的已有状态或权限版本、标识、存储错误。后台执行只能由成功占用标识的一方发起。
func (m *DeployManager) StartAuthorized(ctx context.Context, req DeployTaskRequest, authorized delivery.TargetVersions) (*DeployTaskSnapshot, error) {
	// 在受理锁内由获胜者消费。参数、权限、取证或排队检查提前失败也要撤销许可，避免恢复旧条件后重放。
	// 迟到的同号请求仍可优先读取原回执，不能因撤销许可启动第二次任务。
	defer m.DiscardReview(req.Confirmation)
	batch := req.Kind == "batch" || len(req.DeploymentIDs) > 0
	if err := delivery.ValidateIntent(req.Kind, req.Mode, req.Action, req.Strategy, batch); err != nil {
		return nil, err
	}
	if batch && req.DeploymentID != "" {
		return nil, delivery.ErrTargetChanged
	}
	if req.RequestID == "" {
		return nil, delivery.ErrReviewRequired
	}
	if id, err := uuid.Parse(req.RequestID); err != nil || id == uuid.Nil || id.String() != req.RequestID {
		return nil, errors.New("无效的发布确认标识")
	}
	// 在补入服务端最新版本之前计算输入摘要。否则已成功发版导致的版本变化会阻止查询原结果。
	digest, err := req.inputDigest()
	if err != nil {
		return nil, err
	}
	req.digest = digest
	// 与首次插入后的内存装配使用同一把短锁。同进程重复请求应拿到可订阅的现场，而非误报进程中断。
	m.admission.Lock()
	prior, err := m.replay(req)
	m.admission.Unlock()
	if prior != nil || err != nil {
		return prior, err
	}
	ids := req.DeploymentIDs
	if !batch {
		ids = []string{req.DeploymentID}
	}
	if err = req.ExpectedVersions.Validate(ids); err != nil {
		return nil, err
	}
	if authorized != nil {
		if err = authorized.Validate(ids); err != nil {
			return nil, err
		}
		for _, id := range ids {
			if err = req.ExpectedVersions.Check(id, authorized[id]); err != nil {
				return nil, err
			}
		}
		req.ExpectedVersions = authorized
	}
	// 原任务重放已在上方只读返回。首次执行必须重新核对，外部传入的版本清单不能代替明确确认。
	permit, err := m.confirmReview(ctx, req)
	if err != nil {
		return nil, err
	}
	if permit.session != nil {
		if permit.plan.CheckScheduled(time.Now()) != nil {
			return nil, delivery.ErrAutomationUnavailable
		}
		req.scheduled = &permit
	}
	req.approved, req.reviewedSource, req.ciSnapshot = permit.targets, permit.source, permit.ciSnapshot
	if batch {
		return m.startBatch(req)
	}
	return m.startSingle(req)
}

// replay 接收 req（DeployTaskRequest，含已计算的摘要），返回同一输入对应的原任务或查询、输入冲突错误。
// 没有回执时返回空指针，后续仍必须原子占用。重放不附带日志，防止确认请求意外获取历史输出。
func (m *DeployManager) replay(req DeployTaskRequest) (*DeployTaskSnapshot, error) {
	receipt, err := m.store.DeliveryReceipt(req.RequestID)
	if err != nil {
		return nil, ErrReceiptUnavailable
	}
	if receipt == nil {
		return nil, nil
	}
	if err = receipt.Match(req.digest); err != nil {
		return nil, err
	}
	snap := m.liveSnapshot(receipt.ID, false)
	if snap == nil {
		snap, err = receiptSnapshot(*receipt)
		if err != nil {
			return nil, err
		}
	}
	snap.Replayed = true
	return snap, nil
}

// admit 接收 req（DeployTaskRequest，已核实的输入）和 t（*deployTask，尚未运行的候选）。
// 返回空指针表示允许首次执行，其他情况返回已有任务或存储错误。短锁只保护登记到内存可见的窗口，不跨网络执行。
func (m *DeployManager) admit(req DeployTaskRequest, t *deployTask) (*DeployTaskSnapshot, error) {
	m.admission.Lock()
	defer m.admission.Unlock()
	// 包括仍在队列中的滚动批次。冲突不创建回执，交还控制权后由调用方撤销未用的确认。
	if m.recovering[t.deploymentID] {
		return nil, deployer.ErrDeploymentBusy
	}
	for _, id := range t.deploymentIDs {
		if m.recovering[id] {
			return nil, deployer.ErrDeploymentBusy
		}
	}
	// 待执行的定时任务与其他发布不可同时接管相同实例。停用若已撤销会话，慢确认也不能重新登记。
	if t.conditional && (req.scheduled == nil || m.session == nil || m.session != req.scheduled.session || m.session.ctx.Err() != nil) {
		return nil, delivery.ErrAutomationUnavailable
	}
	if m.conflictsWithSchedule(t) {
		return nil, deployer.ErrDeploymentBusy
	}
	// 与内存登记同锁消费一次。并发重送若已被前一请求占用，只允许读取同一任务。
	if req.approved != nil {
		permit, ok := m.reviews[req.Confirmation]
		delete(m.reviews, req.Confirmation)
		if !ok || permit.input != req.digest || !time.Now().Before(permit.expires) {
			if prior, err := m.replay(req); prior != nil || err != nil {
				return prior, err
			}
			return nil, delivery.ErrReviewRequired
		}
	}
	won, err := m.store.ClaimDelivery(delivery.Receipt{
		ID: t.id, Digest: req.digest, Kind: t.kind, Action: t.action, StartedAt: t.startedAt, Slots: req.slots,
	})
	if err != nil {
		return nil, ErrReceiptUnavailable
	}
	if !won {
		prior, err := m.replay(req)
		if prior == nil && err == nil {
			return nil, ErrReceiptUnavailable
		}
		return prior, err
	}
	t.receipts = m.store
	t.digest = req.digest
	t.bus = m.Events
	m.mu.Lock()
	m.tasks[t.id] = t
	m.pruneLocked()
	m.mu.Unlock()
	return nil, nil
}

// liveSnapshot 接收 id（string，任务标识）和 includeLogs（bool，是否返回运行日志），返回内存任务副本或空指针，无错误。
// 先释放管理器读锁再取任务锁，避免日志广播阻塞其他任务查询。
func (m *DeployManager) liveSnapshot(id string, includeLogs bool) *DeployTaskSnapshot {
	m.mu.RLock()
	t := m.tasks[id]
	m.mu.RUnlock()
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	snap := t.snapshotLocked(includeLogs)
	return &snap
}

// receiptSnapshot 接收 receipt（delivery.Receipt，已持久化回执），返回无日志、无目标配置的只读状态，批次证据矛盾时返回核对错误。
// 进程重启、任务清理或另一进程执行中时，只有终态回执能证明结果，不能重建执行器或恢复执行权限。
func receiptSnapshot(receipt delivery.Receipt) (*DeployTaskSnapshot, error) {
	progress, err := receipt.BatchProgress()
	if err != nil {
		return nil, ErrReceiptUnavailable
	}
	status, summary := receipt.Outcome()
	return &DeployTaskSnapshot{ID: receipt.ID, Kind: receipt.Kind, Action: receipt.Action, Status: status,
		Title: "本机交付回执", Summary: summary, StartedAt: receipt.StartedAt, FinishedAt: receipt.FinishedAt, ReceiptOnly: true, BatchProgress: progress}, nil
}

// archivedSnapshot 接收 id（string，任务标识），返回只读回执、未找到或存储错误，查询不会启动任务。
func (m *DeployManager) archivedSnapshot(id string) (*DeployTaskSnapshot, error) {
	r, err := m.store.DeliveryReceipt(id)
	if err != nil {
		return nil, ErrReceiptUnavailable
	}
	if r == nil {
		return nil, model.ErrNotFound
	}
	return receiptSnapshot(*r)
}

// Receipt 接收 id（string，原任务号），返回本机最小回执、未找到或存储错误。
// 只在同一管理器仍持有运行现场时提示执行中，不对外暴露实例标识、日志、路径、参数摘要或原始错误信息。
func (m *DeployManager) Receipt(id string) (*DeployTaskSnapshot, error) {
	snap, err := m.archivedSnapshot(id)
	if err != nil {
		return nil, err
	}
	// 先写终态再广播时存在短暂交接窗口，已保存的结束时间优先于尚未刷新的运行快照。
	if snap.Status == "unverified" && snap.FinishedAt == nil {
		if live := m.liveSnapshot(id, false); live != nil && live.Status == "running" {
			snap.Status = "running"
			snap.Summary = "本机正在执行，请稍后再核对"
		}
	}
	return snap, nil
}
