// 学习模块向宿主登记通用服务和公开能力，外部业务数据只通过协议获取。
package practice

import (
	"context"
	"dashbord/modules/practice/infrastructure"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
)

const capNotesCreateV1 = "notes.create.v1"

type noteCreateReq struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown,omitempty"`
}

type createdNote struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

var capNotesCreate = broker.Cap[noteCreateReq, createdNote](capNotesCreateV1)

var _ host.Registrar = (*Module)(nil)

// capCodeRunner is the host capability gating local code execution (server profile).
const capCodeRunner = "practice.run"

// Register 接收宿主上下文 h，绑定事件、模型、代理、代码运行权限及跨模块能力。服务缺失时保留手动入口，正常返回空错误。
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
		m.Tutor = infrastructure.HostTutor{Service: svc}
		m.Speech = infrastructure.HostSpeech{Service: svc}
	}
	if caps := h.Capabilities(); caps != nil {
		// Running code on a server needs the host's practice.run capability.
		RunGuard = func() error { return caps.Check(capCodeRunner) }
	}
	capNotesCreate.Consume(h.Broker(), m.ID())
	sourceTrace.Consume(h.Broker(), m.ID())
	// 注册可选只读依赖，不在启动、同步或恢复时读取真实项目。
	cacheProjects.Consume(h.Broker(), m.ID())
	cacheTasks.Consume(h.Broker(), m.ID())
	bookMarks.Consume(h.Broker(), m.ID())
	articleMarks.Consume(h.Broker(), m.ID())
	collectMarks.Consume(h.Broker(), m.ID())
	// 单独声明导师用途，旧版定位能力可用并不代表用户能够对外发送选文。
	bookPassage.Consume(h.Broker(), m.ID())
	articlePassage.Consume(h.Broker(), m.ID())
	savedPassage.Consume(h.Broker(), m.ID())
	for _, name := range []string{"notes", "projects", "codelab"} {
		broker.Cap[passageQuery, passageText](name+".tutor_excerpt.v1").Consume(h.Broker(), m.ID())
	}
	if m.Events != nil {
		for _, eventType := range passageEvents {
			m.Events.Subscribe(eventType, m.ID(), m.onPassageChange)
		}
	}
	sourceActivity.Consume(h.Broker(), m.ID())
	m.RegisterCapabilities(h.Broker())
	if m.ctx != nil {
		// 无参数，返回当前学习模块启用状态。宿主开关由组合根维护，不读取其他模块数据。
		enabled := func() bool { return h.ModuleEnabled(m.ID()) }
		// 宿主托管的无参周期任务，无返回值。错误在循环中处理，关闭模块时停止。
		h.Go("practice.reports", func() { m.runReports(enabled) })
		// 无参后台循环按检查点补齐用户确认的历史周期，错误留给任务中心核对，模块关闭即退出。
		h.Go("practice.report-batches", func() { m.runBatches(enabled) })
		// 无参循环独立处理已授权的文本检查点，关闭时退出。失败保留进度，等待使用者核对并重试。
		h.Go("practice.chapters", func() { m.runChapters(enabled) })
		// 无参后台执行器仅调度本进程已经逐次授权的请求，退出或重启都不能恢复旧许可。
		h.Go("practice.tutor-queue", func() { m.runTutorQueue(enabled) })
	}
	// 后台工作由宿主托管，注册前不访问表；没有通知能力的发行版无需轮询。
	if m.NotifyAdviceV1 != nil && m.AdviceAvailable != nil && m.ctx != nil {
		h.Go("practice.advice", m.runAdvice)
	}
	return nil
}

// createNote saves md as a new top-level note through notes.create.v1.
func (m *Module) createNote(ctx context.Context, title, md string) (createdNote, error) {
	return capNotesCreate.Invoke(ctx, m.Broker, m.ID(), noteCreateReq{Title: title, Markdown: md})
}

// capabilityUnavailable 接收能力调用错误 err，返回是否因模块停用或未安装而需要降级。其他错误交给调用方处理。
func capabilityUnavailable(err error) bool {
	return errors.Is(err, module.ErrModuleDisabled) || broker.IsUnavailable(err)
}
