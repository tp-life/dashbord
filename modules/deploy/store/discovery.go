// 部署的全局搜索与区间统计仅在所有者仓储读取。无需关联项目表，失效项目引用不影响主机和实例的独立查询。
package deploystore

import (
	"context"
	"errors"
	"strings"
	"time"

	"dashbord/modules/deploy/records"
)

// SearchTargets 接收 ctx（context.Context）、term（关键词）、limit（最多 25 条）和 includeAddress（地址权限）。
// 返回主机优先、同类按最近更新排序的摘要。参数、查询、扫描或上下文错误时不返回部分结果。
func (s *Store) SearchTargets(ctx context.Context, term string, limit int, includeAddress bool) ([]records.TargetSummary, error) {
	if limit < 1 || limit > 25 {
		return nil, errors.New("部署检索条数无效")
	}
	// 先投影再匹配。助手既不能拿到主机地址，也不能通过逐个试探地址判断是否存在该主机。
	// 两类目标共享一条只读语句的一致快照，不开启写事务或持有额外锁。单连接宿主无需嵌套查询。
	rows, err := s.db.QueryContext(ctx, `
WITH targets(priority,kind,id,title,group_name,address,service,status,updated_at) AS (
 SELECT 0,'host',id,name,group_name,CASE WHEN ? THEN host ELSE '' END,'',status,updated_at FROM hosts
 UNION ALL
 SELECT 1,'deployment',id,coalesce(nullif(trim(instance_name),''),nullif(trim(service_name),''),id),
        '','',service_name,runtime_status,updated_at FROM deployments
)
SELECT kind,id,title,group_name,address,service,status,updated_at FROM targets
 WHERE instr(lower(title),?2)>0 OR instr(lower(group_name),?2)>0
    OR instr(lower(address),?2)>0 OR instr(lower(service),?2)>0
 ORDER BY priority,updated_at DESC,id LIMIT ?3`, includeAddress, strings.ToLower(strings.TrimSpace(term)), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]records.TargetSummary, 0, limit)
	for rows.Next() {
		var hit records.TargetSummary
		if err := rows.Scan(&hit.Kind, &hit.ID, &hit.Title, &hit.Group, &hit.Address, &hit.Service, &hit.Status, &hit.Updated); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	return out, rows.Err()
}

// CountActiveDeployments 接收 ctx（context.Context）、from 与 to（time.Time），返回区间活跃实例数或读取错误。
// 一条只读聚合允许并发发布，无需事务或外部锁。沿用写入时的 UTC 时间绑定，避免字符串日期的分隔符影响边界判断。
func (s *Store) CountActiveDeployments(ctx context.Context, from, to time.Time) (int, error) {
	if !from.Before(to) {
		return 0, errors.New("部署统计区间无效")
	}
	var count int
	// 只计最近部署落入左闭右开区间的实例。未部署的空值和重复发布历史都不会额外计数。
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deployments WHERE last_deployed_at>=? AND last_deployed_at<?`, from.UTC(), to.UTC()).Scan(&count)
	return count, err
}
