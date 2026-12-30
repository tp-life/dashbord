// 宿主恢复保护只处理本次选择的模块。业务快照由各注册适配器生成，宿主不读写模块表或解释模块载荷。
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/httpx"
	wb "github.com/tp-life/workbench/syncer"
)

// restoreGuard 固定单次请求的来源和所有者。注册表只在复制适配器时加锁，不持锁调用模块或文件系统。
type restoreGuard struct {
	key    string
	origin store.RestoreOrigin
	// 仅内核兼容路径在首次验密后会写回代次。预览、宿主直管恢复和本机副本均不允许改动来源。
	initEpoch    bool
	sourceEpoch  int
	device       string
	credentials  bool
	targets      []wb.Adapter
	atomicLedger bool
	remoteRows   map[string][]wb.ChangeRecord
	baselines    map[string][][]byte
	local        bool
	choice       string
	selected     []wb.ChangeRecord
	checkpoint   string
	heads        map[string]map[string]int64
	logs         map[string][]wb.ObjectInfo
	outbox       map[string]restoreQueue
}

// matchesSettings 接收 cfg（store.SyncSettings，本机当前配置），返回来源与授权是否仍有效，无错误。
// 本机保护副本只依赖设备与凭据授权，远端局部恢复仍需校验完整的对象存储配置。
func (g *restoreGuard) matchesSettings(cfg store.SyncSettings) bool {
	return store.RestoreOriginFor(cfg, g.local) == g.origin
}

// checkRestoreOrigin 接收 g（*restoreGuard，已固定的恢复范围），返回来源失效错误或空。
// 导出和网络读取可能耗时较长。只在交付前重读一行设置，不持有跨网络请求的数据库事务。
func (e *Engine) checkRestoreOrigin(g *restoreGuard) error {
	cfg, err := e.st.GetSyncSettings()
	if err != nil || !g.matchesSettings(cfg) {
		return errReviewChanged
	}
	return nil
}

// preservesLedger 无参数，返回是否按本机修改登记，无错误。局部恢复即使来自云端也不能重置整个模块的游标。
func (g *restoreGuard) preservesLedger() bool { return g.local || g.choice != "" }

// localGuard 是本机密文内部的版本化结构，包含选中的空模块，不能由同步上传器列举。
type localGuard struct {
	Version int                          `json:"version"`
	Created time.Time                    `json:"created_at"`
	Device  string                       `json:"device_id"`
	Modules map[string][]wb.ChangeRecord `json:"modules"`
}

// restoreContext 接收 ctx（请求上下文）、key（来源对象）与 modules（逐个选择的模块标识）。
// 返回仅本次生效的恢复权限和保护范围，重复选择、缺失模块或本机设置不可读时失败。
func (e *Engine) restoreContext(ctx context.Context, key string, modules []string) (context.Context, error) {
	ctx, err := e.newGuardContext(ctx, key, modules, false)
	if err != nil {
		return nil, err
	}
	g := ctx.Value(restoreIntent{}).(*restoreGuard)
	// 旗舰通过版本化对象后端在内核恢复互斥区内保护现场。直接注入的后端没有读取钩子，须提前完成同一检查。
	if _, ok := e.BackendOverride.(*datasetBackend); ok {
		// 此标志只由本次内核恢复顺序消费一次，不跨请求共享。已绑定代次的设备仍须严格核对。
		g.initEpoch = true
	} else {
		if err = e.saveGuard(ctx, g, nil); err != nil {
			return nil, err
		}
	}
	return ctx, nil
}

// newGuardContext 接收 ctx（上下文）、key（已分类来源）、modules（所选模块）与 local（bool，本机副本），返回仅包含授权的上下文或校验错误。
// 预览和本机恢复只调用此纯准备步骤，避免未配置对象后端时提前写入保护副本。
func (e *Engine) newGuardContext(ctx context.Context, key string, modules []string, local bool) (context.Context, error) {
	if len(modules) == 0 || key == "" {
		return nil, errors.New("请指定恢复来源和模块")
	}
	cfg, err := e.st.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	g := &restoreGuard{key: key, local: local, device: cfg.DeviceID, credentials: cfg.SyncCredentials, origin: store.RestoreOriginFor(cfg, local)}
	// 先检查确认时的存储位置和对象名，再请求原件。即使新桶恰好有同名、同内容的备份，也不能沿用旧授权。
	if ticket, ok := ctx.Value(reviewKey{}).(reviewTicket); ok && (ticket.origin != g.origin || ticket.key != key) {
		return nil, errReviewChanged
	}
	seen := map[string]bool{}
	e.mu.RLock()
	for _, id := range modules {
		ad := e.registered[id]
		if ad == nil || seen[id] {
			e.mu.RUnlock()
			return nil, errors.New("恢复模块未注册或重复选择")
		}
		seen[id] = true
		g.targets = append(g.targets, ad)
	}
	e.mu.RUnlock()
	// 备份携带的凭据标记仅表示源文件内容。支持此协议的所有者仍须按本机请求授权过滤。
	for _, ad := range g.targets {
		if policy, ok := ad.(interface {
			WithRestorePolicyV1(context.Context, bool) context.Context
		}); ok {
			ctx = policy.WithRestorePolicyV1(ctx, g.credentials)
		}
	}
	ctx = context.WithValue(ctx, restoreIntent{}, g)
	return ctx, nil
}

// collectGuard 接收 ctx、g（恢复选择）和 preview（仅读取需要比较的模块），返回原始保护记录或导出错误。
// 保护副本包含本机已有凭据，仅交给本机加密存储。远端恢复权限独立于此处导出选项。
func (e *Engine) collectGuard(ctx context.Context, g *restoreGuard, preview bool) (localGuard, error) {
	cfg, err := e.st.GetSyncSettings()
	if err != nil || !g.matchesSettings(cfg) {
		return localGuard{}, errReviewChanged
	}
	opts := wb.ExportOpts{DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName, IncludeCredentials: true}
	g.outbox = map[string]restoreQueue{}
	snap := localGuard{1, time.Now().UTC(), cfg.DeviceID, map[string][]wb.ChangeRecord{}}
	for _, ad := range g.targets {
		if !g.preservesLedger() && !g.atomicLedger && e.duringRestore(ad.Module()) {
			return localGuard{}, errors.New("所选模块正在恢复")
		}
		if err = ctx.Err(); err != nil {
			return localGuard{}, err
		}
		// 模块独立准备自足归档。每次从原上下文开始，避免其他模块的冻结内容改变导出策略。
		// 混合恢复的每个目标都要核对队列，含只能展示记录数的模块。预览和正式提交必须覆盖同一集合。
		q, err := e.st.RestoreQueueFor(ctx, ad.Module())
		if err != nil {
			return localGuard{}, errors.New("无法核对恢复前的待同步修改")
		}
		g.outbox[ad.Module()] = q
		if _, ok := ad.(restoreReviewer); preview && !ok {
			continue
		}
		local := ctx
		if p, ok := ad.(archivePreparer); ok {
			local, err = e.prepareArchive(ctx, p, opts, "pre_restore_guard")
			if err != nil {
				return localGuard{}, fmt.Errorf("模块 %s 无法准备本机安全副本，恢复已停止", ad.Module())
			}
			if c, ok := ad.(interface{ ArchiveMissingCount(context.Context) int }); ok && c.ArchiveMissingCount(local) != 0 {
				return localGuard{}, fmt.Errorf("模块 %s 的本机安全副本存在缺项，恢复已停止", ad.Module())
			}
		}
		rows, err := ad.ExportAll(local, opts)
		if err != nil {
			return localGuard{}, fmt.Errorf("模块 %s 的本机安全副本导出失败，恢复已停止", ad.Module())
		}
		snap.Modules[ad.Module()] = rows
	}
	return snap, nil
}

// saveGuard 接收 ctx、g（恢复范围）和 source（实际下载的密文），返回复核或写盘错误。
// 只比较将要保护的那一份本机数据。失败不发布副本，调用者也不能继续移交来源。
func (e *Engine) saveGuard(ctx context.Context, g *restoreGuard, source []byte) error {
	snap, err := e.collectGuard(ctx, g, false)
	if err != nil {
		return err
	}
	ticket, reviewed := ctx.Value(reviewKey{}).(reviewTicket)
	if reviewed {
		_, digest, err := e.compareRestore(ctx, g, source, snap)
		if err != nil || digest == "" || digest != ticket.digest || !ticket.until.After(time.Now()) {
			return errReviewChanged
		}
	}
	// 内部兼容调用没有交互预览，同样必须先认证来源。带确认的请求直接使用比较时解封的记录。
	if g.atomicLedger {
		if g.remoteRows == nil {
			g.remoteRows, _, err = e.decodeSource(ctx, g, source)
			if err != nil {
				return err
			}
		}
		for _, ad := range g.targets {
			if _, ok := g.remoteRows[ad.Module()]; !ok {
				return errors.New("备份缺少所选模块，恢复已停止")
			}
		}
	}
	// 带确认的请求已在本次差异复核时冻结日志。这里只补齐无交互调用，禁止在确认后再次取更大的游标。
	if !reviewed {
		if err := e.prepareRestoreLogs(ctx, g); err != nil {
			return err
		}
	}
	if err := e.checkRestoreOrigin(g); err != nil {
		return err
	}
	// 绑定的正是即将写盘的本机版本。所有者须在自己的事务首次写入前复核，不允许在持锁时跨模块查库。
	// 同一次恢复请求内同步完成，此后绑定结果只读。保护文件未成功时来源不会交给内核。
	for _, ad := range g.targets {
		if binder, ok := ad.(interface {
			BindRestoreGuardV1(context.Context, []wb.ChangeRecord) error
		}); ok {
			if err = binder.BindRestoreGuardV1(ctx, snap.Modules[ad.Module()]); err != nil {
				return fmt.Errorf("模块 %s 未能确认本机保护范围，恢复已停止", ad.Module())
			}
		}
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return errors.New("安全副本编码失败，恢复已停止")
	}
	name, err := e.st.SaveRestoreGuard(e.guardDir, raw)
	if err != nil {
		return errors.New("本机安全副本写入或校验失败，请检查数据目录、剩余空间和本机密钥")
	}
	g.checkpoint = guardIdentity(name)
	for _, ad := range g.targets {
		if p, ok := ad.(recoveryParticipant); ok {
			// read 接收补偿上下文，只返回当前模块刚写入的本机副本。不能选择文件、设备或访问其他模块。
			// 仅在后续所有者失败时重新认证磁盘文件，避免长时间在内存保存含凭据的第二份原件。
			id := ad.Module()
			read := func(op context.Context) ([]wb.ChangeRecord, error) {
				if op.Err() != nil || op.Value(restoreIntent{}) != g {
					return nil, errRestoreSource
				}
				data, err := e.st.LoadRestoreGuard(e.guardDir, g.checkpoint)
				if err != nil {
					return nil, errRestoreSource
				}
				original, err := parseGuard(data, g.device)
				rows, ok := original.Modules[id]
				if err != nil || !ok || op.Err() != nil {
					return nil, errRestoreSource
				}
				return rows, nil
			}
			// 远端恢复必须在宿主重设账本前核对队列。本机恢复无需重设账本，旧内部调用仍兼容历史载荷。
			var beforeReset func(context.Context) error
			if !g.preservesLedger() {
				// 接收 op（恢复上下文），返回取消或出站变化错误。只读检查，不能在此删除用户编辑。
				beforeReset = func(op context.Context) error {
					if op.Err() != nil || op.Value(restoreIntent{}) != g {
						return errRecoveryPaused
					}
					q, err := e.st.RestoreQueueFor(op, id)
					if err != nil || q != g.outbox[id] {
						return errRecoveryPaused
					}
					return nil
				}
			}
			if err := p.ArmRestoreV1(ctx, g.checkpoint, reviewed, read, beforeReset); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// handleGuardedRestore 接收 w（响应）、r（恢复请求）及 full（是否整机按模块恢复），无返回值。
// 沿用内核请求大小、超时与返回结构，统一转交宿主入口，禁止 HTTP 路由跳过本机保护。
func (e *Engine) handleGuardedRestore(w http.ResponseWriter, r *http.Request, full bool) {
	w.Header().Set("Cache-Control", "no-store")
	var in restoreInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil || in.Choice != "" || strings.TrimSpace(in.Key) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定有效的恢复来源和模块"))
		return
	}
	limit := 2 * time.Minute
	if full {
		limit = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	ids, err := in.selection(full)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	// 已选择带差异核对的所有者时，旧页面不能绕过确认。令牌只消费一次，失败后也必须重新预览。
	if e.requiresReview(ids) || in.Token != "" {
		if in.Token == "" {
			httpx.WriteErr(w, http.StatusPreconditionRequired, errors.New("恢复前请先核对差异"))
			return
		}
		ticket, ok := e.takeReview(in.Token)
		if !ok {
			httpx.WriteErr(w, http.StatusConflict, errReviewChanged)
			return
		}
		ctx = context.WithValue(ctx, reviewKey{}, ticket)
	}
	if full {
		results, err := e.RestoreDeviceBackup(ctx, in.Key, in.Modules)
		if writeRemoteFailure(w, err) {
			return
		}
		if errors.Is(err, errReviewChanged) {
			httpx.WriteErr(w, http.StatusConflict, errReviewChanged)
			return
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "results": results})
		return
	}
	result, err := e.RestoreModuleSnapshot(ctx, in.Module, in.Key)
	if writeRemoteFailure(w, err) {
		return
	}
	if errors.Is(err, errReviewChanged) {
		httpx.WriteErr(w, http.StatusConflict, errReviewChanged)
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	writeRestoreResult(w, result)
}
