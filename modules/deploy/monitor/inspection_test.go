// 手动巡检使用纯内存的读写端口模拟探活期间换跳板，不拨号或创建本机记录。
package monitor

import (
	"errors"
	"testing"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// inspectionSink 记录写入次数，未列出的端口在本场景中不得调用。
type inspectionSink struct {
	records.Records
	host   deploymodel.Host
	writes int
}

// GetHost 接收主机标识字符串，返回采样结束时的完整连接快照，无错误。
func (s *inspectionSink) GetHost(string) (*deploymodel.Host, error) {
	return &s.host, nil
}

// RecordInspection 接收实例、运行证据及状态说明，仅统计到达底层的写入次数，始终返回空错误。
func (s *inspectionSink) RecordInspection(deploymodel.Deployment, delivery.Inspection, string) error {
	s.writes++
	return nil
}

// TestManualInspectionRoute 接收 t（测试环境），无返回值。跳板换端口后，成功与失败两种迟到证据均须丢弃。
func TestManualInspectionRoute(t *testing.T) {
	hop := &deploymodel.Host{ID: "hop", Port: 22}
	s := &inspectionSink{host: deploymodel.Host{ID: "target", JumpHostID: hop.ID, JumpChain: []*deploymodel.Host{hop}}}
	guard := manualInspection{Records: s, route: s.host.InspectionKey()}
	d := deploymodel.Deployment{HostID: s.host.ID}
	if err := guard.RecordInspection(d, delivery.Inspection{Reachable: true}, ""); err != nil || s.writes != 1 {
		t.Fatal("未接受相同路径的证据", err)
	}
	hop.Port = 2222
	for _, reachable := range []bool{true, false} {
		if err := guard.RecordInspection(d, delivery.Inspection{Reachable: reachable}, ""); !errors.Is(err, delivery.ErrTargetChanged) || s.writes != 1 {
			t.Fatal("旧路径的证据被写入新目标", err)
		}
	}
}
