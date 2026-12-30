// 恢复占用与发布受理的互斥只需内存任务，无需连接数据库和实际目标。
package tasks

import (
	"errors"
	"testing"

	"dashbord/modules/deploy/deployer"
)

// TestRecoveryAdmission 接收 t（测试上下文），无返回值。已排队批次被越过、受理冲突写入回执或释放失败时报错。
func TestRecoveryAdmission(t *testing.T) {
	m := NewDeployManager(nil, &deployer.Engine{})
	job := &deployTask{id: "batch", deploymentIDs: []string{"one", "two"}, status: "running"}
	m.tasks[job.id] = job
	if _, err := m.ReserveRecovery("two"); !errors.Is(err, deployer.ErrDeploymentBusy) {
		t.Fatal("越过排队中的目标", err)
	}
	delete(m.tasks, job.id)
	done, err := m.ReserveRecovery("two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.admit(DeployTaskRequest{}, job); !errors.Is(err, deployer.ErrDeploymentBusy) {
		t.Fatal("恢复中受理了批次", err)
	}
	if _, err = m.deployer.ReserveRecovery("two"); !errors.Is(err, deployer.ErrDeploymentBusy) {
		t.Fatal("执行锁未共用", err)
	}
	done()
	next, err := m.ReserveRecovery("two")
	if err != nil {
		t.Fatal(err)
	}
	next()
}
