// 阅读标记批量登记分两步，先在写锁外核验原件，再在学习模块的事务中复查资料并追加独立修订。
package application

import "dashbord/modules/practice/domain"

// MarksRecorded 接收资料仓储与待写入首版列表，返回是否属于整批重试及重复位置或存储错误。
// 只读预检允许过期，提交阶段须使用同一写事务重新调用以覆盖并发登记。
func MarksRecorded(repo MaterialRepository, rows []domain.MaterialRevision) (bool, error) {
	history, err := repo.MaterialRevisions("")
	if err != nil {
		return false, err
	}
	return domain.CheckMarkBatch(rows, history)
}

// RegisterMarks 接收事务仓储和已经核验的首版修订，返回本次新增量或出站登记错误。任一失败由外层整批回滚。
func RegisterMarks(repo MaterialRepository, rows []domain.MaterialRevision) (int, error) {
	if done, err := MarksRecorded(repo, rows); err != nil || done {
		return 0, err
	}
	for _, r := range rows {
		if err := repo.AppendMaterial(r); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}
