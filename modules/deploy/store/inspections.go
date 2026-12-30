// 巡检与发布回执都属于部署模块。只缓存每个实例最后一份观察，不进入同步、模块备份或凭据载荷。
package deploystore

import (
	"context"
	"sync"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
)

// inspectionEntry 记录采样时的目标与配置版本，同步恢复按当前设备重新生成配置版本，即使快照内容相同也不复用旧结果。
type inspectionEntry struct {
	project, host, address, version string
	route                           deploymodel.InspectionRoute
	revision                        time.Time
	sample                          delivery.Inspection
}

// matches 接收 d（当前实例），返回缓存是否仍对应同一目标及配置，无错误。
func (e inspectionEntry) matches(d Deployment) bool {
	return e.project == d.ProjectID && e.host == d.HostID && e.address == d.HostAddress && e.route == d.ProbeRoute && e.version == d.CurrentRelease && e.revision.Equal(d.UpdatedAt)
}

// inspectionCache 由仓储实例独占。锁只覆盖短条件写入和内存访问，不跨 SSH、HTTP 或其他模块调用。
type inspectionCache struct {
	mu            sync.Mutex
	entries       map[string]inspectionEntry
	interruptions map[string]time.Time
}

// interruptHost 接收 id（主机标识）和 at（离线或重启的本机登记时间），无返回值和错误。
// 主机单独巡检不会逐个更新实例。留下本机时间边界，阻止慢请求晚到或主机重新在线后沿用旧探活。
func (c *inspectionCache) interruptHost(id string, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.interruptions == nil {
		c.interruptions = make(map[string]time.Time)
	}
	if at.After(c.interruptions[id]) {
		c.interruptions[id] = at
	}
}

// RecordInspection 接收 d（采样前实例）、sample（运行证据）和 message（既有状态说明），返回条件写入错误。
// 检查开始后若实例已发布、编辑或删除，旧结果不得覆盖新实例。只写本机运行列，不推进草稿版本、不触发出站。
func (s *Store) RecordInspection(d Deployment, sample delivery.Inspection, message string) error {
	done, err := s.BeginDeploymentOperation()
	if err != nil {
		return err
	}
	defer done()
	cache := &s.inspections
	cache.mu.Lock()
	defer cache.mu.Unlock()
	// 断线前发出的请求即使此刻成功，也不能证明重新上线后的服务状态。离线样本仍按开始次序合并。
	cutoff := cache.interruptions[d.HostID]
	if sample.Reachable && !sample.Started.After(cutoff) {
		return ErrDeploymentChanged
	}
	var prior delivery.Inspection
	if entry, ok := cache.entries[d.ID]; ok && entry.matches(d) {
		prior = entry.sample
		if !prior.Started.After(cutoff) {
			prior.Health, prior.HealthAt = "", time.Time{}
		}
	}
	next, ok := delivery.MergeInspection(prior, sample)
	if !ok {
		return ErrDeploymentChanged
	}
	// SQLite 单条更新原子校验目标。并发写入仅在此语句内占用数据库，不在持锁时重读外部项目。
	result, err := s.db.Exec(`UPDATE deployments SET runtime_status=?,last_status_msg=?
 WHERE id=? AND project_id=? AND host_id=? AND updated_at=? AND current_release=?
 AND (host_id=? OR EXISTS(SELECT 1 FROM hosts WHERE id=deployments.host_id AND host=?
 AND port=? AND username=? AND jump_host_id=? AND via_proxy=?))`,
		next.Status, message, d.ID, d.ProjectID, d.HostID, d.UpdatedAt, d.CurrentRelease, LocalHostID, d.HostAddress,
		d.ProbeRoute.Port, d.ProbeRoute.Username, d.ProbeRoute.JumpHostID, boolToInt(d.ProbeRoute.ViaProxy))
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return ErrDeploymentChanged
	}
	if cache.entries == nil {
		cache.entries = make(map[string]inspectionEntry)
	}
	cache.entries[d.ID] = inspectionEntry{project: d.ProjectID, host: d.HostID, address: d.HostAddress, route: d.ProbeRoute, revision: d.UpdatedAt, version: d.CurrentRelease, sample: next}
	return nil
}

// RuntimeSignals 接收 ctx（请求上下文）、deps（已授权的全部实例）与 now（本机当前时间），返回按实例索引的观测结果或读取错误。
// 聚合过去 24 小时本机失败及待核实回执，不读取日志和密文。只执行一次只读查询，不在遍历游标时获取缓存锁。
func (s *Store) RuntimeSignals(ctx context.Context, deps []Deployment, now time.Time) (map[string]delivery.RuntimeSignal, error) {
	out := make(map[string]delivery.RuntimeSignal, len(deps))
	cache := &s.inspections
	cache.mu.Lock()
	for _, d := range deps {
		var signal delivery.RuntimeSignal
		cutoff := cache.interruptions[d.HostID]
		if e, ok := cache.entries[d.ID]; ok && e.matches(d) && !d.HostMissing {
			signal = e.sample.Signal(now)
			// 当前状态被其他写入覆盖或主机中断时不提供正向证据。撤权时间仍属于同一实例，不能跟着清掉。
			if e.sample.Status != d.RuntimeStatus || e.sample.Reachable && !e.sample.Started.After(cutoff) {
				signal = delivery.RuntimeSignal{InterruptedAt: signal.InterruptedAt, StoppedAt: signal.StoppedAt}
			}
		}
		if cutoff.After(signal.InterruptedAt) {
			signal.InterruptedAt = cutoff
		}
		out[d.ID] = signal
	}
	// 最长恢复许可为八小时，超过该时长的中断不再影响任何有效许可或五分钟观测，按读取周期回收。
	for id, at := range cache.interruptions {
		if now.Sub(at) > 8*time.Hour {
			delete(cache.interruptions, id)
		}
	}
	// 只淘汰已经过期且未出现在本轮列表中的采样，避免新建实例与并发读取交错导致刚写入的结果被清空。
	for id, e := range cache.entries {
		if _, exists := out[id]; !exists && !delivery.RecentInspection(now, e.sample.Started) {
			delete(cache.entries, id)
		}
	}
	cache.mu.Unlock()
	if len(out) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT deployment_id, SUM(status='failed'), SUM(status='unverified')
 FROM releases WHERE status IN ('failed','unverified') AND finished_at>=? AND finished_at<=? GROUP BY deployment_id`, now.Add(-24*time.Hour), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var failed, uncertain int
		if err := rows.Scan(&id, &failed, &uncertain); err != nil {
			return nil, err
		}
		if signal, ok := out[id]; ok {
			signal.Failed, signal.Unverified = failed, uncertain
			out[id] = signal
		}
	}
	return out, rows.Err()
}
