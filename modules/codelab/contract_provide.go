// 源码阅读对外发布练习进度。项目目录属于可选输入，由本模块的独立端口读取。
package codelab

import (
	"context"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/codelab/contract"
)

// provideContracts 在 b（*broker.Broker）上发布学习活动，无返回值，声明缺失由宿主注册检查报告。
func (m *Module) provideContracts(b *broker.Broker) {
	_ = broker.Cap[tutorQuery, tutorText](tutorExcerptID).Provide(b, m.ID(), m.Manifest().MustCapability(tutorExcerptID), m.tutorExcerpt)
	_ = broker.Cap[traceQuery, traceReply](traceID).Provide(b, m.ID(), m.Manifest().MustCapability(traceID), m.tracePath)
	_ = contract.ActivityV1.Provide(b, m.ID(), m.Manifest().MustCapability(contract.ActivityV1.ID),
		// 接收上下文、调用者与空查询参数，返回完成时间列表及只读查询错误，无需写锁。
		func(_ context.Context, _ broker.Caller, _ contract.ActivityReq) (contract.Activity, error) {
			steps, err := m.Store.ListCodelabProgress("")
			if err != nil {
				return contract.Activity{}, err
			}
			out := contract.Activity{DoneAt: make([]int64, len(steps))}
			for i, p := range steps {
				out.DoneAt[i] = p.DoneAt
			}
			return out, nil
		})
}
