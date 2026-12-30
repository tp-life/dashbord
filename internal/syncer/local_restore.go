// 本机副本恢复使用宿主主密钥和模块自己的恢复能力，不要求云端在线，也不能伪造远端日志位置。
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"
	wb "github.com/tp-life/workbench/syncer"
)

// recoveryParticipant 由能保存中断状态并核对恢复结果的模块实现。宿主仅识别随机副本编号，不解释业务内容。
type recoveryParticipant interface {
	wb.Adapter
	restoreReviewer
	PendingRestoreV1(context.Context) (string, string, error)
	ArmRestoreV1(context.Context, string, bool, func(context.Context) ([]wb.ChangeRecord, error), func(context.Context) error) error
	FinishRestoreV1(context.Context, bool) error
}

// localEntry 只展示能由所有者恢复的分区。损坏的文件没有模块信息，不能被当成空副本。
type localEntry struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created_at"`
	Module  string    `json:"module"`
	Title   string    `json:"title"`
	Count   int       `json:"count"`
	Pending bool      `json:"pending"`
}

// participant 接收 id（模块标识），返回已装配的恢复能力或 nil。只在访问注册表时持锁。
func (e *Engine) participant(id string) recoveryParticipant {
	e.mu.RLock()
	defer e.mu.RUnlock()
	p, _ := e.registered[id].(recoveryParticipant)
	return p
}

// parseGuard 接收 raw（已解密的副本）和 device（本机设备标识）。返回认证后的版本化信封或格式、设备错误。
// 不能从另一设备的主密钥副本推断本机的恢复授权，空集合和缺失模块也必须分开处理。
func parseGuard(raw []byte, device string) (localGuard, error) {
	var snap localGuard
	if json.Unmarshal(raw, &snap) != nil || snap.Version != 1 || snap.Created.IsZero() || device == "" || snap.Device != device || len(snap.Modules) == 0 {
		return localGuard{}, errRestoreSource
	}
	return snap, nil
}

// handleLocalGuards 接收 w（响应）与 r（请求），无返回值。首次只取是否有文件及暂停状态，用户展开后才按页解密。
// 页游标为上页最后一个文件的随机编号。新生成的副本不会使后续页面错位，损坏或其他设备的副本不允许恢复。
func (e *Engine) handleLocalGuards(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg, err := e.st.GetSyncSettings()
	if err != nil {
		httpx.WriteErr(w, 400, errRestoreSource)
		return
	}
	files, err := e.st.ListRestoreGuards(e.guardDir)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	e.mu.RLock()
	owners := map[string]recoveryParticipant{}
	for id, ad := range e.registered {
		if p, ok := ad.(recoveryParticipant); ok {
			owners[id] = p
		}
	}
	e.mu.RUnlock()
	pending := map[string]string{}
	for id, p := range owners {
		key, _, err := p.PendingRestoreV1(r.Context())
		if err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		if key != "" {
			pending[id] = key
		}
	}
	out := struct {
		Available bool         `json:"available"`
		Paused    bool         `json:"paused"`
		Entries   []localEntry `json:"entries"`
		Next      string       `json:"next,omitempty"`
		Invalid   int          `json:"invalid"`
	}{Available: len(files) > 0 && len(owners) > 0, Paused: len(pending) > 0, Entries: []localEntry{}}
	if r.URL.Query().Get("list") != "1" {
		httpx.WriteJSON(w, 200, out)
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" {
		found := false
		for i, f := range files {
			if f.ID == after {
				files = files[i+1:]
				found = true
				break
			}
		}
		if !found {
			httpx.WriteErr(w, 409, errors.New("副本列表已变化，请刷新"))
			return
		}
	}
	// 按文件数限制每页工作量。一次只解封一份，避免常驻多个整机副本。
	if len(files) > 8 {
		files = files[:8]
		out.Next = files[len(files)-1].ID
	}
	for _, file := range files {
		if r.Context().Err() != nil {
			return
		}
		raw, err := e.st.LoadRestoreGuard(e.guardDir, file.ID)
		if err != nil {
			out.Invalid++
			continue
		}
		snap, err := parseGuard(raw, cfg.DeviceID)
		if err != nil {
			out.Invalid++
			continue
		}
		for id, rows := range snap.Modules {
			if owners[id] == nil {
				continue
			}
			out.Entries = append(out.Entries, localEntry{file.ID, snap.Created, id, e.ModuleMeta(id).Title, len(rows), pending[id] == file.ID})
		}
	}
	httpx.WriteJSON(w, 200, out)
}

// duringRestore 接收 id（模块标识），返回该模块是否正由宿主恢复，无错误。
// 内核自身的定时同步和变更防抖也会经过对象后端，必须在拉取日志之前查询此标记。
func (e *Engine) duringRestore(id string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.recovering[id]
}

// beginRestore 接收 ctx（请求上下文）与 ids（已核对的目标模块），返回释放占位的函数或忙碌错误。
// 先占位再读内核状态。已有同步导致本次退出，稍后启动的同步在模块列表读取时被拦截，不持锁执行任何网络操作。
func (e *Engine) beginRestore(ctx context.Context, ids []string) (func(), error) {
	busy := errors.New("同步或恢复正在进行，请稍后重新核对")
	e.mu.Lock()
	if len(e.recovering) != 0 {
		e.mu.Unlock()
		return nil, busy
	}
	e.recovering = make(map[string]bool, len(ids))
	for _, id := range ids {
		e.recovering[id] = true
	}
	e.mu.Unlock()
	// release 无参数和返回值，仅由成功取得占位的调用方执行一次，不触碰持久暂停状态。
	release := func() { e.mu.Lock(); e.recovering = nil; e.mu.Unlock() }
	status, err := e.Status(ctx, false)
	if err != nil || status.Running {
		release()
		return nil, busy
	}
	return release, nil
}

// restoreSelector 由所有者解释可选范围和依赖。宿主只转发有限的展示字段，不能按业务类型自行拼装子记录。
type restoreSelector interface {
	recoveryParticipant
	RestoreOptionsV1(context.Context, []wb.ChangeRecord, string, int, int) ([]byte, error)
	SelectRestoreV1(context.Context, []wb.ChangeRecord, []wb.ChangeRecord, string) ([]wb.ChangeRecord, []string, error)
}

// recordAction 由路由决定读写模式。请求体不能将只读预览升级为正式提交。
type recordAction int

const (
	localPreview recordAction = iota
	localApply
	selectionOptions
	selectionPreview
	selectionApply
)

// recordInput 的 Local 仅表示来源在本机。云端的单条、单项目选择同样通过本机变更登记。
type recordInput struct {
	restoreInput
	Local  bool   `json:"local"`
	Query  string `json:"query"`
	Offset int    `json:"offset"`
}

// recordRestore 接收 action（固定的路由操作），返回处理器，无初始化错误。
func (e *Engine) recordRestore(action recordAction) http.HandlerFunc {
	// 接收 w（响应）和 r（来源请求），无返回值。解析错误在写文件和取得互斥之前返回。
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in recordInput
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil {
			httpx.WriteErr(w, 400, errRestoreSource)
			return
		}
		if action == localPreview || action == localApply {
			if in.Choice != "" {
				httpx.WriteErr(w, 400, errRestoreSource)
				return
			}
			in.Local = true
		} else if action != selectionOptions && (in.Choice == "" || len(in.Choice) > 256) {
			httpx.WriteErr(w, 400, errRestoreSource)
			return
		}
		// 整机备份只有单独勾选一个模块才能改为局部恢复，不能静默丢弃其他勾选范围。
		if in.Local {
			if !validPeerID(in.Module) || len(in.Modules) != 0 || !validPeerID(in.Key) {
				httpx.WriteErr(w, 400, errRestoreSource)
				return
			}
		} else {
			ids, err := in.selection(in.Module == "")
			if err != nil || len(ids) != 1 {
				httpx.WriteErr(w, 400, errRestoreSource)
				return
			}
			in.Module = ids[0]
		}
		e.handleRecordRestore(w, r, action, in)
	}
}

// handleRecordRestore 接收 w（响应）、r（请求）、action（路由操作）与 in（已校验的来源和范围），无返回值。
// 正式提交前占用模块、重新解封来源并生成新保护副本。绝不调用内核的整模块恢复入口。
func (e *Engine) handleRecordRestore(w http.ResponseWriter, r *http.Request, action recordAction, in recordInput) {
	p := e.participant(in.Module)
	selector, canSelect := p.(restoreSelector)
	if p == nil || (!canSelect && action != localPreview && action != localApply) {
		httpx.WriteErr(w, 400, errors.New("所选模块不支持该恢复方式"))
		return
	}
	apply := action == localApply || action == selectionApply
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if apply {
		if in.Token == "" {
			httpx.WriteErr(w, 428, errors.New("请先核对恢复差异"))
			return
		}
		ticket, ok := e.takeReview(in.Token)
		if !ok {
			httpx.WriteErr(w, 409, errReviewChanged)
			return
		}
		ctx = context.WithValue(ctx, reviewKey{}, ticket)
		release, err := e.beginRestore(ctx, []string{in.Module})
		if err != nil {
			httpx.WriteErr(w, 409, err)
			return
		}
		defer release()
	}
	// 本机编号只在专用目录中解析。远端读取走原件选择逻辑，不能把精简的实时快照当成完整来源。
	key := in.Key
	if in.Local {
		key = "local/" + key
	}
	ctx, err := e.newGuardContext(ctx, key, []string{in.Module}, in.Local)
	if err != nil {
		writeReviewError(w, err, err)
		return
	}
	g := ctx.Value(restoreIntent{}).(*restoreGuard)
	g.choice = in.Choice
	// 本机恢复保留来源以外的记录。让所有者在预览和正式写入时都能辨认该用途，避免按远端整份覆盖展示差异。
	if in.Local {
		if owner, ok := p.(interface {
			WithLocalRestoreV1(context.Context) context.Context
		}); ok {
			ctx = owner.WithLocalRestoreV1(ctx)
		}
	}
	var raw []byte
	if in.Local {
		raw, err = e.st.LoadRestoreGuard(e.guardDir, in.Key)
	} else if be, ok := e.BackendOverride.(*datasetBackend); ok {
		raw, err = be.readObject(ctx, key, true)
	} else {
		err = errRestoreSource
	}
	if err != nil {
		writeReviewError(w, err, errRestoreSource)
		return
	}
	if action == selectionOptions {
		e.writeRestoreOptions(ctx, w, selector, in, g, raw)
		return
	}
	if !apply {
		e.writePreview(w, ctx, g, raw)
		return
	}
	if err = e.saveGuard(ctx, g, raw); err != nil {
		writeReviewError(w, err, err)
		return
	}
	// 局部记录只来自 saveGuard 中与令牌一致的实际选择。缺失选择绝不能回退到全模块写入。
	rows := g.selected
	if action == localApply {
		snap, err := parseGuard(raw, g.device)
		full, exists := snap.Modules[in.Module]
		if err != nil || !exists {
			httpx.WriteErr(w, 409, errReviewChanged)
			return
		}
		rows = full
	} else if len(rows) == 0 {
		httpx.WriteErr(w, 409, errReviewChanged)
		return
	}
	// 此处是用户发起的本机恢复。保留已有云端游标与共同基线，变更由所有者核验后按原身份登记。
	res, _, err := e.applyRestoreTarget(ctx, g, p, rows, wb.ApplyOpts{LocalDeviceID: g.device, IncludeCredentials: g.credentials})
	if err != nil {
		httpx.WriteErr(w, 409, err)
		return
	}
	writeRestoreResult(w, res)
}

// writeRestoreResult 接收 w（HTTP 响应）和 res（内核恢复结果），写入成功回执，无返回值。
// 快照页面使用小写 restored，已有调用方仍能读取原始字段。编码和连接错误沿用宿主响应处理方式。
func writeRestoreResult(w http.ResponseWriter, res wb.RestoreResult) {
	httpx.WriteJSON(w, http.StatusOK, struct {
		wb.RestoreResult
		Count int `json:"restored"`
	}{res, res.Restored})
}

// writeRestoreOptions 接收 ctx、w（请求上下文和响应）、p（所有者）、in（查询）、g（请求范围）及 raw（来源）。
// 无返回值。只解密读取来源，不写副本、确认或同步状态。显式白名单避免转发模块内部字段。
func (e *Engine) writeRestoreOptions(ctx context.Context, w http.ResponseWriter, p restoreSelector, in recordInput, g *restoreGuard, raw []byte) {
	const size = 30
	if in.Offset < 0 || len(in.Query) > 512 || in.Choice != "" {
		httpx.WriteErr(w, 400, errRestoreSource)
		return
	}
	source, _, err := e.decodeSource(ctx, g, raw)
	rows, exists := source[in.Module]
	if err != nil || !exists {
		writeReviewError(w, err, errRestoreSource)
		return
	}
	data, err := p.RestoreOptionsV1(ctx, rows, in.Query, in.Offset, size)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	var out struct {
		Items []struct {
			Ref    string `json:"ref"`
			Label  string `json:"label"`
			Parent string `json:"parent,omitempty"`
		} `json:"items"`
		More bool `json:"more"`
	}
	if json.Unmarshal(data, &out) != nil || len(out.Items) > size {
		httpx.WriteErr(w, 400, errRestoreSource)
		return
	}
	if err := e.checkRestoreOrigin(g); err != nil {
		httpx.WriteErr(w, http.StatusConflict, err)
		return
	}
	httpx.WriteJSON(w, 200, out)
}

// guardIdentity 接收 name（安全副本存储层返回的文件名），返回随机编号，无错误。仅用于已成功发布的本机文件。
func guardIdentity(name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(name, "pre-restore-"), ".enc")
}
