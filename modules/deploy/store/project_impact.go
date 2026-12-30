// 部署仓储只为回收预检提供数量，不读取主机或实例凭据，也不回调项目解析端口。
package deploystore

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// bindingKey 按连接池和项目标识隔离正在创建的实例。进程退出时没有未提交的创建调用，无需同步或备份。
type bindingKey struct {
	db      *sql.DB
	project string
}

// 所有共享同一连接池的部署仓储都要看到创建窗口。只对计数持锁，禁止持锁查询项目能力或访问数据库。
var pendingBindings = struct {
	sync.Mutex
	counts map[bindingKey]int
}{counts: make(map[bindingKey]int)}

// trackBinding 接收 project（稳定项目标识），返回本次创建的释放函数，无错误。
// 必须先登记再解析项目。项目进入回收后不再允许新建，预检可识别更早开始但尚未插入的关联。
func (s *Store) trackBinding(project string) func() {
	key := bindingKey{s.db, project}
	pendingBindings.Lock()
	pendingBindings.counts[key]++
	pendingBindings.Unlock()
	// 结束一次创建调用，无参数、返回值或错误。失败也清除计数，不能长期阻止项目清理。
	return func() {
		pendingBindings.Lock()
		defer pendingBindings.Unlock()
		pendingBindings.counts[key]--
		if pendingBindings.counts[key] == 0 {
			delete(pendingBindings.counts, key)
		}
	}
}

// ProjectImpact 接收 ctx（context.Context）和 project（项目标识），返回总实例数、上次运行数、状态待核对数及查询错误。
// 一条只读语句保证三个计数对应同一快照，不加写锁，不触发网络巡检。
func (s *Store) ProjectImpact(ctx context.Context, project string) (total, running, unknown int, err error) {
	pendingBindings.Lock()
	busy := pendingBindings.counts[bindingKey{s.db, project}] > 0
	pendingBindings.Unlock()
	if busy {
		return 0, 0, 0, errors.New("部署实例正在创建，请稍后重新核对")
	}
	// 机器缺席时旧的运行或停止结果都不足以代表当前资源状态。虚拟本机不进入机器目录，单独保留巡检结果。
	err = s.db.QueryRowContext(ctx, `SELECT count(*),
        count(CASE WHEN (trim(d.host_id)=?1 OR h.id IS NOT NULL) AND d.runtime_status='running' THEN 1 END),
        count(CASE WHEN (trim(d.host_id)<>?1 AND h.id IS NULL)
            OR coalesce(d.runtime_status,'') NOT IN ('running','stopped','failed') THEN 1 END)
        FROM deployments d LEFT JOIN hosts h ON h.id=d.host_id
        WHERE d.project_id=?2`, LocalHostID, project).Scan(&total, &running, &unknown)
	return
}
