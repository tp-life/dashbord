// FRP 仅管理自己创建的本机 frpc 单元。按 local.*.v1 协议定义消息，服务列表及运行状态仍归本机服务模块。
package frp

import "github.com/tp-life/workbench/broker"

const (
	localLaunchd = "launchd"
	localSystemd = "systemd"
)

// ServiceRef 指向系统中的既有单元，名称与作用域决定目标，不含其他服务配置。
type ServiceRef struct {
	Kind  string `json:"kind"`
	Scope string `json:"scope,omitempty"`
	Ref   string `json:"ref"`
}

// UnitStatus 仅传递进程状态和访问失败原因。运行态不写入 FRP 配置、同步或备份。
type UnitStatus struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// unitAction 描述单次本机启停请求，动作失败由调用方展示，不自动重试。
type unitAction struct {
	ServiceRef
	Action string `json:"action"`
}

// UnitRegistration 只用于登记 FRP 在当前设备的配置和日志位置，不含远端凭据。
type UnitRegistration struct {
	ServiceRef
	Name        string   `json:"name"`
	GroupName   string   `json:"group_name,omitempty"`
	ConfigPaths []string `json:"config_paths,omitempty"`
	Notes       string   `json:"notes,omitempty"`
	LogPath     string   `json:"log_path,omitempty"`
}

// 登记与撤回只关心是否成功，忽略本机服务的内部标识和计数。
var (
	unitStatusV1     = broker.Cap[ServiceRef, UnitStatus]("local.ref_status.v1")
	unitControlV1    = broker.Cap[unitAction, UnitStatus]("local.control_ref.v1")
	unitRegisterV1   = broker.Cap[UnitRegistration, struct{}]("local.register.v1")
	unitUnregisterV1 = broker.Cap[ServiceRef, struct{}]("local.unregister.v1")
)
