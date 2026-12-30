// 全域检索只消费部署所有者提供的版本化摘要。跳转目的与评分由本模块构造，不信任返回内容中的链接或权限声明。
package search

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/hostkit/textkit"
)

// deploymentHit 是检索端的本地协议投影。实例没有连接地址，主机没有服务配置，两类结果均不接受凭据字段。
type deploymentHit struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Group   string `json:"group"`
	Address string `json:"address"`
	Service string `json:"service"`
	Status  string `json:"status"`
	Updated string `json:"updated_at"`
}

// deployProvider 接收 b（可选能力总线），返回部署查询提供者，构造时不访问存储，无错误。
func deployProvider(b *broker.Broker) Provider {
	return funcProvider{id: "deploy", aliases: []string{"dep"},
		// 接收 ctx（带授权与超时的上下文）和 q（SearchQuery），返回可跳转的命中项或当前来源的调用和协议错误。
		// 仅限内置搜索发出本地调用，未安装或被禁用时聚合器仍可交付其他来源的结果。
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			limit := perModLimit(q)
			if !broker.Available(b, "deploy.search.v1") || limit < 1 || len(q.Tags) > 0 || !ModuleVisible(ctx, "deploy") {
				return nil, nil
			}
			raw, err := json.Marshal(map[string]any{"query": q.Term, "limit": limit, "for_ai": q.ForAI})
			if err != nil {
				return nil, err
			}
			reply, err := b.CallLocal(ctx, broker.BuiltinCaller("search"), "deploy.search.v1", json.RawMessage(raw))
			if err != nil {
				return nil, err
			}
			body, ok := reply.([]byte)
			var hits []deploymentHit
			if !ok || json.Unmarshal(body, &hits) != nil || len(hits) > limit {
				return nil, errors.New("部署检索响应无效")
			}
			out := make([]SearchHit, 0, len(hits))
			for _, hit := range hits {
				if strings.TrimSpace(hit.ID) == "" || strings.TrimSpace(hit.Title) == "" {
					continue
				}
				var category, tab, sub string
				switch hit.Kind {
				case "host":
					// 即使旧提供者误发地址，也不得让地址进入助手的展示、排序或上下文。
					if q.ForAI {
						hit.Address = ""
					}
					category, tab = "部署主机", "hosts"
					sub = strings.Join(textkit.Compact(hit.Group, hit.Address, hit.Status), " · ")
				case "deployment":
					category, tab = "部署实例", "deployments"
					sub = strings.Join(textkit.Compact(hit.Service, hit.Status), " · ")
				default:
					continue
				}
				out = append(out, SearchHit{
					Entity:   EntityRef{Module: "deploy", Type: hit.Kind, ID: hit.ID},
					Category: category, Title: hit.Title, Subtitle: sub, Score: scoreText(q.Term, hit.Title, sub), UpdatedAt: hit.Updated,
					Link: UiLink{Module: "deploy", Tab: tab, Ref: hit.ID},
				})
			}
			return out, nil
		},
	}
}
