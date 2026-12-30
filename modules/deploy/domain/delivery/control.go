// 手工控制和后台恢复使用不同的动作范围。明确区分服务启停、开机策略和静态代理重载。
package delivery

// ControlAllowed 接收 mode（托管方式）和 action（用户选择的动作），返回实例是否支持该动作，无错误。
// 启停面板只开放明确的进程动作，静态目录没有独立进程，不能把启动解释成整台主机的代理重载。
func ControlAllowed(mode, action string) bool {
	switch mode {
	case "process", "systemd", "docker", "legacy":
		return action == "start" || action == "stop" || action == "restart"
	default:
		return false
	}
}
