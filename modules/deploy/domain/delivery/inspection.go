// 运行观察只描述当前设备采集的证据。配置保存、发布成功或平台计划均不能代替一次实际巡检。
package delivery

import "time"

// InspectionLifetime 与发布预检共用五分钟时效。过期仅保留观察时间，禁止继续声称服务可用。
const InspectionLifetime = 5 * time.Minute

// Inspection 是单次实例采样。健康与运行状态分别计时，常规巡检不会向用户配置的服务发起额外请求。
type Inspection struct {
	// 只保留最近一次中断和明确停服的时间，手动检查即使被下一次定时巡检覆盖也能否决旧许可。
	// 不保存命令内容或历史列表，目标配置改变时由仓储丢弃整份观察。
	UnitState     string
	interruptedAt time.Time
	stoppedAt     time.Time
	Started       time.Time
	Status        string
	Reachable     bool
	Pointer       string
	Health        string
	HealthAt      time.Time
}

// MergeInspection 接收 prior（同一目标上次采样）和 next（新采样），返回最新结果及是否接纳本次记录，无错误。
// 以采样开始时间排序，慢请求不能覆盖后发结果。离线、进程状态变化或版本指向变化立即撤销旧的探活证明。
func MergeInspection(prior, next Inspection) (Inspection, bool) {
	if next.Started.IsZero() || !next.Started.After(prior.Started) {
		return prior, false
	}
	// 控制端口可能来自可选组件。只接受协议里的状态，禁止把非预期错误文本透传给项目统计。
	switch next.Status {
	case "running", "failed", "stopped":
	default:
		next.Status = "unknown"
	}
	switch next.Health {
	case "", "passed", "failed", "invalid", "disabled", "unknown":
	default:
		next.Health = "unknown"
	}
	if next.Pointer != "matched" && next.Pointer != "drift" {
		next.Pointer = ""
	}
	if !next.Reachable || next.UnitState != "enabled" && next.UnitState != "disabled" {
		next.UnitState = ""
	}
	if !next.Reachable {
		next.Status, next.Pointer, next.Health, next.HealthAt = "unknown", "", "", time.Time{}
	} else if next.Health == "" && prior.Reachable && prior.Status == next.Status && prior.Pointer == next.Pointer {
		next.Health, next.HealthAt = prior.Health, prior.HealthAt
	}
	// 中间出现正常运行、离线、未知、指向不符或无法核实自启时，前后两次失败不能拼接。
	// 运行到运行的常规刷新不改变预览边界。停服与禁用独立保留，后续重新运行也不恢复旧意图。
	next.interruptedAt, next.stoppedAt = prior.interruptedAt, prior.stoppedAt
	if next.Status == "stopped" || next.UnitState == "disabled" {
		next.stoppedAt = next.Started
	}
	if next.Pointer != "matched" || next.UnitState != "enabled" || next.Status == "unknown" ||
		next.Status == "stopped" || next.Status == "running" && prior.Status == "failed" {
		next.interruptedAt = next.Started
	}
	return next, true
}

// RecentInspection 接收 now（本机当前时间）和 at（证据采样时间），返回证据是否仍然有效，无错误。
// 时钟回拨后未来的时间戳不能无限延长有效期，过期证据也不能被当成一次新的失败。
func RecentInspection(now, at time.Time) bool {
	return !at.IsZero() && !at.After(now) && now.Sub(at) < InspectionLifetime
}

// RuntimeSignal 是项目部署面板可见的最小投影。没有凭据、原始错误、探测地址、文件路径或日志输出。
type RuntimeSignal struct {
	// 中断、撤权与单元启用证据仅供本机恢复决策，不进入概览、同步与模块备份。
	StoppedAt     time.Time  `json:"-"`
	UnitState     string     `json:"-"`
	InterruptedAt time.Time  `json:"-"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
	Status        string     `json:"status,omitempty"`
	Reachable     bool       `json:"reachable"`
	Pointer       string     `json:"pointer,omitempty"`
	Health        string     `json:"health,omitempty"`
	HealthAt      *time.Time `json:"health_at,omitempty"`
	Failed        int        `json:"failed"`
	Unverified    int        `json:"unverified"`
}

// Signal 接收 now（设备时间），按证据时效投影实例状态和健康检查结果，返回可公开的摘要，无错误。
// 指向只说明是否匹配已确认的版本目录，不能承诺进程使用了同一批代码。
func (i Inspection) Signal(now time.Time) RuntimeSignal {
	// 过期采样不能用作启动依据，历史停服与中断仍可阻止尚未过期的设备授权继续执行。
	signal := RuntimeSignal{InterruptedAt: i.interruptedAt, StoppedAt: i.stoppedAt}
	if i.Started.IsZero() {
		return signal
	}
	signal.CheckedAt = &i.Started
	if !RecentInspection(now, i.Started) {
		return signal
	}
	signal.Reachable = i.Reachable
	signal.Status = i.Status
	signal.UnitState = i.UnitState
	signal.Pointer = i.Pointer
	if !i.HealthAt.IsZero() {
		signal.HealthAt = &i.HealthAt
		if RecentInspection(now, i.HealthAt) {
			signal.Health = i.Health
		}
	}
	return signal
}

// CurrentStatus 接收 now（time.Time，概览时刻）与 offlineAt（*time.Time，主机最近一次检查为离线时的采样时间）。
// 返回本次可确认的进程状态，无错误。与浏览器按同一毫秒比较，离线优先。入口探活失败不代表进程已经停止。
func (s RuntimeSignal) CurrentStatus(now time.Time, offlineAt *time.Time) string {
	if s.CheckedAt == nil || !s.Reachable || !RecentInspection(now, *s.CheckedAt) {
		return "unknown"
	}
	if offlineAt != nil && RecentInspection(now, *offlineAt) && offlineAt.UnixMilli() >= s.CheckedAt.UnixMilli() {
		return "unknown"
	}
	switch s.Status {
	case "running", "stopped", "failed":
		return s.Status
	default:
		return "unknown"
	}
}
