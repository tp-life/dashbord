// 项目清单的版本发布投影只读本模块计划和本机回执，不连接部署表、不访问平台、不返回仓库与说明正文。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"
)

// listRelease 将同项目不同版本的状态合并为集合。计划没有可跨设备比较的创建时间，禁止猜测最新版本。
type listRelease struct {
	ProjectID string    `json:"project_id"`
	UpdatedAt time.Time `json:"updated_at"`
	States    []string  `json:"states"`
}

// projectListReleases 接收 ctx（请求的取消上下文），返回每个可见项目的状态集合或查询错误。
// 一次只读快照保证“无计划”有明确证据，无需事务或写锁。关联本机回执还要核对计划摘要与目标，
// 避免损坏的计划或错误目标把未发布的版本显示为成功。损坏仅影响对应项目的状态。
func (s *Store) projectListReleases(ctx context.Context) ([]listRelease, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id,i.updated_at,p.id,p.payload,r.target_key,
		coalesce(r.local_tag,0),coalesce(r.remote_tag,0),coalesce(r.platform,'')
		FROM projects_live_items i LEFT JOIN projects_release_plans p ON p.project_id=i.id
		LEFT JOIN projects_release_receipts r ON r.plan_id=p.id ORDER BY i.id,p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []listRelease{}
	for rows.Next() {
		var item listRelease
		var plan, body, key sql.NullString
		var local, remote bool
		var platform string
		if err = rows.Scan(&item.ProjectID, &item.UpdatedAt, &plan, &body, &key, &local, &remote, &platform); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ProjectID != item.ProjectID {
			out = append(out, item)
		}
		state := "none"
		if plan.Valid {
			p, err := decodeReleasePlan(plan.String, []byte(body.String))
			if err != nil || p.ProjectID != item.ProjectID || key.Valid && key.String != releaseDigest("projects.release.receipt.v1", p.Target, p.Version) {
				state = "unknown"
			} else {
				state = p.Progress(local, remote, platform)
			}
		}
		current := &out[len(out)-1]
		if !slices.Contains(current.States, state) {
			current.States = append(current.States, state)
		}
	}
	return out, rows.Err()
}

// handleListReleases 接收 w（HTTP 响应）和 r（请求），写回状态或通用错误，无返回值。失败不能返回伪造的空集合。
func (m *Module) handleListReleases(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	items, err := m.st.projectListReleases(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("暂时无法读取本机发布记录"))
		return
	}
	writeJSON(w, http.StatusOK, items)
}
