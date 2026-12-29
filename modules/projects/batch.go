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
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
	Head      string    `json:"head_sha"`
	Branch    string    `json:"branch"`
	Upstream  string    `json:"upstream"`
	Behind    int       `json:"behind"`
}

// batchRequest 是列表与概览共用的请求。旧版只有 ids，缺少版本时必须拒绝重新解释。
type batchRequest struct {
	Action  string        `json:"action"`
	Targets []batchTarget `json:"targets"`
	Preview *bool         `json:"preview"`
}

// batchItemResult 按请求顺序返回目标、归档保留的子项数量和操作结果。
type batchItemResult struct {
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
// 无效范围返回 400，过期或消失的目标返回 409，存储失败返回 500。预览不写库也不执行 Git。
func (m *Module) handleBatch(w http.ResponseWriter, r *http.Request) {
	var in batchRequest
	if !decode(w, r, &in) {
		return
	}
	// 缺少明确的预览标记时拒绝操作，不能让布尔零值把不完整的预览变成写入。
	if in.Preview == nil || len(in.Targets) == 0 || (in.Action != "archive" && in.Action != "unarchive" && in.Action != "pull_behind") {
		writeErr(w, http.StatusBadRequest, errors.New("请刷新后选择要操作的项目并确认版本"))
		return
	}
	seen := make(map[string]bool, len(in.Targets))
	for _, target := range in.Targets {
		if strings.TrimSpace(target.ID) == "" || target.UpdatedAt.IsZero() || seen[target.ID] {
			writeErr(w, http.StatusBadRequest, errors.New("目标缺少标识、版本或存在重复项"))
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
		if errors.Is(err, errBatchChanged) || errors.Is(err, ErrNotFound) || errors.Is(err, sql.ErrNoRows) {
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	archive := in.Action == "archive"
	results := make([]batchItemResult, len(in.Targets))
	for i, t := range in.Targets {
		item := &results[i]
		item.ID = t.ID
		var archived bool
		err = tx.QueryRowContext(ctx, `SELECT name,updated_at,archived,
    (SELECT COUNT(*) FROM projects_live_tasks WHERE project_id=p.id),
    (SELECT COUNT(*) FROM projects_live_milestones WHERE project_id=p.id)
    FROM projects_live_items p WHERE id=?`, t.ID).Scan(&item.Name, &item.UpdatedAt, &archived, &item.Tasks, &item.Milestones)
		if err != nil {
			return nil, err
		}
		if !t.UpdatedAt.Equal(item.UpdatedAt) || archive == archived {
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
		res, err := tx.ExecContext(ctx, "UPDATE projects_items SET archived=?,updated_at=? WHERE id=? AND archived<>?", archive, now, t.ID, archive)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return nil, errBatchChanged
		}
		results[i].UpdatedAt = now
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	// 内核登记出站使用独立连接。提交后登记每一个实际变化的项目，失败也不能伪装成本次归档未执行。
	for i, t := range in.Targets {
		if err := s.RecordSyncChange(SyncModProjects, "project", t.ID, false); err != nil {
			results[i].OK = false
			results[i].Error = "归档状态已更新，但同步登记失败，请核对同步状态"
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
	if *in.Preview {
		return results, nil
	}
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, t := range in.Targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		case sem <- struct{}{}:
		}
		// 无参工作函数只修改其独占的结果槽位，无返回值。错误写入该槽位，等待全部完成后才编码。
		wg.Go(func() {
			defer func() { <-sem }()
			results[i] = m.batchPullOne(ctx, t, results[i].Name)
		})
	}
	wg.Wait()
	return results, nil
}
