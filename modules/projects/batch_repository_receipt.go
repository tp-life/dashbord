// 逐仓操作只在当前进程记住批准与回执。查询结果不能重新派发任务，旧确认、重复点击或丢失响应均不能再次执行。
package projects

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// repoBatchResult 只展示执行状态与本应用的运行标识，不保存命令输出、凭据或工作树路径。
type repoBatchResult struct {
	// 同一项目可以同时拥有多个未认领预览。轮询回执只匹配原票据，不凭项目标识推断操作。
	Ticket  string `json:"ticket"`
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	Message string `json:"message,omitempty"`
	Run     string `json:"run,omitempty"`
}

// repoBatchEntry 保存批准的选项与证据，不保留预检时读取的地址和执行参数。
type repoBatchEntry struct {
	choice  repoBatchChoice
	digest  string
	expires time.Time
	result  repoBatchResult
}

// repoBatchLedger 按随机票据隔离操作，锁仅保护内存状态，不能跨网络、文件或数据库调用持有。
type repoBatchLedger struct {
	mu        sync.Mutex
	access    string // 本机随机值只参与授权核对，绝不序列化。停用和进程重启均不沿用。
	paused    bool
	entries   map[string]repoBatchEntry
	nextSweep time.Time // 批量预览时合并过期清理，读取票据仍逐项检查有效期。
}

var errRepoBatchTicket = errors.New("批准已失效或不属于该项目，请重新核对仓库")
var errBatchRevoked = errors.New("项目命令权限已变化，请恢复后重新预览")

// revokeLocked 无参数、返回值或错误。调用方持有票据锁。撤权只移除待确认项，
// 已认领的任务还要写入实际结果，恢复后才能凭原票据核对。旧快进证明也将因本机随机值改变而失效。
func (l *repoBatchLedger) revokeLocked() {
	if l.access == "" {
		return
	}
	l.access = ""
	for key, entry := range l.entries {
		if entry.result.Outcome == "ready" {
			delete(l.entries, key)
		}
	}
}

// setEnabled 接收 enabled（bool，项目模块是否处于启用状态），无返回值或错误。
// 与签发和认领共用锁，防止停用后再启用让旧预览复活。锁内不访问宿主、数据库或仓库。
func (l *repoBatchLedger) setEnabled(enabled bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.paused = !enabled
	if !enabled {
		l.revokeLocked()
	}
}

// batchAccess 无参数，返回当前本机授权周期字符串，拒绝时返回空串。独立装配未提供宿主查询时仍遵守模块停用。
// 先读宿主以避免锁反转。即使没有模块停用事件，观察到命令权限撤回也要作废全部未使用的批准。
func (m *Module) batchAccess() string {
	allowed := m.hostAllows == nil || m.hostAllows("projects.scripts")
	l := &m.repoBatches
	l.mu.Lock()
	defer l.mu.Unlock()
	if !allowed || l.paused {
		l.revokeLocked()
		return ""
	}
	if l.access == "" {
		l.access = rand.Text()
	}
	return l.access
}

// batchAuthorized 接收 access（string，发起预览时的授权周期），返回是否仍可派发，无错误。
// 空串表示从未授权，拒绝把两次拒绝当成同一个有效周期。
func (m *Module) batchAuthorized(access string) bool {
	return access != "" && m.batchAccess() == access
}

// issue 接收 id（项目标识）、choice（原始选择及授权周期）与 digest（计划摘要），返回一次性随机票据或撤权、容量错误。
// 无人确认的预览十五分钟后失效，已启动项保留到真正结束。清除时不可淘汰仍运行的项目。
func (l *repoBatchLedger) issue(id string, choice repoBatchChoice, digest string) (string, error) {
	now := time.Now()
	key := rand.Text()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.paused || choice.access == "" || choice.access != l.access {
		return "", errBatchRevoked
	}
	if l.entries == nil {
		l.entries = make(map[string]repoBatchEntry)
	}
	if len(l.entries) >= 4096 || !now.Before(l.nextSweep) {
		l.nextSweep = now.Add(time.Minute)
		for token, item := range l.entries {
			if item.result.Outcome != "running" && !now.Before(item.expires) {
				delete(l.entries, token)
			}
		}
	}
	if len(l.entries) >= 4096 {
		return "", errors.New("本机批量预览过多，请稍后再试")
	}
	l.entries[key] = repoBatchEntry{choice: choice, digest: digest, expires: now.Add(15 * time.Minute), result: repoBatchResult{ID: id, Ticket: key, Outcome: "ready"}}
	return key, nil
}

// read 接收 id（项目）、key（票据）和 script（空值只读，否则标识写入口类型）。
// 返回独立快照、是否获得首次执行权与错误。状态检查和首次认领必须在同一临界区，避免并发请求重复写入。
func (l *repoBatchLedger) read(id, key string, script *bool) (repoBatchEntry, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if l.paused || !ok || entry.result.ID != id || script != nil && entry.choice.Action.Script() != *script ||
		entry.result.Outcome != "running" && !time.Now().Before(entry.expires) {
		return repoBatchEntry{}, false, errRepoBatchTicket
	}
	if script == nil || entry.result.Outcome != "ready" {
		return entry, false, nil
	}
	entry.result.Outcome = "running"
	l.entries[key] = entry
	return entry, true, nil
}

// record 接收 key（当前任务）与 result（运行中或终态回执），无返回值。只更新仍由该执行者持有的票据，终态禁止逆转。
func (l *repoBatchLedger) record(key string, result repoBatchResult) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if !ok || entry.result.ID != result.ID || entry.result.Outcome != "running" {
		return
	}
	result.Ticket = key
	entry.result = result
	entry.expires = time.Now().Add(time.Hour)
	l.entries[key] = entry
}

// handleRepoBatchPreview 接收 w（响应）及 r（单个项目与选择），无返回值。单仓无法执行也保留实际分支及可替换的选项。
func (m *Module) handleRepoBatchPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var choice repoBatchChoice
	if !decode(w, r, &choice) {
		return
	}
	if choice.Ticket != "" || choice.Version.IsZero() {
		writeErr(w, 400, errRepoBatchTicket)
		return
	}
	choice.access = m.batchAccess()
	if choice.access == "" {
		writeErr(w, http.StatusForbidden, errBatchRevoked)
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	plan, err := m.inspectRepoBatch(ctx, p, choice)
	// 即使计划不可执行，错误分支也可能携带目录和分支选项。撤权后一律不返回现场信息。
	if !m.batchAuthorized(choice.access) {
		writeErr(w, http.StatusForbidden, errBatchRevoked)
		return
	}
	if err != nil {
		plan.Reason = err.Error()
		writeJSON(w, 200, plan)
		return
	}
	digest, err := plan.fingerprint(p, choice)
	if err == nil {
		plan.Ticket, err = m.repoBatches.issue(p.ID, choice, digest)
	}
	if errors.Is(err, errBatchRevoked) {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, plan)
}

// handleRepoBatchResult 接收 w（响应）和 r（原项目及票据），无返回值。仅查询已登记状态，未知结果返回冲突，不推测成功或失败。
func (m *Module) handleRepoBatchResult(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in repoBatchChoice
	if !decode(w, r, &in) {
		return
	}
	id := chi.URLParam(r, "id")
	access := m.batchAccess()
	if access == "" {
		writeErr(w, http.StatusForbidden, errBatchRevoked)
		return
	}
	if _, err := m.st.GetProject(id); err != nil {
		storeErr(w, err)
		return
	}
	entry, _, err := m.repoBatches.read(id, in.Ticket, nil)
	// 旧回执恢复后可显式查询，但本次查询本身不能跨越停用与恢复。
	if !m.batchAuthorized(access) {
		writeErr(w, http.StatusForbidden, errBatchRevoked)
		return
	}
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, entry.result)
}

// handleRepoBatchApply 接收 w（响应）和 r（已确认的单仓票据），无返回值。项目脚本必须从既有命令运行入口执行。
func (m *Module) handleRepoBatchApply(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	var in repoBatchChoice
	if !ok || !decode(w, r, &in) {
		return
	}
	m.applyRepoBatch(w, r, p, in.Ticket, false)
}

// applyRepoBatch 接收 w、r（HTTP 上下文）、p（项目）、key（批准票据）与 script（是否经命令入口），无返回值。
// 先认领后取锁，获得执行权后复核实际计划。浏览器关闭不取消已发出的写入，后续只能用原票据查询结果。
func (m *Module) applyRepoBatch(w http.ResponseWriter, r *http.Request, p *Project, key string, script bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	if m.batchAccess() == "" {
		writeErr(w, http.StatusForbidden, errBatchRevoked)
		return
	}
	entry, first, err := m.repoBatches.read(p.ID, key, &script)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if !first {
		writeJSON(w, 200, entry.result)
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "批量仓库操作")
	if !ok {
		m.repoBatches.record(key, repoBatchResult{ID: p.ID, Outcome: "skipped", Message: "项目已变化或仓库正在使用"})
		return
	}
	defer release()
	// 等待仓库执行权时失去许可，尚未启动的操作只登记终态，避免继续读取分支、应用和命令清单。
	if !m.batchAuthorized(entry.choice.access) {
		m.repoBatches.record(key, repoBatchResult{ID: p.ID, Outcome: "skipped", Message: errBatchRevoked.Error()})
		writeErr(w, http.StatusForbidden, errBatchRevoked)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	plan, err := m.inspectRepoBatch(ctx, p, entry.choice)
	digest, digestErr := plan.fingerprint(p, entry.choice)
	if err != nil || digestErr != nil || digest != entry.digest || ctx.Err() != nil {
		res := repoBatchResult{ID: p.ID, Ticket: key, Outcome: "skipped", Message: "项目、工作树或操作内容已变化，请重新预览"}
		m.repoBatches.record(key, res)
		writeJSON(w, 200, res)
		return
	}
	res := m.runRepoBatch(context.WithoutCancel(r.Context()), p, entry.choice, plan, key)
	res.Ticket = key
	m.repoBatches.record(key, res)
	m.changed("批量仓库操作已更新")
	writeJSON(w, 200, res)
}
