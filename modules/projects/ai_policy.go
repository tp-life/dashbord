// 项目外发限制随项目同步。运行中的请求只留在本机，撤权不必等待模型或数据库事务结束。
package projects

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/ai"

	"dashbord/modules/projects/domain/disclosure"
)

// aiPolicySnapshot 只包含授权规则和乐观并发版本，不读取项目脚本或凭据。
type aiPolicySnapshot struct {
	Policy  string    `json:"policy"`
	Updated time.Time `json:"updated_at"`
}

// aiPolicy 接收 ctx（请求上下文）、id（项目标识），返回规则快照或读取错误。单条只读查询无需加锁，回收项目不可见。
func (s *Store) aiPolicy(ctx context.Context, id string) (aiPolicySnapshot, error) {
	var v aiPolicySnapshot
	err := s.db.QueryRowContext(ctx, "SELECT ai_policy,updated_at FROM projects_live_items WHERE id=?", id).Scan(&v.Policy, &v.Updated)
	return v, err
}

// allowsAI 接收 ctx（请求上下文）和 id（稳定项目标识），返回是否允许逐次预览。读取失败拒绝，绝不降级为默认放行。
func (s *Store) allowsAI(ctx context.Context, id string) bool {
	v, err := s.aiPolicy(ctx, id)
	return err == nil && disclosure.Reviewable(v.Policy)
}

// setAIPolicy 接收 ctx（请求上下文）、id（项目标识）、next（新规则和原版本）、owner（当前身份）及 window（页面会话，可空）。
// 返回是否已提交及版本、权限或登记错误。页面放宽限制必须使用原窗口，旧版仅保留禁止外发的能力。
// 读取任务版本和项目规则共用同一 SQLite 事务，避免用户核对后切换账号、任务改绑或停止操作被忽略。
func (s *Store) setAIPolicy(ctx context.Context, id string, next aiPolicySnapshot, owner string, window *assistantSession) (bool, error) {
	if next.Updated.IsZero() || next.Policy != "disabled" && next.Policy != "review" {
		return false, errors.New("缺少有效的规则或项目版本")
	}
	// 只有紧急禁用兼容旧端。放宽限制也要登记取消信号，等待写锁或事务期间发生停止时由数据库放弃未提交的修改。
	if next.Policy == "review" {
		if window == nil || owner == "" {
			return false, errAIContext
		}
		var release func()
		ctx, release = s.aiRuns.register(ctx, id)
		defer release()
	}
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var before, raw string
	var updated time.Time
	if err = tx.QueryRowContext(ctx, "SELECT ai_policy,updated_at,lifecycle_json FROM projects_live_items WHERE id=?", id).Scan(&before, &updated, &raw); err != nil {
		return false, err
	}
	// 事务已读取数据库实际版本。SQLite 快照过期时不能升级为写事务；避免将历史库不同精度的时间再次序列化成 SQL 比较值。
	if !updated.Equal(next.Updated) {
		return false, errors.New("项目已变化，请重新核对")
	}
	if window != nil {
		var taskVersion time.Time
		if window.Task != "" {
			if err := tx.QueryRowContext(ctx, "SELECT updated_at FROM projects_live_tasks WHERE project_id=? AND id=?", id, window.Task).Scan(&taskVersion); err != nil {
				return false, errAIContext
			}
		}
		access := assistantAccess{project: id, owner: owner, task: window.Task, generation: s.aiRuns.generation(id)}
		if owner == "" || *window != access.session(aiPolicySnapshot{Policy: before, Updated: updated}, taskVersion) {
			return false, errAIContext
		}
	}
	if before == next.Policy {
		if err = tx.Rollback(); err != nil {
			return false, err
		}
		return false, s.recoverEntityReceipt("project", id)
	}
	now := time.Now().UTC()
	if !now.After(updated) {
		now = updated.Add(time.Nanosecond)
	}
	result, err := tx.ExecContext(ctx, "UPDATE projects_items SET ai_policy=?,updated_at=?,recycle_pending_at=? WHERE id=? AND recycled_at IS NULL AND ai_policy=?", next.Policy, now, now, id, before)
	if err != nil {
		return false, err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return false, errors.New("项目版本已变化")
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	s.aiRuns.cancel(id)
	if err = s.flushRecycle(recycleReceipt{"project", id, raw, now}, nil); err != nil {
		return true, errors.Join(errRecyclePending, err)
	}
	return true, nil
}

// handleAIPolicy 接收 w（响应）和 r（读取或显式修改），无返回值。用户即使未配置模型也能禁止项目外发。
func (m *Module) handleAIPolicy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	w.Header().Set("Cache-Control", "private, no-store")
	generation, enabled := m.st.aiRuns.begin(id)
	// 独立宿主可能暂时无法解析已登录身份。此时不能读取规则，更不能把已禁用的项目重新开放给模型。
	owner := m.aiOwner(r)
	if owner == "" {
		writeErr(w, http.StatusForbidden, errAIContext)
		return
	}
	if r.Method == http.MethodPost {
		var next struct {
			aiPolicySnapshot
			Session *assistantSession `json:"session"`
		}
		if !decodeProjectRequest(w, r, &next) {
			return
		}
		if owner != m.aiOwner(r) {
			writeErr(w, http.StatusForbidden, errAIContext)
			return
		}
		// 禁止外发是紧急收紧操作。放宽规则则不能让旧上传使用重新打开窗口后才取得的会话。
		if next.Policy == "review" && (!enabled || generation != m.st.aiRuns.generation(id)) {
			writeErr(w, http.StatusConflict, errAIContext)
			return
		}
		committed, err := m.st.setAIPolicy(r.Context(), id, next.aiPolicySnapshot, owner, next.Session)
		if committed {
			m.changed("项目 AI 使用限制已更新")
		}
		if err != nil {
			if committed {
				writeErr(w, 503, errors.New("限制已保存，同步登记待补办"))
			} else {
				writeErr(w, 409, errors.New("未能更新限制，请核对项目版本"))
			}
			return
		}
	}
	v, err := m.st.aiPolicy(r.Context(), id)
	if err != nil {
		writeErr(w, 404, errors.New("项目不可用"))
		return
	}
	if owner != m.aiOwner(r) {
		writeErr(w, http.StatusForbidden, errAIContext)
		return
	}
	writeJSON(w, 200, v)
}

// aiRunBook 跟踪当前设备在途的模型请求。仅保存取消函数与项目标识，无正文、密钥、同步和备份。
type aiRunBook struct {
	mu     sync.Mutex
	next   uint64
	active map[string]map[uint64]context.CancelFunc
	recent []aiDispatch
	// 本机审批代数与数据版本分离。用户可只作废当前确认，不需要改动或同步项目设置。
	epoch    uint64
	revoked  map[string]uint64
	disabled bool
}

// setEnabled 接收 enabled（bool，项目模块是否可用），无返回值和错误。零值允许无后台轮询的独立宿主使用。
// 停用时在同一临界区关闭登记并取消在途读取。再次启用推进代次，停用期间开始的慢请求不得借用新权限。
// 快照恢复和项目撤权仍只取消对应请求，不会自行启用或停用模块。开关和代次只在本机内存中保存。
func (b *aiRunBook) setEnabled(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disabled == !enabled {
		return
	}
	b.disabled = !enabled
	if enabled {
		b.epoch++
		return
	}
	b.cancelLocked("")
}

// begin 接收 id（string，项目标识），返回请求开始时的审批代次及是否允许开始取材，无错误。
// 在解析身份、等待客户端上传或访问外部能力前记录，避免让停用期间的请求先读取私有内容。
func (b *aiRunBook) begin(id string) (uint64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generationLocked(id), !b.disabled
}

// generation 接收 id（项目标识），返回设备内当前审批代数，无错误。重启后原票据表随进程释放。
func (b *aiRunBook) generation(id string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generationLocked(id)
}

// generationLocked 接收 id（项目标识），返回全局和本项目撤销次数之和，无异常。
// 调用方持有运行记录锁，使计算代次与签发确认之间不会被停止操作打断。
func (b *aiRunBook) generationLocked(id string) uint64 {
	return b.epoch + b.revoked[id]
}

// register 接收 parent（请求上下文）与 id（项目标识），返回可取消的上下文和释放函数，无错误。
// 先登记后重新读权限，确保撤销发生在登记之前或之后都能阻断后续调度。锁不跨数据库和模型调用。
func (b *aiRunBook) register(parent context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	b.mu.Lock()
	// 请求可能在入口检查后才遇到停用。直接返回已取消的上下文，不分配名册项，也不影响重新启用后的请求。
	if b.disabled {
		b.mu.Unlock()
		cancel()
		return ctx, cancel
	}
	if b.active == nil {
		b.active = make(map[string]map[uint64]context.CancelFunc)
	}
	if b.active[id] == nil {
		b.active[id] = make(map[uint64]context.CancelFunc)
	}
	b.next++
	key := b.next
	b.active[id][key] = cancel
	b.mu.Unlock()
	// 无参收尾函数，无返回值和异常。迟到的旧请求不得删除新会话的取消句柄。
	return ctx, func() {
		cancel()
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.active[id], key)
		if len(b.active[id]) == 0 {
			delete(b.active, id)
		}
	}
}

// cancel 接收 id（项目标识，空值表示全部），无返回值和错误。已发出的外部请求不能撤回，只取消仍可中止的工作。
func (b *aiRunBook) cancel(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancelLocked(id)
}

// cancelLocked 接收 id（string，项目标识，空串表示全部），无返回值或错误。
// 调用者持有名册锁，只发出取消通知，不等待 Git 命令、模型响应或数据库事务结束。
func (b *aiRunBook) cancelLocked(id string) {
	// 先作废尚未调度的确认，再中止已登记的任务。两步持有同一把锁，发送方登记后也会复核代数。
	if id == "" {
		b.epoch++
	} else {
		if b.revoked == nil {
			b.revoked = make(map[string]uint64)
		}
		b.revoked[id]++
	}
	for project, requests := range b.active {
		if id != "" && id != project {
			continue
		}
		for _, cancel := range requests {
			cancel()
		}
		delete(b.active, project)
	}
}

// approvedAI 将一次经预览的来源绑定到项目版本。模型端口仍由宿主提供，包装器不保留会话正文。
type approvedAI struct {
	LLMStreamer
	store      *Store
	project    string
	version    time.Time
	expires    time.Time
	generation uint64
	dispatch   aiDispatch
	sameOwner  func() bool
	recheck    func(context.Context) bool
}

// current 接收 ctx（已登记的可撤销上下文），返回外发时是否仍属于原项目版本、身份和有效期。
// 版本检查是单条只读查询，无需事务。不能在跨能力复核或模型调用期间持有数据库或调度锁，任一读取失败即拒绝。
func (a approvedAI) current(ctx context.Context) bool {
	if ctx.Err() != nil || a.sameOwner == nil {
		return false
	}
	policy, err := a.store.aiPolicy(ctx, a.project)
	return err == nil && disclosure.Reviewable(policy.Policy) && policy.Updated.Equal(a.version) &&
		a.sameOwner() && ctx.Err() == nil && a.store.aiRuns.generation(a.project) == a.generation && time.Now().Before(a.expires)
}

// Stream 接收 parent（请求上下文）、req（经预览的模型请求）与 delta（文本回调），返回模型结果或撤权、请求错误。
// 获取发送权后再读规则，撤销时丢弃迟到增量，避免已取消的内容继续显示。
func (a approvedAI) Stream(parent context.Context, req ai.Request, delta func(string)) (ai.Result, error) {
	ctx, release := a.store.aiRuns.register(parent, a.project)
	defer release()
	// 先核对授权再访问外部来源。笔记或仓库复核可能跨过项目修改，不能只检查停止信号或沿用先前的版本。
	if !a.current(ctx) || a.recheck != nil && (!a.recheck(ctx) || !a.current(ctx)) {
		return ai.Result{}, errAIContext
	}
	// 所有模型动作共用这一道检查。问答、润色和拆解先在内存收集文本，不能只在返回时核对身份，
	// 否则生成途中切走又切回原账户会把跨身份的结果当作一次完整回答。每段只读身份和取消信号，不查询数据库。
	stream, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	// receive 接收 text（string，按顺序到达的增量），无返回值和错误。首次失去身份后永久丢弃这次生成。
	receive := func(text string) {
		if stream.Err() != nil {
			return
		}
		if !a.sameOwner() {
			stop(errAIContext)
			return
		}
		if stream.Err() == nil && delta != nil {
			delta(text)
		}
	}
	res, err := a.LLMStreamer.Stream(stream, req, receive)
	// 提供方可能忽略取消继续回调或直接返回成功。只记录实际发起过的调用，禁止将撤销后的结果标为成功。
	if stream.Err() == nil && !a.sameOwner() {
		stop(errAIContext)
	}
	a.store.aiRuns.recordCurrent(stream, a.dispatch, err == nil, nil)
	if cause := context.Cause(stream); cause != nil {
		return ai.Result{}, cause
	}
	return res, err
}

// aiOwner 接收 r（宿主鉴权请求），返回确认所属身份。显式提供身份解析器却无法确认时返回空串并拒绝签发。
func (m *Module) aiOwner(r *http.Request) string {
	return m.requestIdentity(r)
}

// aiReference 只描述授权来源的种类与标识。只在内存内区分任务，不向界面返回历史笔记标识。
type aiReference struct {
	Kind string
	ID   string
}

// aiDispatch 是设备本次运行内的操作回执，不含任何问题、回答、地址、令牌或原始文件名，不同步和备份。
type aiDispatch struct {
	Project string        `json:"-"`
	Task    string        `json:"-"`
	Owner   string        `json:"-"`
	Action  string        `json:"action"`
	Level   string        `json:"level,omitempty"`
	Sources []aiReference `json:"-"`
	Kinds   []string      `json:"kinds,omitempty"`
	Files   int           `json:"files,omitempty"`
	At      time.Time     `json:"at"`
	Success bool          `json:"success"`
}

// record 接收 entry（调用元数据）和 success（上游调用是否成功），无返回值或异常。
// 全局上限防止会话越多占用越大。仅在短临界区内移动元数据，不持锁等待模型。
func (b *aiRunBook) record(entry aiDispatch, success bool) {
	b.recordCurrent(context.Background(), entry, success, nil)
}

// recordCurrent 接收 ctx（请求上下文）、entry（操作元数据）、success（操作结果）和 generation（可选的停止代次指针）。
// 返回是否完成登记，无异常。外发记录必须保留已发出的调用，交接则仅在原审批代次未被撤销时才可交付。
func (b *aiRunBook) recordCurrent(ctx context.Context, entry aiDispatch, success bool, generation *uint64) bool {
	// 内部保留逐条来源标识。界面只列出涉及的种类，避免多个提交或页面生成重复标签。
	seen := map[string]bool{}
	for _, s := range entry.Sources {
		if !seen[s.Kind] {
			entry.Kinds = append(entry.Kinds, s.Kind)
			seen[s.Kind] = true
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// 交接尚未交付时撤销应直接退出。已外发的模型调用必须保留记录，若在等锁期间撤销则记为未完成。
	// 取消和回执在同一把锁下判定，避免停止成功后又追加该请求的成功记录。
	if generation != nil && (ctx.Err() != nil || b.disabled || *generation != b.generationLocked(entry.Project)) {
		return false
	}
	entry.Success = success && ctx.Err() == nil
	entry.At = time.Now().UTC()
	if len(b.recent) >= 128 {
		copy(b.recent, b.recent[1:])
		b.recent = b.recent[:127]
	}
	b.recent = append(b.recent, entry)
	return true
}

// history 接收项目、用户和任务标识（string），返回最近五条同范围调用元数据，无异常。
// 项目会话不展示其他任务的来源和操作，缺失身份不返回历史。快照里的切片发布后不再修改。
func (b *aiRunBook) history(project, owner, task string) []aiDispatch {
	b.mu.Lock()
	defer b.mu.Unlock()
	var result []aiDispatch
	for i := len(b.recent) - 1; i >= 0 && len(result) < 5; i-- {
		item := b.recent[i]
		if owner == "" || item.Owner != owner || item.Project != project || item.Task != task {
			continue
		}
		result = append(result, item)
	}
	return result
}

// handleAIStop 接收 w（HTTP 响应）和 r（当前项目停止请求），无返回值。缺少身份或项目不可见时拒绝。
// 不改动便携权限，不触发同步，不能控制手工交接的外部进程，也不声称已追回发出的资料。
func (m *Module) handleAIStop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	owner := m.aiOwner(r)
	// 查询可见性时身份可能已切换。不能将新身份的停止动作登记到旧会话或撤销其他使用者正在核对的材料。
	if _, err := m.st.aiPolicy(r.Context(), id); err != nil || owner == "" || owner != m.aiOwner(r) || r.Context().Err() != nil {
		writeErr(w, 403, errAIContext)
		return
	}
	m.st.aiRuns.cancel(id)
	m.st.aiRuns.record(aiDispatch{Project: id, Owner: owner, Action: "stop"}, true)
	m.changed("已撤销本机项目 AI 确认")
	writeJSON(w, 200, map[string]any{"project_id": id, "revoked": true})
}
