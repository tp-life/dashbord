// 部署模块向宿主贡献检索和周报所需的最小读模型。结果只在请求期间使用，不进入同步、备份或缓存。
package records

import (
	"context"
	"time"
)

// Discovery 由部署自己的仓储实现，读取过程不连接远端，也不加载项目或运维凭据。
type Discovery interface {
	// SearchTargets 接收 ctx（请求上下文）、term（关键词）、limit（总上限）与 includeAddress（是否允许地址参与检索）。
	// 返回主机和实例导航摘要或查询错误。未授权地址不能用于匹配或排序。
	SearchTargets(ctx context.Context, term string, limit int, includeAddress bool) ([]TargetSummary, error)
	// CountActiveDeployments 接收 ctx（请求上下文）及 from、to（时间区间），返回最近一次部署落入区间的实例数或读取错误。
	CountActiveDeployments(ctx context.Context, from, to time.Time) (int, error)
}

// TargetSummary 仅保留可跳转的信息。地址与分组属于主机，服务名属于实例，调用方不能要求额外配置字段。
type TargetSummary struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Group   string `json:"group,omitempty"`
	Address string `json:"address,omitempty"`
	Service string `json:"service,omitempty"`
	Status  string `json:"status"`
	Updated string `json:"updated_at"`
}
