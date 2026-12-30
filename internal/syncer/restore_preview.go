// 宿主只识别恢复信封和版本化的摘要协议。模块自行解释载荷、关联与凭据，不向浏览器返回原始记录或比较摘要。
package syncer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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

// restoreReviewer 为需要用户复核差异的所有者提供来源与保护记录。返回值必须是脱敏的计数和提示。
type restoreReviewer interface {
	PreviewRestoreV1(context.Context, []wb.ChangeRecord, []wb.ChangeRecord, bool) ([]byte, error)
}

// restoreInput 复用已有恢复请求。一次只能选择单模块时间点或整机备份的模块集合。
type restoreInput struct {
	Key     string   `json:"key"`
	Module  string   `json:"module"`
	Modules []string `json:"modules"`
	Token   string   `json:"preview_token"`
	Choice  string   `json:"choice"`
}

// restoreStamp 对应内核写入的协调世界时文件名，精确到秒，完整时间与来源身份在解密后再次核对。
const restoreStamp = "20060102T150405Z"

// selection 以 full（bool，整机恢复标记）检查来源种类和请求范围，返回选中模块或路径错误。
// 对象服务可能规范化路径。发出任何读取之前限制段数、设备标识、时间格式，拒绝跨目录或混用两种恢复请求。
func (in restoreInput) selection(full bool) ([]string, error) {
	parts := strings.SplitN(in.Key, "/", 5)
	var ids []string
	var filename string
	switch {
	case full && in.Module == "" && len(in.Modules) > 0 && len(parts) == 3 && parts[0] == "backups" && validPeerID(parts[1]):
		ids, filename = in.Modules, parts[2]
	case !full && validPeerID(in.Module) && len(in.Modules) == 0 && len(parts) == 4 && parts[0] == "sync" && parts[1] == in.Module && parts[2] == "snapshots":
		ids, filename = []string{in.Module}, parts[3]
	default:
		return nil, errors.New("恢复来源与选中范围不匹配")
	}
	stamp, suffix, ok := strings.Cut(filename, "_")
	device, encrypted := strings.CutSuffix(suffix, ".enc")
	if _, err := time.Parse(restoreStamp, stamp); err != nil || !ok || !encrypted || !validPeerID(device) ||
		(full && device != "full") || (!full && len(device) > 8) {
		return nil, errRestoreSource
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validPeerID(id) || seen[id] {
			return nil, errors.New("恢复模块标识无效或重复选择")
		}
		seen[id] = true
	}
	return ids, nil
}

// reviewRow 约束模块允许返回的字段。额外业务数据即使误入协议，也不会直接转发给页面。
type reviewRow struct {
	Label   string `json:"label"`
	Add     int    `json:"add"`
	Replace int    `json:"replace"`
	Same    int    `json:"same"`
	Keep    int    `json:"keep"`
	Skip    int    `json:"skip"`
}

// reviewDetail 是模块声明的恢复差异，不包含标识、文本正文、路径或凭据值。
type reviewDetail struct {
	Rows                []reviewRow `json:"rows"`
	Blockers            []string    `json:"blockers"`
	Notices             []string    `json:"notices"`
	IncomingCredentials int         `json:"incoming_credentials"`
	ApplyCredentials    int         `json:"apply_credentials"`
}

// moduleReview 在混合恢复时明确区分完整差异与仅有来源计数的模块，缺项不能按空集合恢复。
type moduleReview struct {
	ID      string        `json:"id"`
	Title   string        `json:"title"`
	Records int           `json:"records"`
	Missing bool          `json:"missing"`
	Detail  *reviewDetail `json:"detail,omitempty"`
}

// restoreReview 只在所有选中项可继续时签发一次性确认标识。时间采用备份内部的原始时刻。
type restoreReview struct {
	Required   bool           `json:"required"`
	Selectable bool           `json:"selectable,omitempty"`
	Created    time.Time      `json:"created_at"`
	Modules    []moduleReview `json:"modules"`
	Token      string         `json:"preview_token,omitempty"`
}

// reviewTicket 只在内存中短暂保留一次确认所对应的摘要。重启、过期、再次提交都要求重新预览。
type reviewTicket struct {
	key    string
	origin store.RestoreOrigin
	digest string
	until  time.Time
}

// reviewKey 只用于在 HTTP 恢复请求与对象后端之间传递一次性确认。后台同步不具有这个上下文。
type reviewKey struct{}

var errReviewChanged = errors.New("预览已失效，存储位置、备份、远端日志、本机数据或授权可能已变化，请重新核对")
var errRestoreSource = errors.New("备份来源、版本或内容校验失败，请重新选择可用的备份")

// writeReviewError 接收 w（http.ResponseWriter）、err（原始错误）及 public（允许返回给用户的错误），无返回值。
// 来源冲突统一要求重新预览。其余读取失败只返回调用方筛选过的提示，不暴露对象地址、凭据或本机路径。
func writeReviewError(w http.ResponseWriter, err, public error) {
	if errors.Is(err, errReviewChanged) {
		httpx.WriteErr(w, http.StatusConflict, errReviewChanged)
		return
	}
	httpx.WriteErr(w, http.StatusBadRequest, public)
}

// requiresReview 接收 ids（所选模块），返回是否存在要求预览的注册适配器。无异常，检查时不进入模块。
func (e *Engine) requiresReview(ids []string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, id := range ids {
		if _, ok := e.registered[id].(restoreReviewer); ok {
			return true
		}
	}
	return false
}

// issueReview 为 digest（比较摘要）与 g（*restoreGuard，已验证的来源）返回随机单次标识，无持久化副作用。
// 五分钟后必须重新核对。只保留最近至多三十二份确认，避免连续取消使内存无限增长。
func (e *Engine) issueReview(digest string, g *restoreGuard) string {
	id := rand.Text()
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.reviews == nil {
		e.reviews = map[string]reviewTicket{}
	}
	var oldest string
	for k, v := range e.reviews {
		if !v.until.After(now) {
			delete(e.reviews, k)
			continue
		}
		if oldest == "" || v.until.Before(e.reviews[oldest].until) {
			oldest = k
		}
	}
	if len(e.reviews) >= 32 {
		delete(e.reviews, oldest)
	}
	e.reviews[id] = reviewTicket{key: g.key, origin: g.origin, digest: digest, until: now.Add(5 * time.Minute)}
	return id
}

// takeReview 接收 token（客户端单次标识），返回原确认及是否可用。取出和失效在同一锁内完成，重复请求不能并发使用。
func (e *Engine) takeReview(token string) (reviewTicket, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.reviews[token]
	delete(e.reviews, token)
	return t, ok && t.until.After(time.Now())
}

// decodeSource 按 g（请求范围）解封 raw（完整密文），ctx 控制元数据访问。返回所选来源记录、创建时刻或安全错误。
// 校验来源设备和对象名，避免把其他模块、同名旧格式或跨桶的对象解释成恢复输入。此处不创建远端密钥。
func (e *Engine) decodeSource(ctx context.Context, g *restoreGuard, raw []byte) (map[string][]wb.ChangeRecord, time.Time, error) {
	var zero time.Time
	cfg, err := e.st.GetSyncSettings()
	if err != nil || !g.matchesSettings(cfg) {
		return nil, zero, errReviewChanged
	}
	if g.local {
		snap, err := parseGuard(raw, g.device)
		return snap.Modules, snap.Created, err
	}
	be := e.BackendOverride
	if be == nil {
		return nil, zero, errRestoreSource
	}
	metaRaw, err := be.Get(ctx, "meta.json")
	if errors.Is(err, errReviewChanged) {
		return nil, zero, errReviewChanged
	}
	var meta wb.MetaFile
	if err != nil || json.Unmarshal(metaRaw, &meta) != nil {
		return nil, zero, errRestoreSource
	}
	key, err := wb.VerifyMeta(meta, cfg.Passphrase)
	if err != nil {
		return nil, zero, errRestoreSource
	}
	// 预览设备的本机代次可能尚未初始化。另将已验密的远端代次绑定到确认摘要，
	// 防止在首次恢复时把远端轮换误判为内核正常回填。
	g.sourceEpoch = meta.KeyEpoch
	plain, err := wb.Open(key, g.key, raw)
	if err != nil {
		return nil, zero, errRestoreSource
	}
	// 新设备可能在首次同步前直接恢复旧备份。复用同一数据集密钥只读认证本轮最新基线，
	// 预览与最终确认各自重新查询。本机离线副本仍只核对本机已有保护，不要求联网。
	g.baselines = make(map[string][][]byte)
	for _, ad := range g.targets {
		if _, ok := ad.(datasetBaselineOwner); !ok {
			continue
		}
		id := ad.Module()
		prefix := baselineRoot + id + "/"
		objects, err := be.List(ctx, prefix)
		if err != nil {
			return nil, zero, errRestoreSource
		}
		_, proofs, err := readBaselines(ctx, be, key, prefix, objects, nil)
		if err != nil {
			return nil, zero, errRestoreSource
		}
		g.baselines[id] = proofs
	}
	if strings.HasPrefix(g.key, "backups/") {
		var b wb.DeviceBackup
		if json.Unmarshal(plain, &b) != nil || b.Version != wb.ProtocolVersion || !validPeerID(b.DeviceID) || b.CreatedAt.IsZero() ||
			g.key != "backups/"+b.DeviceID+"/"+b.CreatedAt.UTC().Format(restoreStamp)+"_full.enc" {
			return nil, zero, errRestoreSource
		}
		hash, err := wb.CanonicalHash(b.Modules)
		if err != nil || hash != b.ContentHash {
			return nil, zero, errRestoreSource
		}
		return b.Modules, b.CreatedAt, nil
	}
	var s wb.ModuleSnapshot
	if json.Unmarshal(plain, &s) != nil || s.Version != wb.ProtocolVersion || s.CreatedAt.IsZero() || !validPeerID(s.DeviceID) ||
		len(g.targets) != 1 || s.Module != g.targets[0].Module() {
		return nil, zero, errRestoreSource
	}
	short := s.DeviceID[:min(8, len(s.DeviceID))]
	if g.key != fmt.Sprintf("sync/%s/snapshots/%s_%s.enc", s.Module, s.CreatedAt.UTC().Format(restoreStamp), short) {
		return nil, zero, errRestoreSource
	}
	return map[string][]wb.ChangeRecord{s.Module: s.Entities}, s.CreatedAt, nil
}

// compareRestore 接收 ctx、g（请求）、raw（来源密文）及 local（保护范围）。返回差异、可提交摘要或解析错误。
// 摘要同时绑定来源、设备、授权、所选模块、提示和详细比较过的本机实体。即使数量相同，内容变化也要求重新确认。
func (e *Engine) compareRestore(ctx context.Context, g *restoreGuard, raw []byte, local localGuard) (restoreReview, string, error) {
	out := restoreReview{Required: true}
	source, created, err := e.decodeSource(ctx, g, raw)
	if err != nil {
		return out, "", err
	}
	if g.atomicLedger {
		// 正式恢复只重用本次已认证的来源。确认摘要不匹配时 saveGuard 会拒绝交付这些记录。
		g.remoteRows = source
	}
	out.Created = created
	versions := map[string]map[string]string{}
	checkpoints := map[string]string{}
	blocked := false
	for _, ad := range g.targets {
		id := ad.Module()
		rows, exists := source[id]
		// 只有单模块请求可以改为局部恢复。正式提交会用此时重算的记录，不能用预览缓存或由浏览器提供载荷。
		var notices []string
		if picker, ok := ad.(restoreSelector); ok && len(g.targets) == 1 && exists {
			out.Selectable = g.choice == ""
			if g.choice != "" {
				rows, notices, err = picker.SelectRestoreV1(ctx, rows, local.Modules[id], g.choice)
				if err != nil {
					return out, "", err
				}
				if len(rows) == 0 {
					return out, "", errRestoreSource
				}
				g.selected = rows
			}
		} else if g.choice != "" {
			return out, "", errRestoreSource
		}
		entry := moduleReview{ID: id, Title: e.ModuleMeta(id).Title, Records: len(rows), Missing: !exists}
		if !exists {
			blocked = true
		} else if owner, ok := ad.(restoreReviewer); ok {
			data, err := owner.PreviewRestoreV1(ctx, rows, local.Modules[id], g.credentials)
			if err != nil {
				return out, "", err
			}
			var detail reviewDetail
			if json.Unmarshal(data, &detail) != nil {
				return out, "", errRestoreSource
			}
			// 按本次实际选中的内容核对。不同项目中已清理的历史任务不能阻止恢复无关记录。
			if verifier, ok := ad.(datasetBaselineOwner); ok && len(g.baselines[id]) > 0 {
				if err := verifier.CheckRestoreBaselinesV1(ctx, rows, g.baselines[id]); err != nil {
					detail.Blockers = append(detail.Blockers, "来源与当前设备删除基线冲突，无法恢复已清理的记录。")
				}
			}
			detail.Notices = append(notices, detail.Notices...)
			total := 0
			for _, r := range detail.Rows {
				if r.Label == "" || min(r.Add, r.Replace, r.Same, r.Keep, r.Skip) < 0 {
					return out, "", errRestoreSource
				}
				total += r.Add + r.Replace + r.Same + r.Skip
			}
			if total != len(rows) {
				return out, "", errRestoreSource
			}
			if len(detail.Blockers) > 0 {
				blocked = true
			}
			// 恢复失败后即使补偿已使内容相同，重试仍可能涉及不同的待登记记录。以最新尝试编号作废旧确认。
			if p, ok := ad.(recoveryParticipant); ok {
				_, current, err := p.PendingRestoreV1(ctx)
				if err != nil {
					return out, "", errRecoveryPaused
				}
				checkpoints[id] = current
				if current != "" {
					detail.Notices = append(detail.Notices, "上次恢复中断。仅本机存在的记录（含上次新增项）会保留。")
					if g.local && g.choice == "" {
						detail.Notices = append(detail.Notices, "从本机副本恢复后，上次涉及的现存记录也会参与后续同步。")
					}
				}
			}
			entry.Detail = &detail
			versions[id] = map[string]string{}
			for _, r := range local.Modules[id] {
				versions[id][r.EntityType+"/"+r.EntityID] = r.Hash
			}
		}
		out.Modules = append(out.Modules, entry)
	}
	if blocked {
		return out, "", nil
	}
	// 全量恢复会把当前日志位置写入账本。确认必须绑定本次看到的清单，否则预览后到达的变更
	// 可能在未拉取时就被标记为已读。每次请求重新列举，提交只复用本次复核的清单。
	if err := e.prepareRestoreLogs(ctx, g); err != nil {
		// 日志冲突只阻止重置游标。保留单模块的选择入口，用户仍可另行预览不替换账本的局部恢复。
		if out.Selectable && len(out.Modules) == 1 && out.Modules[0].Detail != nil && errors.Is(err, errLogCollision) {
			detail := out.Modules[0].Detail
			detail.Blockers = append(detail.Blockers, errLogCollision.Error())
			return out, "", nil
		}
		return out, "", err
	}
	// 绑定逐条对象信息及设备位置，移除旧日志又加入同序号的不同文件也会使预览失效。
	digest, err := wb.CanonicalHash([]any{g.key, g.local, g.choice, sha256.Sum256(raw), g.sourceEpoch, g.device, g.credentials, versions, checkpoints, g.outbox, g.heads, g.logs, out})
	return out, digest, err
}

// handleRestorePreview 按 w（响应）和 r（恢复请求）返回只读差异，无返回值。网络、解密、缺失能力或超时均不签发确认。
// 只有选中要求详细核对的适配器才读取来源。预览不落盘，提交时在内核恢复互斥区用实际保护记录重算。
func (e *Engine) handleRestorePreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in restoreInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in) != nil || in.Choice != "" {
		httpx.WriteErr(w, 400, errRestoreSource)
		return
	}
	ids, err := in.selection(in.Module == "")
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	if !e.requiresReview(ids) {
		httpx.WriteJSON(w, 200, restoreReview{})
		return
	}
	be, ok := e.BackendOverride.(*datasetBackend)
	if !ok {
		httpx.WriteErr(w, 400, errRestoreSource)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	ctx, err = e.newGuardContext(ctx, in.Key, ids, false)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	g := ctx.Value(restoreIntent{}).(*restoreGuard)
	raw, err := be.readObject(ctx, in.Key, true)
	if err != nil {
		writeReviewError(w, err, errRestoreSource)
		return
	}
	e.writePreview(w, ctx, g, raw)
}

// writePreview 以 w（响应）、ctx（操作上下文）、g（授权范围）及 raw（来源字节）生成脱敏差异，无返回值。
// 读取、校验或版本比较失败时不签发标识。两种来源共用完全相同的阻塞规则和令牌期限。
func (e *Engine) writePreview(w http.ResponseWriter, ctx context.Context, g *restoreGuard, raw []byte) {
	local, err := e.collectGuard(ctx, g, true)
	if err != nil {
		writeReviewError(w, err, err)
		return
	}
	report, digest, err := e.compareRestore(ctx, g, raw, local)
	if err != nil {
		writeReviewError(w, err, err)
		return
	}
	if err := e.checkRestoreOrigin(g); err != nil {
		httpx.WriteErr(w, http.StatusConflict, err)
		return
	}
	if digest != "" {
		report.Token = e.issueReview(digest, g)
	}
	httpx.WriteJSON(w, 200, report)
}
