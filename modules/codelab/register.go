// 源码阅读模块通过宿主公开能力解析项目与笔记，不直接访问其他模块的数据。
package codelab

import (
	"context"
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

// capFileBrowser 表示读取当前宿主文件系统的权限。
const capFileBrowser = "deploy.fs"

var _ host.Registrar = (*Module)(nil)

// Register 接收 h（host.Context），接入事件、AI、总线和文件权限。返回注册结果，项目能力在用户导入时才动态解析。
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	// 宿主在请求进入时检查模块状态。跨越 Git 读取的操作还要按最新状态判断，
	// 不能把注册时的开关值保存为长期许可。未配置注册表时沿用内核的默认行为。
	features, caps := h.Features(), h.Capabilities()
	m.hostAllowsLocal = func() bool { return features.Enabled(m.ID()) && caps.Available(capFileBrowser) }
	capNotesCreate.Consume(h.Broker(), m.ID())
	h.Broker().DeclareConsumer(m.ID(), projectCheckoutsV1)
	m.RegisterCapabilities(h.Broker())
	return nil
}

// createNote saves md as a new top-level note through notes.create.v1.
func (m *Module) createNote(ctx context.Context, title, md string) (createdNote, error) {
	return capNotesCreate.Invoke(ctx, m.Broker, m.ID(), noteCreateReq{Title: title, Markdown: md})
}

// noteUnavailable reports whether a failed note save means notes is switched off or not installed.
func noteUnavailable(err error) bool {
	return errors.Is(err, module.ErrModuleDisabled) || broker.IsUnavailable(err)
}
