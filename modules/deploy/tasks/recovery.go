// 自动恢复先占用本进程的发布受理窗口，避免排队批次和直接执行同时操作同一实例。
package tasks

import (
	"slices"

	"dashbord/modules/deploy/deployer"
)

// ReserveRecovery 接收 id（实例标识），返回必须调用一次的释放函数或执行冲突错误。
// 持有受理锁时只读内存任务，先检查已排队目标，再占用引擎并登记标识，整个过程不访问网络和数据库。
func (m *DeployManager) ReserveRecovery(id string) (func(), error) {
	m.admission.Lock()
	defer m.admission.Unlock()
	if id == "" || m.deployer == nil || m.recovering[id] {
		return nil, deployer.ErrDeploymentBusy
	}
	for _, job := range m.List(false) {
		if job.Status == "running" && (job.DeploymentID == id || slices.Contains(job.DeploymentIDs, id)) {
			return nil, deployer.ErrDeploymentBusy
		}
	}
	release, err := m.deployer.ReserveRecovery(id)
	if err != nil {
		return nil, err
	}
	if m.recovering == nil {
		m.recovering = make(map[string]bool)
	}
	m.recovering[id] = true
	// 无参清理函数，无返回值和错误。先释放引擎再允许新发布登记，避免任务受理后碰到旧锁。
	return func() {
		m.admission.Lock()
		defer m.admission.Unlock()
		release()
		delete(m.recovering, id)
	}, nil
}
