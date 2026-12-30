// 仓库检查只读取项目自己的身份和本机缓存，不解密与检查无关的环境变量、构建脚本或部署配置。
package projects

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// checkKey 保留 SQLite 原始版本和缓存，避免时间精度、时区或旧 JSON 编码导致条件更新误判。
type checkKey struct {
	id, dir, version, cache string
	// 详情只写设备缓存，不能因先到的页面请求吞掉手动刷新所需的远端资料核对。
	archived, statusOnly bool
}

// checkTarget 保存排队时的只读投影。归档项目仅允许从显式单项入口检查。
type checkTarget struct {
	checkKey
	name, remote, github, branch string
	previous                     GitSnapshot
	activity                     repository.Activity
	periods                      int
}

// checkTargets 接收 ctx（请求上下文）、id（指定单仓或空串）、interval（后台间隔，零表示手动）。
// 返回可检查的本机目标或查询错误。单次查询自带一致视图，在启动 Git 前释放游标，不持事务等待磁盘。
func (s *Store) checkTargets(ctx context.Context, id string, interval time.Duration) ([]checkTarget, error) {
	query := `SELECT id,name,local_dir,CAST(updated_at AS TEXT),updated_at,archived,pinned,
		repo_remote,github_repo,default_branch,git_cache_json FROM projects_live_items WHERE trim(local_dir)<>''`
	var args []any
	if id != "" {
		query += " AND id=?"
		args = append(args, id)
	} else {
		query += " AND archived=0"
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	var targets []checkTarget
	for rows.Next() {
		var t checkTarget
		if err := rows.Scan(&t.id, &t.name, &t.dir, &t.version, &t.activity.Edited, &t.archived, &t.activity.Pinned,
			&t.remote, &t.github, &t.branch, &t.cache); err != nil {
			return nil, err
		}
		if strings.TrimSpace(t.dir) == "" {
			continue
		}
		t.remote = repository.PortableRemote(t.remote)
		t.github = repository.GitHubSlug(t.github)
		// 旧缓存损坏时按首次检查处理，原始字节仍用于防止覆盖并发写入。
		if json.Unmarshal([]byte(t.cache), &t.previous) != nil {
			t.previous = GitSnapshot{}
		}
		t.activity.Checked, t.activity.Committed = t.previous.CheckedAt, t.previous.HeadAt
		t.activity.Failed, t.activity.Dirty = t.previous.Error != "", t.previous.Dirty()
		if interval != 0 && !t.activity.Due(now, interval) {
			continue
		}
		t.periods = t.activity.Periods(now)
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

// saveCheck 接收 ctx（单仓上下文）、t（原始投影）、snap（新快照）、meta（安全远端资料差异）。
// 返回是否成功提交及数据库或登记错误。一个条件更新同时裁决改绑、回收、重新编辑和详情先写，
// 不需要在扫描期间持锁。仅改变本机缓存时不推进项目版本，也不产生同步出站记录。
func (s *Store) saveCheck(ctx context.Context, t checkTarget, snap GitSnapshot, meta ProjectMeta) (bool, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return false, err
	}
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	sets, args := projectMetaColumns(meta)
	portable := len(sets) > 0
	if portable {
		sets = append(sets, "updated_at=?")
		args = append(args, time.Now().UTC())
	}
	sets = append(sets, "git_cache_json=?")
	args = append(args, string(raw), t.id, t.dir, t.version, t.cache, t.archived)
	res, err := s.db.ExecContext(ctx, `UPDATE projects_items SET `+strings.Join(sets, ",")+
		` WHERE id=? AND local_dir=? AND CAST(updated_at AS TEXT)=? AND git_cache_json=?
		AND archived=? AND recycled_at IS NULL`, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	// 一旦资料已经提交，即使浏览器断线仍需完成出站登记，不能把已落盘的变更当成取消。
	if portable {
		return true, s.RecordSyncChange(SyncModProjects, "project", t.id, false)
	}
	return true, nil
}
