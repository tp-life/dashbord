// 评审用例在当前进程中签发一次性确认，进程重启后只能回平台核查，不从备份重放外部副作用。
package projects

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// reviewInput 将用户看到的选择和单次确认分开。查询回执只需要票据，不能触发远程调用。
type reviewInput struct {
	repository.ReviewIntent
	Ticket string `json:"ticket"`
}

// reviewReceipt 区分明确拒绝、尚在执行和结果未知，网络中断不能等价为写入失败。
type reviewReceipt struct {
	Outcome string `json:"outcome"`
	Message string `json:"message"`
}

// reviewEntry 只保留项目和编号、工作台身份及恢复代次的摘要、批准摘要及无正文的回执，凭据与用户评论不入账。
type reviewEntry struct {
	project, owner, digest string
	number                 int
	expires                time.Time
	result                 reviewReceipt
}

// reviewLedger 仅在领用、查询、完成时加锁。平台 I/O 期间不占用该锁或 SQLite 事务。
type reviewLedger struct {
	mu         sync.Mutex
	entries    map[string]reviewEntry
	paused     bool
	generation uint64
}

// setEnabled 接收 enabled（bool，项目模块是否启用），无返回值或错误。停用时和签发、认领共用同一把锁。
// 已认领操作可能已经写到平台，必须继续接收终态，恢复后凭原身份和票据核对，不能再发一次。
func (l *reviewLedger) setEnabled(enabled bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.paused = !enabled
	if !enabled {
		l.generation++
		for ticket, entry := range l.entries {
			if entry.result.Outcome == "ready" {
				delete(l.entries, ticket)
			}
		}
	}
}

// cycle 无参数，返回当前启用周期（uint64），停用时返回零，不产生错误。
// 初次启用使用一，独立装配也可直接使用零值账本。每次停用改变周期，避免快速恢复后接收旧请求。
func (l *reviewLedger) cycle() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.paused {
		return 0
	}
	return l.generation + 1
}

// issue 接收 project（项目标识）、window（原请求窗口）、n（请求编号）、digest（批准摘要），返回随机票据或撤权、容量错误。
// 过期回执可以回收，进行中的票据即使超时仍不能被第二次认领。
func (l *reviewLedger) issue(project string, window platformWindow, n int, digest string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.paused || window.cycle != l.generation+1 || window.owner == "" {
		return "", errPlatformDispatchDenied
	}
	now := time.Now()
	if l.entries == nil {
		l.entries = make(map[string]reviewEntry)
	}
	for k, e := range l.entries {
		if e.result.Outcome != "running" && !now.Before(e.expires) {
			delete(l.entries, k)
		}
	}
	if len(l.entries) >= 1024 {
		return "", errors.New("待确认的评审过多，请稍后再试")
	}
	ticket := rand.Text()
	l.entries[ticket] = reviewEntry{project: project, owner: window.owner, number: n, digest: digest, expires: now.Add(5 * time.Minute), result: reviewReceipt{"ready", "尚未执行"}}
	return ticket, nil
}

// read 按 project（项目）、window（本次请求窗口）、n（编号）、key（票据）查询，claim（布尔值）决定是否领用。
// 返回记录副本、是否首次领用和错误。状态判断与领用不可分开，否则两次确认可能同时发出评论。
func (l *reviewLedger) read(project string, window platformWindow, n int, key string, claim bool) (reviewEntry, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if l.paused || window.cycle != l.generation+1 || !ok || window.owner == "" || e.owner != window.owner ||
		e.project != project || e.number != n || e.result.Outcome != "running" && !time.Now().Before(e.expires) {
		return reviewEntry{}, false, errors.New("确认已过期或来源不符，若曾提交请先在平台核对")
	}
	if !claim || e.result.Outcome != "ready" {
		return e, false, nil
	}
	e.result = reviewReceipt{"running", "正在核对或提交，请稍后查询"}
	l.entries[key] = e
	return e, true, nil
}

// finish 接收 key（票据）和 result（终态），无返回值。只允许进行中的记录转换一次，重复完成不会覆盖原回执。
func (l *reviewLedger) finish(key string, result reviewReceipt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e.result.Outcome == "running" {
		e.result = result
		e.expires = time.Now().Add(30 * time.Minute)
		l.entries[key] = e
	}
}

// writeReviewReceipt 接收 w（响应）、r（原请求）、window（本次请求窗口）、ticket（操作票据）与 result（脱敏回执），无返回值。
// 平台可能已完成写入。切换身份时不泄露原结果，原用户仍能凭原票据查询，禁止借新请求重放。
func (m *Module) writeReviewReceipt(w http.ResponseWriter, r *http.Request, window platformWindow, ticket string, result reviewReceipt) {
	if !window.current(m, r) {
		writeErr(w, 409, errors.New("评审窗口已变化，请在原工作台或平台核对结果"))
		return
	}
	writeJSON(w, 200, struct {
		reviewReceipt
		Ticket string `json:"ticket"`
	}{result, ticket})
}

// handleReviewAction 接收 w（响应流）及 r（用户请求），按步骤返回预览、执行结果或只读回执，无返回值。
// 读取项目只用短查询。确认时持有项目操作名额，跨网络不持数据库事务，发送前再检查配置和可见性。
func (m *Module) handleReviewAction(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, step := chi.URLParam(r, "id"), chi.URLParam(r, "step")
	// 建单没有平台编号，内部以零隔离票据。已有评审路由不允许通过传入零复用建单权限。
	n := 0
	if raw := chi.URLParam(r, "number"); raw != "" {
		number, err := strconv.Atoi(raw)
		if err != nil || number <= 0 {
			writeErr(w, 400, errors.New("评审编号无效"))
			return
		}
		n = number
	}
	if n > 0 && (step == "lines" || step == "policy") {
		m.handleReviewRead(w, r, id, n, step)
		return
	}
	if step != "preview" && step != "confirm" && step != "receipt" {
		writeErr(w, 400, errors.New("评审编号或步骤无效"))
		return
	}
	// 先冻结工作台身份。平台账号可能由多人共用，不能仅凭平台登录名授予跨窗口确认权。
	window := m.platformWindow(r)
	var in reviewInput
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	if !window.current(m, r) {
		writeErr(w, 409, errors.New("评审访问范围已变化，请重新核对"))
		return
	}
	if step != "receipt" && (n == 0 && (in.Action != "create" || in.Anchor != nil || in.Proposal == nil || in.Head != "" || in.Object != "") || n > 0 && (in.Action == "create" || in.Proposal != nil)) {
		writeErr(w, 400, errors.New("评审操作与目标不一致"))
		return
	}
	if step != "preview" {
		e, _, err := m.reviews.read(id, window, n, in.Ticket, false)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		if step == "receipt" || e.result.Outcome != "ready" {
			m.writeReviewReceipt(w, r, window, in.Ticket, e.result)
			return
		}
	}
	p, err := m.st.GetProject(id)
	if err != nil {
		storeErr(w, err)
		return
	}
	// 总时限覆盖身份、版本、写入与回读。超时后不自动重试，即使客户端没有收到响应。
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if step == "preview" {
		ctx = window.guard(ctx, m, r, p, time.Time{}, nil)
		plan, err := m.inspectReview(ctx, p, n, in.ReviewIntent)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		if !m.reviewBindingCurrent(ctx, p, plan.remote) || !window.current(m, r) {
			writeErr(w, 409, errors.New("项目或平台账号已变化，请刷新后重新预览"))
			return
		}
		plan.preview.Ticket, err = m.reviews.issue(id, window, n, plan.digest)
		if errors.Is(err, errPlatformDispatchDenied) {
			writeErr(w, 409, err)
			return
		}
		if err != nil {
			writeErr(w, 429, err)
			return
		}
		// 预览携带原选择的稳定标识。相同分支和标题可能来自另一条请求，不能按可读文本猜测目标。
		writeJSON(w, 200, struct {
			reviewPreview
			Project string `json:"project_id"`
			Number  int    `json:"number"`
			Source  string `json:"source_key"`
			Object  string `json:"object_id"`
			Action  string `json:"action"`
		}{plan.preview, id, n, in.Source, in.Object, in.Action})
		return
	}
	release, ok := m.acquireProjectOp(w, p, "提交平台评审")
	if !ok {
		return
	}
	defer release()
	e, first, err := m.reviews.read(id, window, n, in.Ticket, true)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if !first {
		m.writeReviewReceipt(w, r, window, in.Ticket, e.result)
		return
	}
	result := m.executeReview(window.guard(ctx, m, r, p, e.expires, nil), r, p, n, in.ReviewIntent, e)
	m.reviews.finish(in.Ticket, result)
	m.writeReviewReceipt(w, r, window, in.Ticket, result)
}

// executeReview 接收 ctx（限时上下文）、r（用于复核工作台身份的请求）、p（项目）、n（请求编号）、in（选择）及 e（已认领批准）。
// 返回脱敏回执。平台可能在响应中断前已完成写入，因此仅确定的拒绝允许直接回到编辑步骤。
func (m *Module) executeReview(ctx context.Context, r *http.Request, p *Project, n int, in repository.ReviewIntent, e reviewEntry) reviewReceipt {
	plan, err := m.inspectReview(ctx, p, n, in)
	if err != nil {
		return reviewReceipt{"rejected", err.Error()}
	}
	if plan.digest != e.digest {
		return reviewReceipt{"rejected", "账号、内容、检查、保护规则或远端版本已变化，请刷新并重新核对"}
	}
	if !m.reviewBindingCurrent(ctx, p, plan.remote) || ctx.Err() != nil || !time.Now().Before(e.expires) || e.owner != m.windowReader(r) {
		return reviewReceipt{"rejected", "项目配置或确认已失效，未发送评审"}
	}
	method, endpoint, body := plan.request(n, in)
	var payload any = body
	if n == 0 {
		method, endpoint, payload = http.MethodPost, plan.detailURL, plan.proposalPayload(in.Body)
	}
	if in.Action == "inline" {
		method, endpoint, payload = http.MethodPost, plan.inlineEndpoint(), plan.inlinePayload(in.Body)
	}
	if method == "" {
		return reviewReceipt{"rejected", "平台不支持该操作"}
	}
	raw, status, err := m.platformRequest(ctx, plan.remote, method, endpoint, payload, true)
	if errors.Is(err, errPlatformDispatchDenied) {
		return reviewReceipt{"rejected", "平台访问范围已变化，未发送评审"}
	}
	switch status {
	case 429:
		return reviewReceipt{"rejected", "平台限流，稍后请重新预览"}
	case 409, 412:
		return reviewReceipt{"rejected", "平台版本冲突，请刷新后重新核对"}
	case 400, 401, 403, 404, 405, 422:
		return reviewReceipt{"rejected", "平台拒绝操作，请核对权限、保护规则或平台能力"}
	}
	if n == 0 {
		if err == nil && (status == 201 || status == 200) {
			if number := m.createdReview(ctx, plan, in, raw); number > 0 {
				return reviewReceipt{"done", "平台已创建 #" + strconv.Itoa(number)}
			}
		}
		return reviewReceipt{"unknown", "未能核对新请求的编号、内容或版本，请先在平台确认是否已创建"}
	}
	if err == nil && status >= 200 && status < 300 && status != 202 && m.reviewAccepted(ctx, plan, n, in, raw) {
		return reviewReceipt{"done", "平台已确认操作"}
	}
	return reviewReceipt{"unknown", "无法确认平台结果，请打开平台核对，切勿直接重发"}
}

// reviewAccepted 接收 ctx（剩余时限）、plan（核验身份）、n（int，请求编号）、in（已批准选择）及 raw（响应字节）。
// 返回是否已证实成功。空响应、异步结果或无法核对的对象均交由用户核查，合并及关闭须回读同一对象。
func (m *Module) reviewAccepted(ctx context.Context, plan reviewPlan, n int, in repository.ReviewIntent, raw []byte) bool {
	if in.Action == "inline" {
		return plan.acceptedInline(in, raw)
	}
	// GitLab 的批准名单只证明用户出现在列表，不能证明批准仍对应所选提交。
	// 合并后目标分支通常已前移，故终态只核对分支方向与源提交，不能要求目标提交静止。
	labApproval := in.Action == "approve" && plan.remote.Provider == GitProviderGitLab
	if in.Action == "merge" || in.Action == "close" || labApproval {
		var d reviewDetail
		if m.reviewRead(ctx, plan.remote, plan.detailURL, &d) != nil || !plan.matchesReviewResult(n, in, d) {
			return false
		}
		merged := d.Merged || d.MergedAt != nil || d.State == "merged"
		if in.Action == "merge" {
			return merged
		}
		if in.Action == "close" {
			return d.State == "closed" && !merged
		}
		if merged || d.State != "opened" {
			return false
		}
	}
	var reply struct {
		ID           int64
		Body, State  string
		User, Author reviewUser
		Commit       string                      `json:"commit_id"`
		ApprovedBy   []struct{ User reviewUser } `json:"approved_by"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return false
	}
	if in.Action == "comment" {
		who := reply.User.ID
		if plan.remote.Provider == GitProviderGitLab {
			who = reply.Author.ID
		}
		return reply.ID > 0 && who == plan.actor && reply.Body == in.Body
	}
	if plan.remote.Provider == GitProviderGitLab {
		for _, a := range reply.ApprovedBy {
			if a.User.ID == plan.actor {
				return true
			}
		}
		return false
	}
	return reply.ID > 0 && reply.User.ID == plan.actor && reply.State == "APPROVED" && reply.Commit == in.Head
}

// matchesReviewResult 接收 n（int，请求编号）、in（repository.ReviewIntent，批准时的对象）和 d（reviewDetail，平台回读）。
// 返回回执是否仍属于同一请求及分支方向。部分实例省略仓库编号，此时依靠已认证的固定仓库端点，明确冲突则拒绝。
func (plan reviewPlan) matchesReviewResult(n int, in repository.ReviewIntent, d reviewDetail) bool {
	number, repo, head, from, to := d.Number, d.Base.Repo.ID, d.Head.SHA, d.Head.Ref, d.Base.Ref
	if plan.remote.Provider == GitProviderGitLab {
		number, repo, head, from, to = d.IID, d.TargetProject, d.SHA, d.Source, d.Target
	}
	return d.ID > 0 && strconv.FormatInt(d.ID, 10) == in.Object && number == n && (repo == 0 || repo == plan.repoID) &&
		head == in.Head && from == plan.preview.From && to == plan.preview.To
}
