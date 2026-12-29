// 本机服务拥有设备上的运行记录。项目只能读取关联统计，预检不会触发采样、执行命令或改变服务。
// 这些计数来自本机私有记录和内存快照，不进入同步、模块快照或整机便携备份。
package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const projectImpactV1 = "local.project_impact.v1"

// projectServiceStats 只回显调用者已知的项目标识。重建数独立于运行状态，同一服务可同时运行和重建。
type projectServiceStats struct {
	ProjectID string `json:"project_id"`
	Total     int    `json:"total"`
	Running   int    `json:"running"`
	Unknown   int    `json:"unknown"`
	Building  int    `json:"building"`
}

// handleProjectImpact 按 ctx（请求上下文）、caller（宿主认证身份）和 arg（原生 JSON）返回统计字节。
// 仅接受内置项目模块的单项目请求。无权、标识为空、数据库读取或编码失败均返回错误，不发送部分结果。
func (m *Module) handleProjectImpact(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req struct {
		ID string `json:"project_id"`
	}
	if !ok || json.Unmarshal(raw, &req) != nil || req.ID == "" || req.ID != strings.TrimSpace(req.ID) {
		return nil, errors.New("请指定一个有效的关联项目")
	}
	stats, err := m.projectServiceStats(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(stats)
}

// projectServiceStats 用 ctx（context.Context）为 id（string，项目标识）查询本机服务，返回统计或查询错误。
// 单个只读语句取得关联和版本，不需要事务或写锁。先关闭游标，再读取采样缓存，避免占用单连接等待采样任务。
func (m *Module) projectServiceStats(ctx context.Context, id string) (projectServiceStats, error) {
	rows, err := m.st.db.QueryContext(ctx, "SELECT id,updated_at FROM local_services WHERE project_id=?", id)
	if err != nil {
		return projectServiceStats{}, err
	}
	defer rows.Close()
	versions := make(map[string]time.Time)
	for rows.Next() {
		var service string
		var updated time.Time
		if err := rows.Scan(&service, &updated); err != nil {
			return projectServiceStats{}, err
		}
		versions[service] = updated
	}
	if err := rows.Err(); err != nil {
		return projectServiceStats{}, err
	}
	if err := rows.Close(); err != nil {
		return projectServiceStats{}, err
	}
	out := projectServiceStats{ProjectID: id, Total: len(versions)}
	now := time.Now()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for service, updated := range versions {
		if _, busy := m.building.Load(service); busy {
			out.Building++
		}
		// 闲时每 30 秒采样。连续两个周期没有更新、时钟回拨或服务已改绑时，不沿用旧状态。
		// 过渡、失败或查不到进程也不能证明服务已经停止。
		snap := m.snaps[service]
		switch {
		case snap == nil || snap.ProjectID != id || !snap.UpdatedAt.Equal(updated) ||
			snap.CheckedAt.After(now) || now.Sub(snap.CheckedAt) > 2*idleSampleRate:
			out.Unknown++
		case snap.Status.State == StateRunning:
			out.Running++
		case snap.Status.State != StateStopped:
			out.Unknown++
		}
	}
	return out, nil
}
