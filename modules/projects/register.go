// 项目模块在自己的表完成迁移后修复历史配置，再注册能力与同步事件。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
)

var _ host.Registrar = (*Module)(nil)

// Register 接收 h（宿主上下文），注册事件与能力，返回注册错误。目录探测通过 deploy.detect_project.v1 原生消息委托。
func (m *Module) Register(h host.Context) error {
	// 先修复旧版环境变量和脚本，再允许补登、导出或交互式访问。每页事务独立提交，
	// 失败时停止注册，下次启动重试，防止把不可读的旧配置作为空值发送给其他设备。
	if err := RepairLegacyConfig(m.st.db, m.st.wb.Cipher()); err != nil {
		return err
	}
	m.Events = h.Bus()
	// 入口中间件只核对请求开始时的权限。Git 和磁盘读取可能跨越模块停用，
	// 因此保留宿主注册表的实时查询入口，交付正文及启动外部程序时再次核对。
	features, caps := h.Features(), h.Capabilities()
	m.hostAllows = func(capability string) bool { return features.Enabled(m.ID()) && caps.Available(capability) }
	if m.Events != nil {
		if m.st.publish == nil {
			m.st.SetPublisher(m.Events.Publish)
		}
		// 回调接收 ev（events.Event，宿主刷新通知），无返回值或错误。注册时挂接一次，停用和重启不叠加监听。
		// 只投递合并信号，不在同步线程读库或调用能力，也不从事件正文推断任务结束或时间块归属。
		m.Events.Tap(func(ev events.Event) {
			// 两个通道可独立到达。仅同步刷新需要补查，本机排程已有唤醒，释放后的日程通知不能触发回环。
			if ev.Source == "sync" && (ev.Type == TypeProjectsChanged || ev.Type == TypeScheduleChanged) {
				m.wakeSchedule()
			}
		})
	}
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.ProxyResolver = h.ProxyResolver()
	m.Broker = h.Broker()
	if m.Detect == nil {
		m.Detect = m.detectDir
	}
	if m.DetectPath == nil {
		m.DetectPath = m.detectPath
	}
	// 在处理远端写入之前分别恢复解绑、删除与回收登记。任一类失败也要尝试另一类，防止一次故障阻塞无关待办。
	m.syncPaused = errors.Join(m.st.RecoverAccountUnlinks(), m.st.RecoverRemovals(), m.st.recoverRecycles()) != nil
	if m.syncPaused {
		log.Print("项目变更登记恢复失败，本次启动暂停项目同步，请检查数据库后重启")
	}
	// 视图走独立偏好通道。补登失败保留标记，由偏好导出拒绝不完整快照，其他项目数据仍可用。
	if err := m.st.recoverViewChanges(); err != nil {
		log.Print("项目视图的同步登记待恢复，请在已保存视图中重试登记")
	}
	// 单独重试键位待办，避免一项偏好异常阻塞其他类别的本机登记恢复。
	if err := m.st.recoverShortcuts(); err != nil {
		log.Print("项目快捷键同步登记待恢复，请在快捷键设置中重试")
	}
	// 只恢复上次未确认的显示选项，禁止在模块启动时自动套用或重新提交业务操作。
	if err := m.st.recoverOptions(displayGroup); err != nil {
		log.Print("项目显示设置同步登记待恢复，请在功能预设中重试")
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}

// detectDir 按 dir（string，本机目录）返回服务类型和命令。识别模块缺席或拒绝时保留手工配置。
func (m *Module) detectDir(dir string) (string, string) {
	d, err := m.detect(dir, true)
	if err != nil {
		return "", ""
	}
	return d.ServiceType, d.BuildCommand
}

// detectPath 接收文件或目录 p（string），返回本地识别结果，缺少提供方或路径不可读时返回错误。
func (m *Module) detectPath(p string) (LocalDetectInfo, error) { return m.detect(p, false) }

// detect 发送路径 p（string）和目录快速模式 dirOnly（bool），返回本模块的本地消息或能力错误。
// 不使用提供方的 Go 类型，发行版裁剪部署后仍能独立编译和导入项目。
func (m *Module) detect(p string, dirOnly bool) (LocalDetectInfo, error) {
	var info LocalDetectInfo
	if m.Broker == nil {
		return info, broker.ErrCapabilityUnavailable
	}
	raw, err := json.Marshal(map[string]any{"path": p, "dir_only": dirOnly})
	if err != nil {
		return info, err
	}
	res, err := m.Broker.CallLocal(context.Background(), broker.BuiltinCaller(m.ID()), "deploy.detect_project.v1", json.RawMessage(raw))
	if err != nil {
		return info, err
	}
	data, ok := res.([]byte)
	if !ok {
		return info, errors.New("本机项目探测响应格式异常")
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return LocalDetectInfo{}, err
	}
	return info, nil
}
