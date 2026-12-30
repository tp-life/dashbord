// 交付预检只对已有证据分级。没有受权取得的实测数据不能推断为成功，未获得人工确认时不得放行警告。
package delivery

import "errors"

// Finding 为一条可公开的预检结论。正文只用固定描述，不携带命令、地址、凭据和文件内容。
type Finding struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// Evidence 是单台实例的只读证据，采样和数据获取由调用方完成。状态过期时各指标按未知处理。
type Evidence struct {
	Risk                                                                                string
	HasVersion, HealthConfigured, Fresh, Online, NeedsDocker, NeedsCaddy, Docker, Caddy bool
	DiskPercent                                                                         float64
}

// Findings 接收者为一台实例的证据，无其他参数。返回分级结论或阻断执行的硬错误。
// 磁盘百分比针对主机巡检分区，不能据此保证目标目录空间充足，剩余容量必须由操作者单独核对。
func (e Evidence) Findings() ([]Finding, error) {
	if e.Fresh && e.Online && e.DiskPercent == 100 {
		return nil, errors.New("最近主机巡检显示磁盘已满，请核实空间后重新预览")
	}
	var items []Finding
	// 新版或外部数据中的未知风险不能按低风险处理，只有明确标记的开发和测试环境免除此项警告。
	switch e.Risk {
	case "development", "test":
	case "production", "staging":
		items = append(items, Finding{"warning", "预发或生产环境，请确认发布窗口和影响范围"})
	default:
		items = append(items, Finding{"warning", "环境风险未知，请核对实际用途"})
	}
	if !e.HasVersion {
		items = append(items, Finding{"warning", "没有前一版本记录，需准备人工恢复方案"})
	} else {
		items = append(items, Finding{"info", "有当前版本记录，回退前仍须核对原目录和共享配置"})
	}
	if !e.HealthConfigured {
		items = append(items, Finding{"warning", "未配置健康检查，无法自动确认服务可用性"})
	}
	if !e.Fresh || !e.Online {
		items = append(items, Finding{"warning", "没有近期在线证据，请核实可达性、磁盘和服务依赖"})
	} else {
		// 正向判断有效区间，非数值也按未知处理。只绑定占用等级，同级巡检波动不使确认失效。
		if !(e.DiskPercent > 0 && e.DiskPercent <= 100) {
			items = append(items, Finding{"warning", "未取得有效的磁盘占用数据"})
		} else if e.DiskPercent >= 90 {
			items = append(items, Finding{"warning", "最近巡检磁盘占用达到 90%，请核实解包空间"})
		} else {
			items = append(items, Finding{"info", "最近巡检的磁盘占用低于 90%，仍需核实目标目录空间"})
		}
		if e.NeedsDocker && !e.Docker {
			items = append(items, Finding{"warning", "最近巡检未确认 Docker 可用"})
		}
		if e.NeedsCaddy && !e.Caddy {
			items = append(items, Finding{"warning", "最近巡检未确认 Caddy 可用"})
		}
	}
	return items, nil
}
