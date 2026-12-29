// 部署对检索和周报只提供导航摘要与实例计数。宿主不持有读表权限，查询失败不会回退读取私有存储。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const searchTargetsV1 = "deploy.search.v1"

// searchTargets 接收 ctx（请求上下文）、caller（总线认证身份）和 arg（json.RawMessage 查询）。
// 返回版本化摘要字节或权限、参数、存储错误。只开放进程内入口，面板不能自行声明检索身份。
func (s *Server) searchTargets(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "search" {
		return nil, broker.ErrCapabilityDenied
	}
	var q struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
		ForAI *bool  `json:"for_ai"`
	}
	raw, ok := arg.(json.RawMessage)
	// 必须明确声明查询用途，避免字段遗漏时默认扩大到面板可见的主机地址。
	if !ok || json.Unmarshal(raw, &q) != nil || q.ForAI == nil || q.Limit < 1 || q.Limit > 25 {
		return nil, errors.New("部署检索请求无效")
	}
	if s.Store == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	hits, err := s.Store.SearchTargets(ctx, q.Query, q.Limit, !*q.ForAI)
	if err != nil {
		return nil, err
	}
	return json.Marshal(hits)
}

// WeeklyStats 接收 ctx（context.Context）、from 与 to（time.Time），返回周报或月报的部署统计。
// 只报告实例数，查询失败返回脱敏错误，不能将不可用误报为零或把数据库诊断写入回顾正文。
func (s *Server) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	section := module.WeeklySection{Module: s.ID(), Title: "部署"}
	if s.Store == nil {
		return section, broker.ErrCapabilityUnavailable
	}
	n, err := s.Store.CountActiveDeployments(ctx, from, to)
	if err != nil {
		return section, errors.New("无法读取部署统计")
	}
	section.Metrics = []module.WeeklyMetric{{Label: "活跃部署更新", Current: n, NoPrevious: true}}
	return section, nil
}
