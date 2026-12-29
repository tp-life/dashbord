// 项目资料的本机仓储只读取可编辑字段。写入沿用项目稳定标识，回执恢复不执行外部能力调用。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/modules/projects/domain/profile"
)

// profileSnapshot 接收 ctx（请求上下文）与 id（项目标识），返回可见资料或读取错误。
// 只在引用预检时单行读取，调用其他能力之前释放连接。提交草稿时另在写事务内复核版本与目标。
func (s *Store) profileSnapshot(ctx context.Context, id string) (profile.State, error) {
	current, _, err := readDraftProfile(s.db.QueryRowContext(ctx, profileQuery, id))
	return current, err
}

const profileQuery = `SELECT name,description,default_branch,git_account_id,note_id,pinned,tags_json,links_json,updated_at,lifecycle_json
 FROM projects_live_items WHERE id=?`

// readDraftProfile 接收 row（只读行或当前事务中的行），返回项目资料、原生命周期及读取错误。
// 不解密完整项目，也不把损坏的标签或链接当成空集合。回收中的项目通过日常视图隔离。
func readDraftProfile(row *sql.Row) (profile.State, string, error) {
	var current profile.State
	var tags, links, raw string
	err := row.Scan(&current.Name, &current.Description, &current.DefaultBranch, &current.GitAccountID, &current.NoteID, &current.Pinned, &tags, &links, &current.UpdatedAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return current, "", ErrNotFound
	}
	if err != nil {
		return current, "", err
	}
	if err = json.Unmarshal([]byte(tags), &current.Tags); err != nil {
		return current, "", err
	}
	if err = json.Unmarshal([]byte(links), &current.Links); err != nil {
		return current, "", err
	}
	return current, raw, nil
}

// saveProjectDraft 接收 ctx、req（授权补丁）及 approved（预检中允许变更的引用），返回版本、是否写入及冲突或登记错误。
// 获取登记锁后再开事务，同一快照复核原版本、归属和引用差异。其他连接抢先写入时不自动重试过期表单。
func (s *Store) saveProjectDraft(ctx context.Context, req projectDraftRequest, approved profile.Patch) (time.Time, bool, error) {
	var zero time.Time
	if err := s.beginProjectWrite(); err != nil {
		return zero, false, err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, false, err
	}
	defer tx.Rollback()
	current, raw, err := readDraftProfile(tx.QueryRowContext(ctx, profileQuery, req.Project))
	if err != nil {
		return zero, false, err
	}
	delta, err := req.Patch.Delta(current, *req.Expected)
	if err != nil {
		return zero, false, err
	}
	// 引用预检时没有变化但此刻已经不同，可能发生了快照替换。即使时间碰巧相同，也不能绕过目标检查。
	if (delta.NoteID != nil && (approved.NoteID == nil || *delta.NoteID != *approved.NoteID)) ||
		(delta.GitAccountID != nil && (approved.GitAccountID == nil || *delta.GitAccountID != *approved.GitAccountID)) {
		return zero, false, profile.ErrConflict
	}
	if delta == (profile.Patch{}) {
		if err = tx.Rollback(); err != nil {
			return zero, false, err
		}
		if err = s.recoverEntityReceipt("project", req.Project); err != nil {
			return zero, false, errors.Join(errRecyclePending, err)
		}
		return current.UpdatedAt, false, nil
	}
	sets, args := projectMetaColumns(ProjectMeta{Name: delta.Name, Description: delta.Description, Tags: delta.Tags, Links: delta.Links,
		DefaultBranch: delta.DefaultBranch, GitAccountID: delta.GitAccountID, NoteID: delta.NoteID, Pinned: delta.Pinned})
	now := time.Now().UTC()
	if now.Equal(current.UpdatedAt) {
		now = now.Add(time.Nanosecond)
	}
	// 只更新实际变更列。与回收共用原实体登记标记，登记中断不能让同步或备份把未确认的写入当成已收敛。
	args = append(args, now, now, req.Project)
	res, err := tx.ExecContext(ctx, "UPDATE projects_items SET "+strings.Join(sets, ",")+",updated_at=?,recycle_pending_at=? WHERE id=? AND recycled_at IS NULL", args...)
	if err != nil {
		return zero, false, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return zero, false, err
	} else if n != 1 {
		return zero, false, profile.ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return zero, false, err
	}
	if err = s.flushRecycle(recycleReceipt{"project", req.Project, raw, now}, nil); err != nil {
		return now, true, errors.Join(errRecyclePending, err)
	}
	return now, true, nil
}
