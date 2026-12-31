// 本文件处理项目批量操作的预览和执行。目标由发起端明确选择，服务端只核验，不扩展集合。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// batchTarget 保存预览时的项目版本，拉取额外绑定 Git 分支和提交，因为 Git 刷新不更新项目时间。
type batchTarget struct {
	PullProof string `json:"pull_proof,omitempty"`
	// 新客户端回传已展示的影响数量。子项写入不会更新项目版本，因此仅比较项目时间不足以确认范围。
	Tasks      *int      `json:"expected_tasks,omitempty"`
	Milestones *int      `json:"expected_milestones,omitempty"`
	ID         string    `json:"id"`
	UpdatedAt  time.Time `json:"updated_at"`
	Head       string    `json:"head_sha"`
	Branch     string    `json:"branch"`
	Upstream   string    `json:"upstream"`
	Behind     int       `json:"behind"`
}

// batchRequest 是列表与概览共用的请求。旧版只有 ids，缺少版本时必须拒绝重新解释。
type batchRequest struct {
	Action  string        `json:"action"`
	Targets []batchTarget `json:"targets"`
	Preview *bool         `json:"preview"`
}

// batchItemResult 按请求顺序返回目标、归档保留的子项数量和操作结果。
type batchItemResult struct {
	// 只回传本次快进批准的摘要，供客户端排除同一项目的另一轮响应。
	PullProof string       `json:"pull_proof,omitempty"`
	Pull      *pullPreview `json:"pull,omitempty"`
	// 预览没有执行结果。保留旧版 ok，新增结果区分未启动、明确失败、无法确认和已在本机写入的待登记操作。
	Outcome    string    `json:"outcome,omitempty"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	OK         bool      `json:"ok"`
	Message    string    `json:"message,omitempty"`
	Error      string    `json:"error,omitempty"`
	Tasks      int       `json:"tasks"`
	Milestones int       `json:"milestones"`
	UpdatedAt  time.Time `json:"updated_at"`
}

var errBatchChanged = errors.New("项目或仓库状态已变化，请刷新后重新确认")

// rejectLegacyBatch 接收 w（http.ResponseWriter）和旧请求（*http.Request），无返回值。
// 旧客户端不提供版本，不读取其目标集，统一返回 410 提示升级并重新选择。
func rejectLegacyBatch(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusGone, errors.New("批量操作需要预览，请更新客户端后重新选择项目"))
}

// handleBatch 从 r（*http.Request）读取操作及目标，向 w（http.ResponseWriter）写入结果，无返回值。
// 无效范围返回 400，过期或消失的目标返回 409，存储失败返回 500。预览不写库，仓库预检只读取本地状态。
func (m *Module) handleBatch(w http.ResponseWriter, r *http.Request) {
	m.serveBatch(w, r, false)
}

// handlePullBatch 接收 w（响应）和 r（已授权请求），无返回值。独立路由使快进执行受宿主项目脚本权限限制。
func (m *Module) handlePullBatch(w http.ResponseWriter, r *http.Request) {
	m.serveBatch(w, r, true)
}

// serveBatch 接收 w、r（HTTP 上下文）和 pull（路由允许的操作类别），无返回值。请求体不能改变路由所属权限。
func (m *Module) serveBatch(w http.ResponseWriter, r *http.Request, pull bool) {
	w.Header().Set("Cache-Control", "no-store")
	var in batchRequest
	if !decode(w, r, &in) {
		return
	}
	// 缺少明确的预览标记时拒绝操作，不能让布尔零值把不完整的预览变成写入。
	if pull != (in.Action == "pull_behind") || in.Preview == nil || len(in.Targets) == 0 || (in.Action != "archive" && in.Action != "unarchive" && in.Action != "pull_behind") {
		writeErr(w, http.StatusBadRequest, errors.New("请刷新后选择要操作的项目并确认版本"))
		return
	}
	seen := make(map[string]bool, len(in.Targets))
	for _, target := range in.Targets {
		// 快进回执会回显本轮批准。限制为最多 64 字节轮次、一个分隔符和 64 字节摘要，预览与归档禁止携带旧批准。
		if len(target.PullProof) > 129 || (target.PullProof != "" && (*in.Preview || !pull)) {
			writeErr(w, http.StatusBadRequest, errBatchChanged)
			return
		}
		if strings.TrimSpace(target.ID) == "" || target.UpdatedAt.IsZero() || seen[target.ID] {
			writeErr(w, http.StatusBadRequest, errors.New("目标缺少标识、版本或存在重复项"))
			return
		}
		// 兼容此前只传项目版本的客户端。提供了影响范围时必须成对核对，不能忽略其中一个计数。
		if (target.Tasks == nil) != (target.Milestones == nil) || (target.Tasks != nil &&
			(*target.Tasks < 0 || *target.Milestones < 0 || in.Action == "pull_behind")) {
			writeErr(w, http.StatusBadRequest, errors.New("预览数量无效，请重新预览"))
			return
		}
		seen[target.ID] = true
	}
	var results []batchItemResult
	var err error
	if in.Action == "pull_behind" {
		results, err = m.pullBatch(r.Context(), in)
	} else {
		results, err = m.st.archiveBatch(r.Context(), in)
	}
	if err != nil {
		if errors.Is(err, errBatchRevoked) {
			writeErr(w, http.StatusForbidden, errBatchRevoked)
		} else if errors.Is(err, errBatchChanged) || errors.Is(err, ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusConflict, errBatchChanged)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	if !*in.Preview {
		m.changed("项目批量操作完成")
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// archiveBatch 在 ctx（context.Context）下核对 in（batchRequest）中全部项目和子项数量。
// 返回逐项结果及查询、并发或事务错误。任一目标过期时整个批次都不写入，归档不修改任何子项。
func (s *Store) archiveBatch(ctx context.Context, in batchRequest) ([]batchItemResult, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	// 与编辑和回收共用登记锁，避免确认旧操作时清除新写入的待登记版本。预览无副作用，不占用登记锁。
	if !*in.Preview {
		s.removalMu.Lock()
		defer s.removalMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: *in.Preview})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	archive := in.Action == "archive"
	results := make([]batchItemResult, len(in.Targets))
	lifecycle := make([]string, len(in.Targets))
	for i, t := range in.Targets {
		item := &results[i]
		item.ID = t.ID
		var archived bool
		err = tx.QueryRowContext(ctx, `SELECT name,updated_at,archived,lifecycle_json,
    (SELECT COUNT(*) FROM projects_live_tasks WHERE project_id=p.id),
    (SELECT COUNT(*) FROM projects_live_milestones WHERE project_id=p.id)
    FROM projects_live_items p WHERE id=?`, t.ID).Scan(&item.Name, &item.UpdatedAt, &archived, &lifecycle[i], &item.Tasks, &item.Milestones)
		if err != nil {
			return nil, err
		}
		if !t.UpdatedAt.Equal(item.UpdatedAt) || archive == archived ||
			(t.Tasks != nil && *t.Tasks != item.Tasks) || (t.Milestones != nil && *t.Milestones != item.Milestones) {
			return nil, errBatchChanged
		}
		item.OK = true
	}
	if *in.Preview {
		return results, nil
	}
	// 同一事务持有预检时的读快照。若 SQLite 不能升级为写锁则返回错误，不用旧快照自动重试。
	now := time.Now().UTC()
	for i, t := range in.Targets {
		res, err := tx.ExecContext(ctx, "UPDATE projects_items SET archived=?,updated_at=?,recycle_pending_at=? WHERE id=? AND archived<>? AND recycled_at IS NULL", archive, now, now, t.ID, archive)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return nil, errBatchChanged
		}
		results[i].UpdatedAt = now
		results[i].Outcome = "success"
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	// 内核登记出站使用独立连接。提交后登记每一个实际变化的项目，失败也不能伪装成本次归档未执行。
	for i, t := range in.Targets {
		if err := s.flushRecycle(recycleReceipt{"project", t.ID, lifecycle[i], now}, nil); err != nil {
			results[i].Outcome = "pending_sync"
			results[i].OK = false
			results[i].Error = "本机归档状态已更新，等待补登记同步，无需再次提交"
		}
	}
	return results, nil
}

// matchesPull 核对 p（*Project）及 g（*GitSnapshot）是否仍与预览目标一致。
// 返回 bool，无异常。空上游、游离分支、脏工作区及已经不再落后的项目不得批量拉取。
func (t batchTarget) matchesPull(p *Project, g *GitSnapshot) bool {
	return p.ID == t.ID && p.UpdatedAt.Equal(t.UpdatedAt) && !p.Archived && strings.TrimSpace(p.LocalDir) != "" &&
		g != nil && g.IsRepo && !g.Detached && !g.Dirty() && g.Error == "" && g.Ahead == 0 && t.Head != "" && t.Branch != "" && t.Upstream != "" && t.Behind > 0 &&
		t.Head == g.HeadSHA && t.Branch == g.Branch && t.Upstream == g.Upstream && t.Behind == g.Behind
}

// pullBatch 使用 ctx（context.Context）和 in（batchRequest）逐个核对仓库缓存。
// 返回有序结果和预检错误。先完成全批次校验，再最多并发三个仓库。取消时停止排队，已开始的命令不重试。
func (m *Module) pullBatch(ctx context.Context, in batchRequest) ([]batchItemResult, error) {
	access := m.batchAccess()
	if access == "" {
		return nil, errBatchRevoked
	}
	results := make([]batchItemResult, len(in.Targets))
	for i, t := range in.Targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := m.st.GetProject(t.ID)
		if err != nil {
			return nil, err
		}
		if !t.matchesPull(p, p.Git) {
			return nil, errBatchChanged
		}
		results[i] = batchItemResult{ID: t.ID, Name: p.Name, OK: true, UpdatedAt: t.UpdatedAt}
	}
	// 仓库预览和写入共用并发上限。单项不可用只标明原因，其他仓库仍可由用户独立确认。
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, t := range in.Targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		case sem <- struct{}{}:
		}
		// 等待并发空位期间可能停用再启用。保留已派发项的实际回执，未开始项只填跳过，
		// 不能整批报错让用户误以为前面的仓库都没有执行。每个工作协程只写自己已分配的槽位。
		if !m.batchAuthorized(access) {
			<-sem
			for j := i; j < len(results); j++ {
				results[j].OK = false
				results[j].PullProof = in.Targets[j].PullProof
				results[j].Outcome, results[j].Error = "skipped", errBatchRevoked.Error()
			}
			break
		}
		// 无参工作函数只修改其独占的结果槽位，无返回值。错误写入该槽位，等待全部完成后才编码。
		wg.Go(func() {
			defer func() { <-sem }()
			if *in.Preview {
				item := &results[i]
				p, err := m.st.GetProject(t.ID)
				if err == nil {
					item.Pull, err = m.inspectPull(ctx, p, t)
				}
				if err != nil {
					item.OK = false
					item.Outcome = "skipped"
					item.Error = "本机工作树、上游或提交状态无法核实，请刷新"
				}
				return
			}
			results[i] = m.batchPullOne(ctx, t, results[i].Name)
		})
	}
	wg.Wait()
	// 预览没有写入，撤权后整体丢弃包含本机路径的结果，避免签发跨周期的混合确认。
	if *in.Preview && !m.batchAuthorized(access) {
		return nil, errBatchRevoked
	}
	return results, nil
}
