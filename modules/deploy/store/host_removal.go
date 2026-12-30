// 主机和部署实例由同一模块管理，但分别通过 hosts 和 projects 同步。
// 删除主机绝不能顺带删除实例、发布历史或改写其他主机的跳板配置。
package deploystore

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// DeleteHost 接收 id（string，主机标识），返回引用冲突、事务或同步登记错误。
// 只有本机用户主动删除才通知订阅者并登记主机墓碑。实例生命周期和清理远端资源需要单独确认。
func (s *Store) DeleteHost(id string) error {
	err := s.removeHost(id, removeLocal)
	// 业务删除成功后即使账本暂时不可用，订阅者也应获知本机事实。启动补登只重试同步，不重复发布事件。
	if err == nil || errors.Is(err, ErrRemovalPending) {
		s.onHostDeleted(id)
	}
	return err
}

// removalOrigin 区分主动移除、远端重放和本机冲突选择，避免用同一布尔值混淆发布与级联权限。
type removalOrigin uint8

const (
	removeLocal removalOrigin = iota
	removeRemote
	removeConflict
)

// SyncDeleteHost 接收 id（string，远端主机墓碑标识），返回事务错误。重复合入没有副作用。
// 其他设备可能没有启用项目同步，也可能不知道本机新增的跳板引用。保留原标识，目标恢复时自动重新解析。
func (s *Store) SyncDeleteHost(id string) error { return s.removeHost(id, removeRemote) }

// removeHost 接收 id（主机标识）和 origin（removalOrigin，删除来源），返回删除冲突、未找到或读写错误。
// SQLite 首条写语句同时复核本机依赖并获取写锁，避免先查空再删除之间插入新实例。事务内不调用事件或外部端口。
func (s *Store) removeHost(id string, origin removalOrigin) error {
	if strings.TrimSpace(id) == "" || IsLocalHostID(id) {
		return errors.New("需要有效的远端机器标识")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`DELETE FROM hosts WHERE id=?1 AND (?2 OR (
        NOT EXISTS (SELECT 1 FROM deployments WHERE host_id=?1)
        AND NOT EXISTS (SELECT 1 FROM hosts WHERE jump_host_id=?1 AND id<>?1)
    ))`, id, origin != removeLocal)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if origin == removeLocal && n == 0 {
		// 只对仍存在的目标报告引用冲突。不能把查询错误当成没有关联，或在失败时继续清理路径。
		var instances, jumps int
		err = tx.QueryRow(`SELECT (SELECT count(*) FROM deployments WHERE host_id=?1),
            (SELECT count(*) FROM hosts WHERE jump_host_id=?1 AND id<>?1) FROM hosts WHERE id=?1`, id).Scan(&instances, &jumps)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("机器仍关联 %d 个部署实例，另有 %d 台机器通过它连接。请先处理部署绑定和跳板配置", instances, jumps)
	}
	// 本机覆盖路径不随主机备份，远端墓碑没有权限删除。仅本机明确移除档案时同步清理本机覆盖。
	if origin == removeRemote {
		return tx.Commit()
	}
	if origin == removeConflict {
		return s.commitRemoval(tx, "host", id)
	}
	if _, err = tx.Exec("DELETE FROM host_local_overrides WHERE host_id=?", id); err != nil {
		return err
	}
	return s.commitRemoval(tx, "host", id)
}
