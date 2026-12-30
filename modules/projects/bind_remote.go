// 项目设置中的初次远端关联仅写入项目自有元数据。它不创建项目、不启动克隆，也不解引用平台账号。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// existingRepository 仅提供导航所需的身份。避免为一次重复提示返回其他项目的构建参数或本机路径。
type existingRepository struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
}

// handleBindRemote 接收 w（http.ResponseWriter）和 r（*http.Request），无返回值。
// 仅允许提交地址和原始版本。请求可能含有误粘贴的秘密，解析失败不回显原文，也不把地址带入事件。
func (m *Module) handleBindRemote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL      string    `json:"repo_url"`
		Expected time.Time `json:"expected_updated_at"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || in.Expected.IsZero() {
		writeErr(w, http.StatusBadRequest, errors.New("请从当前项目设置重新提交地址和项目版本"))
		return
	}
	// 与克隆共用输入限制，随后逐项检查便携性。即使用户只保存引用，也不能把本机文件当成远端。
	url, err := validateCloneURL(in.URL)
	ref, parseErr := repository.ParseBinding(url)
	if err != nil || parseErr != nil {
		writeErr(w, http.StatusBadRequest, repository.ErrInvalidBinding)
		return
	}
	existing, err := m.st.bindRemote(r.Context(), chi.URLParam(r, "id"), in.Expected, ref)
	if err == nil && existing == nil || errors.Is(err, errRecyclePending) {
		m.changed("已关联远端仓库")
	}
	switch {
	case errors.Is(err, repository.ErrBindingChanged):
		writeErr(w, http.StatusConflict, repository.ErrBindingChanged)
	case errors.Is(err, ErrNotFound), errors.Is(err, errRecyclePending):
		storeErr(w, err)
	case errors.Is(err, errProjectRestoring):
		writeErr(w, http.StatusConflict, errProjectRestoring)
	case err != nil:
		writeErr(w, http.StatusInternalServerError, errors.New("暂时无法关联仓库，请刷新项目后核对"))
	case existing != nil:
		writeJSON(w, http.StatusOK, map[string]any{"bound": false, "existing": existing})
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"bound": true})
	}
}

// bindRemote 接收 ctx（请求上下文）、id（string，项目标识）、expected（time.Time，表单原版本）和 ref
// （repository.Binding，已校验的远端）。返回重复项目的导航信息或 nil，以及读取、并发、提交或登记错误。
// 在同一事务中读取目标、查重和写回，防止并发绑定静默覆盖或把旧版本自动重试到另一条记录上。
func (s *Store) bindRemote(ctx context.Context, id string, expected time.Time, ref repository.Binding) (*existingRepository, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var at time.Time
	var local, remote, slug, raw string
	var archived bool
	err = tx.QueryRowContext(ctx, `SELECT updated_at,archived,local_dir,repo_remote,github_repo,lifecycle_json FROM projects_live_items WHERE id=?`, id).
		Scan(&at, &archived, &local, &remote, &slug, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err = repository.CheckTarget(expected, at, archived, local, remote, slug); err != nil {
		return nil, err
	}
	if duplicate, err := findBoundProject(ctx, tx, id, ref); err != nil || duplicate != nil {
		return duplicate, err
	}

	// 只写原项目的身份列，保留默认分支、账号弱引用、计划及生命周期。清掉无目录时期的旧探测错误。
	now := time.Now().UTC()
	if !now.After(at) {
		now = at.Add(time.Nanosecond)
	}
	result, err := tx.ExecContext(ctx, `UPDATE projects_items SET repo_remote=?,github_repo=?,git_cache_json='{}',updated_at=?,recycle_pending_at=?
		WHERE id=? AND recycled_at IS NULL AND archived=0 AND local_dir='' AND repo_remote='' AND github_repo=''`, ref.Remote, ref.GitHub, now, now, id)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n != 1 {
		return nil, repository.ErrBindingChanged
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	// 与资料草稿使用同一实体和可恢复回执。事务释放连接后再调用同步内核，失败保留标记，不能重放关联。
	if err = s.flushRecycle(recycleReceipt{"project", id, raw, now}, nil); err != nil {
		return nil, errors.Join(errRecyclePending, err)
	}
	return nil, nil
}

// findBoundProject 接收 ctx（请求上下文）、tx（*sql.Tx，关联事务）、id（string，当前项目）与 ref（目标身份）。
// 返回首个已有项目或 nil 及读取错误。历史重复记录优先指向未归档项目，再按创建时间与稳定标识确定顺序。
func findBoundProject(ctx context.Context, tx *sql.Tx, id string, ref repository.Binding) (*existingRepository, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,name,archived,repo_remote,github_repo FROM projects_live_items
		WHERE id<>? AND (repo_remote<>'' OR github_repo<>'') ORDER BY archived,created_at,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item existingRepository
		var remote, slug string
		if err = rows.Scan(&item.ID, &item.Name, &item.Archived, &remote, &slug); err != nil {
			return nil, err
		}
		if ref.Matches(repository.PortableRemote(remote), slug) {
			return &item, nil
		}
	}
	return nil, rows.Err()
}
