// 宿主协调需要持久回执的远端恢复。模块只负责自己的记录，宿主只处理保护文件、恢复顺序和同步账本。
package syncer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/httpx"
	wb "github.com/tp-life/workbench/syncer"
)

// restoreRemote 接收 ctx（恢复请求）与 in（时间点或整机选择），返回各模块处理结果及首个失败。
// 旧内核在适配器成功后分步清理账本且忽略写入错误。有持久回执的恢复必须由宿主直接交付同一份来源，
// 每个模块的账本只提交一次。其他模块按已登记的优先级恢复，相同优先级保留用户顺序。
func (e *Engine) restoreRemote(ctx context.Context, in restoreInput) (map[string]wb.RestoreResult, error) {
	ids, err := in.selection(in.Module == "")
	if err != nil {
		return nil, err
	}
	release, err := e.beginRestore(ctx, ids)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, err = e.newGuardContext(ctx, in.Key, ids)
	if err != nil {
		return nil, err
	}
	g := ctx.Value(restoreIntent{}).(*restoreGuard)
	g.atomicLedger = true
	// 直接读取原件，避免经 Get 重复触发保护。兼容后端没有独立原件通道，只读取同名加密对象。
	var raw []byte
	if be, ok := e.BackendOverride.(*datasetBackend); ok {
		raw, err = be.readObject(ctx, in.Key, true)
	} else if e.BackendOverride != nil {
		raw, err = e.BackendOverride.Get(ctx, in.Key)
	} else {
		err = errRestoreSource
	}
	if err != nil {
		return nil, errRestoreSource
	}
	if err := e.saveGuard(ctx, g, raw); err != nil {
		return nil, err
	}
	cfg, err := e.st.GetSyncSettings()
	if err != nil || cfg.DeviceID != g.device || cfg.SyncCredentials != g.credentials {
		return nil, errReviewChanged
	}
	// 恢复仅用本次时钟供适配器比较版本，不替换内核正在使用的时钟或出站钩子。
	clock := wb.NewClock(g.device)
	if latest := e.st.MaxKnownSyncHLC(); latest != "" {
		clock.Observe(latest)
	}
	opts := wb.ApplyOpts{LocalDeviceID: g.device, LocalDeviceName: cfg.DeviceName, IncludeCredentials: g.credentials, ApplyMode: "preview", Clock: clock}
	priority := make(map[string]int, len(ids))
	for _, id := range ids {
		priority[id] = e.ModuleMeta(id).Priority
	}
	// 比较两个适配器的序号 i、j，返回是否应先处理前者。预览和摘要使用原始顺序，仅在正式交付前排序。
	sort.SliceStable(g.targets, func(i, j int) bool {
		return priority[g.targets[i].Module()] < priority[g.targets[j].Module()]
	})
	results := make(map[string]wb.RestoreResult, len(ids))
	for i, ad := range g.targets {
		id := ad.Module()
		res, stage, err := e.applyRestoreTarget(ctx, g, ad, g.remoteRows[id], opts)
		if err != nil {
			if stage == restoreBeforeWrite && i == 0 {
				return results, err
			}
			if stage == restoreLedgerWrite {
				res.Warnings = append(res.Warnings, "内容已写入，同步进度未确认，请重新核对恢复来源")
				results[id] = res
			}
			return results, e.remoteFailure(g, results, i, stage, err)
		}
		results[id] = res
	}
	return results, nil
}

// restoreWriteOwner 由模块决定哪些业务写入口与恢复冲突。宿主只管理本次交付的开始和结束，不接触业务表。
type restoreWriteOwner interface {
	BeginRestoreWriteV1(context.Context) (func(), error)
}

// applyRestoreTarget 接收 ctx（请求）、g（保护范围）、ad（单个所有者）、rows（选中来源）和 opts（本机授权）。
// 返回恢复结果、中断阶段和错误。远端、离线与局部恢复共用同一执行顺序，防止漏掉某一路径的写入保护。
func (e *Engine) applyRestoreTarget(ctx context.Context, g *restoreGuard, ad wb.Adapter, rows []wb.ChangeRecord, opts wb.ApplyOpts) (wb.RestoreResult, restoreStage, error) {
	id := ad.Module()
	participant, _ := ad.(recoveryParticipant)
	if g.preservesLedger() && participant == nil {
		return wb.RestoreResult{}, restoreBeforeWrite, errRestoreSource
	}
	if owner, ok := ad.(restoreWriteOwner); ok {
		release, err := owner.BeginRestoreWriteV1(ctx)
		if err != nil || release == nil {
			return wb.RestoreResult{}, restoreBeforeWrite, errors.New("模块尚有写入或恢复未就绪，请稍后重新核对")
		}
		// 所有者不持有数据库事务。仅在本模块的账本及回执处理完成后释放，不跨越下一模块。
		defer release()
	}
	// 前一模块可能耗时较长，甚至更改本机偏好。交付正文前再次检查授权和队列。
	if err := e.checkRestoreTarget(ctx, g, id); err != nil {
		return wb.RestoreResult{}, restoreBeforeWrite, err
	}
	res, err := ad.RestoreSnapshot(ctx, rows, opts)
	stage := restoreModuleWrite
	if err == nil {
		stage = restoreLedgerWrite
		if g.preservesLedger() {
			// 本机和局部恢复由同一适配器登记实际变更，绝不能把未选择的旧出站清掉。
			err = participant.FinishRestoreV1(ctx, true)
		} else {
			err = e.commitRemoteLedger(ctx, g, id)
		}
	}
	// 所有者可能在外部分区失败前已经提交部分内容。中断也应刷新页面，用户才能核对真实状态。
	e.notify(wb.Notice{Kind: wb.NoticeModuleChanged, Module: id})
	if err != nil {
		e.notify(wb.Notice{Kind: wb.NoticeStatus, Severity: "error", Summary: "恢复未完成，请在同步设置中核对"})
	}
	return res, stage, err
}

// checkRestoreTarget 接收 ctx（恢复请求）、g（保护范围）和 id（下一模块），返回取消或确认失效错误。
// 这里只做只读预检，不在业务回调期间持有宿主事务。检查之后的并发编辑仍须由所有者和账本事务自行复核。
func (e *Engine) checkRestoreTarget(ctx context.Context, g *restoreGuard, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := e.st.GetSyncSettings()
	if err != nil || cfg.DeviceID != g.device || cfg.SyncCredentials != g.credentials {
		return errReviewChanged
	}
	before, ok := g.outbox[id]
	current, err := e.st.RestoreQueueFor(ctx, id)
	if !ok || err != nil || current != before {
		return errReviewChanged
	}
	return ctx.Err()
}

// 只有所有者已确认回滚，才能提示用户从本机副本恢复并重新同步。
var errLedgerReverted = errors.New("模块内容已写入，同步账本已回滚，已暂停同步。请重新核对远端来源或恢复本机安全副本")

// commitRemoteLedger 接收 ctx（已保护的请求）、g（本次确认范围）和 id（已完成业务写入的模块）。
// 返回账本写入或所有者回执错误。缺失预检、保护副本或设备序号时拒绝清理，不能根据空值猜测已成功。
func (e *Engine) commitRemoteLedger(ctx context.Context, g *restoreGuard, id string) error {
	before, ok := g.outbox[id]
	heads := g.heads[id]
	_, self := heads[g.device]
	if !ok || !self || g.checkpoint == "" || !g.atomicLedger || g.preservesLedger() || ctx.Value(restoreIntent{}) != g {
		return errRecoveryPaused
	}
	if err := e.st.ReplaceRestoreLedger(ctx, id, g.key, heads, before); err != nil {
		// 只转交数据库明确确认的回滚。旧版本所有者、断连、提交结果不确定或回执失败一律保持暂停。
		// 不能把 SQL 错误中的路径、触发器内容或用户数据返回给页面。
		if p := e.participant(id); p != nil {
			if ack, ok := p.(interface{ RestoreLedgerRolledBackV1(context.Context) error }); ok &&
				errors.Is(err, store.ErrRestoreLedgerRolledBack) && ack.RestoreLedgerRolledBackV1(ctx) == nil {
				return errLedgerReverted
			}
			return errRecoveryPaused
		}
		return errors.New("模块内容已写入，同步账本提交失败，请重新核对")
	}
	return e.finishRemote(ctx, id)
}

// restoreStage 区分从未交付、已交给业务所有者和业务已完成三个阶段，防止用户误判重试范围。
type restoreStage string

const (
	restoreBeforeWrite restoreStage = "before_write"
	restoreModuleWrite restoreStage = "module"
	restoreLedgerWrite restoreStage = "ledger"
)

// remoteRestoreFailure 只将模块标识及脱敏进度返回页面。原始所有者错误供内部调用定位，不能序列化其中的路径或正文。
type remoteRestoreFailure struct {
	Message   string       `json:"error"`
	Code      string       `json:"code"`
	Stage     restoreStage `json:"stage"`
	Completed []string     `json:"completed"`
	Warnings  []string     `json:"with_warnings"`
	Failed    string       `json:"failed"`
	Remaining []string     `json:"remaining"`
	cause     error
}

// Error 无参数，返回含底层诊断的内部错误字符串，无其他副作用。HTTP 入口只输出脱敏结构。
func (f *remoteRestoreFailure) Error() string {
	if f.Stage == restoreBeforeWrite {
		return fmt.Sprintf("恢复在模块写入前中断：%v", f.cause)
	}
	return fmt.Sprintf("恢复模块 %s 失败：%v", f.Failed, f.cause)
}

// Unwrap 无参数，返回原始错误，供内部调用方判定取消、暂停或所有者故障。
func (f *remoteRestoreFailure) Unwrap() error { return f.cause }

// remoteFailure 按 g（实际顺序）、results（已返回结果）、index（中断位置）、stage（中断阶段）
// 和 cause（失败原因）生成进度报告，无持久化操作。后续模块未执行，之前带警告的结果需单独列出。
func (e *Engine) remoteFailure(g *restoreGuard, results map[string]wb.RestoreResult, index int, stage restoreStage, cause error) error {
	f := &remoteRestoreFailure{Code: "restore_incomplete", Stage: stage, cause: cause, Completed: []string{}, Warnings: []string{}, Remaining: []string{}}
	// title 接收模块标识 id（string），返回本机注册名称或原标识，无错误。协议数组使用稳定标识，避免同名模块混淆。
	title := func(id string) string {
		if name := e.ModuleMeta(id).Title; name != "" {
			return name
		}
		return id
	}
	for i, ad := range g.targets {
		id := ad.Module()
		switch {
		case i > index || (i == index && stage == restoreBeforeWrite):
			f.Remaining = append(f.Remaining, id)
		case i == index:
			f.Failed = id
		case len(results[id].Warnings) > 0:
			f.Warnings = append(f.Warnings, id)
		default:
			f.Completed = append(f.Completed, id)
		}
	}
	switch stage {
	case restoreBeforeWrite:
		f.Message = "恢复中断，请重新核对未执行模块的内容和授权。"
	case restoreModuleWrite:
		f.Message = title(f.Failed) + "恢复未完成，请核对当前内容及本机安全副本。"
	case restoreLedgerWrite:
		// 只使用已知的账本结论。未知故障、底层数据库信息与模块内部错误不得原样返回。
		message := "模块内容已写入，同步进度未确认，请重新核对"
		switch {
		case errors.Is(cause, errLedgerReverted):
			message = errLedgerReverted.Error()
		case errors.Is(cause, errRecoveryPaused):
			message = errRecoveryPaused.Error()
		}
		f.Message = title(f.Failed) + "恢复未完成。" + message + "。"
	}
	// appendGroup 接收提示 label（string）及模块 ids（[]string），为非空分组追加本机名称，无返回值或错误。
	appendGroup := func(label string, ids []string) {
		if len(ids) == 0 {
			return
		}
		names := make([]string, len(ids))
		for i, id := range ids {
			names[i] = title(id)
		}
		f.Message += label + " " + strings.Join(names, "、") + "。"
	}
	appendGroup("已完成", f.Completed)
	appendGroup("已写入但有警告", f.Warnings)
	appendGroup("尚未执行", f.Remaining)
	return f
}

// writeRemoteFailure 接收 w（HTTP 响应）和 err（远端恢复错误），返回是否已输出分模块报告。
// 只写导出字段，保留接口原有的 error 字符串。旧接口及预检错误由调用方继续处理。
func writeRemoteFailure(w http.ResponseWriter, err error) bool {
	var f *remoteRestoreFailure
	if !errors.As(err, &f) {
		return false
	}
	httpx.WriteJSON(w, http.StatusBadRequest, f)
	return true
}
