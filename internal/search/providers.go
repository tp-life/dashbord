// 全域检索入口按来源组装可选查询适配器。
package search

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/textkit"
)

// NetworkPeer 是宿主授权的网络节点投影。
type NetworkPeer struct {
	ID       string
	HostName string
	DNSName  string
	IP       string
	Online   bool
	Tags     []string
}

// funcProvider 把已装配的来源包装为检索端本地接口。
type funcProvider struct {
	id      string
	aliases []string
	fn      func(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}

// ModuleID 无参数，返回来源标识，无错误。
func (p funcProvider) ModuleID() string { return p.id }

// Aliases 无参数，返回可用于筛选的来源名，无错误。
func (p funcProvider) Aliases() []string { return p.aliases }

// Search 接收 ctx（context.Context）及 q（SearchQuery），返回来源命中列表或查询错误。
func (p funcProvider) Search(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
	return p.fn(ctx, q)
}

// DefaultProviders 接收 sources（[]module.Module，宿主发现的已装配来源）、listNetworkPeers（可选网络节点读取函数）
// 和 brokers（可选 *broker.Broker），返回有序提供者列表，无错误。未装配的模块不产生查询，宿主不提供数据库连接。
func DefaultProviders(sources []module.Module, listNetworkPeers func(context.Context) []NetworkPeer, brokers ...*broker.Broker) []Provider {
	var b *broker.Broker
	if len(brokers) > 0 {
		b = brokers[0]
	}
	providers := []Provider{notesProvider(b), projectsProvider(b), marketProvider(b), deployProvider(b), networkProvider(listNetworkPeers)}
	seen := map[string]bool{}
	for _, p := range providers {
		seen[p.ModuleID()] = true
	}
	for _, source := range sources {
		slot, ok := source.(indexSourceV1)
		if !ok || seen[source.ID()] {
			continue
		}
		seen[source.ID()] = true
		providers = append(providers, indexProvider(source.ID(), slot))
	}
	return providers
}

// perModLimit 接收 q（SearchQuery），返回单来源额度，无错误。限定单来源时可显示更多结果。
func perModLimit(q SearchQuery) int {
	if len(q.Modules) == 1 {
		if q.Limit > 25 {
			return 25
		}
		return q.Limit
	}
	if q.Limit < 6 {
		return q.Limit
	}
	return 6
}

// notesProvider 根据宿主的能力代理 b 返回笔记查询适配器。缺少代理时返回空结果，调用或解码错误交由聚合器隔离。
// 消费方只定义所需字段，协议通过 JSON 传递，禁止访问笔记私有仓储或引用提供方的 Go 类型。
func notesProvider(b *broker.Broker) Provider {
	return funcProvider{
		id: "notes", aliases: []string{"note"},
		// ctx（context.Context）传递授权及取消，q（SearchQuery）限制结果范围。缺少能力时跳过，错误由聚合器隔离。
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if !broker.Available(b, "notes.query.v1") {
				return nil, nil
			}
			request, err := json.Marshal(map[string]any{"query": q.Term, "tags": q.Tags, "for_ai": q.ForAI, "limit": perModLimit(q)})
			if err != nil {
				return nil, err
			}
			value, err := b.Call(ctx, broker.BuiltinCaller("search"), "notes.query.v1", request)
			if err != nil {
				return nil, err
			}
			data, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			var res struct {
				Hits []struct {
					ID        string    `json:"id"`
					Title     string    `json:"title"`
					Snippet   string    `json:"snippet"`
					Tags      []string  `json:"tags"`
					Locked    bool      `json:"locked"`
					Score     int       `json:"score"`
					UpdatedAt time.Time `json:"updated_at"`
				} `json:"hits"`
			}
			if err := json.Unmarshal(data, &res); err != nil {
				return nil, err
			}
			out := make([]SearchHit, 0, len(res.Hits))
			for _, h := range res.Hits {
				title := strings.TrimSpace(h.Title)
				if title == "" {
					title = "无标题"
				}
				sub := h.Snippet
				if h.Locked {
					sub = "🔒 已加密"
				}
				out = append(out, SearchHit{
					Entity:    EntityRef{Module: "notes", Type: "note", ID: h.ID},
					Category:  "笔记",
					Title:     title,
					Subtitle:  truncate(sub, 120),
					Tags:      h.Tags,
					Score:     float64(h.Score),
					UpdatedAt: fmtISO(h.UpdatedAt),
					Locked:    h.Locked,
					Link:      UiLink{Module: "notes", Ref: h.ID},
				})
			}
			return out, nil
		},
	}
}

// projectsProvider 接受能力总线指针，返回宿主侧查询适配器。未注册时降级为空，失败交由聚合器隔离。
// 只在本地声明版本化消息，避免依赖数据所有者的类型，宿主不读取项目私有表。
func projectsProvider(b *broker.Broker) Provider {
	return funcProvider{id: "projects", aliases: []string{"proj", "project"},
		// 接收上下文和解析后的查询，返回导航命中项。无法核对的协议类型直接跳过。
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if !broker.Available(b, "projects.search.v1") {
				return nil, nil
			}
			raw, err := json.Marshal(map[string]any{"query": q.Term, "tags": q.Tags, "limit": perModLimit(q), "for_ai": q.ForAI})
			if err != nil {
				return nil, err
			}
			v, err := b.Call(ctx, broker.BuiltinCaller("search"), "projects.search.v1", raw)
			if err != nil {
				return nil, err
			}
			data, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			var hits []struct {
				ID        string   `json:"id"`
				ProjectID string   `json:"project_id"`
				Kind      string   `json:"kind"`
				Title     string   `json:"title"`
				Snippet   string   `json:"snippet"`
				Tags      []string `json:"tags"`
				Updated   string   `json:"updated_at"`
			}
			if err = json.Unmarshal(data, &hits); err != nil {
				return nil, err
			}
			out := make([]SearchHit, 0, len(hits))
			for _, h := range hits {
				if h.ID == "" || h.ProjectID == "" {
					continue
				}
				category := "项目"
				link := UiLink{Module: "projects", Tab: h.ProjectID}
				switch h.Kind {
				case "task":
					category = "项目任务"
					link.Ref = "task:" + h.ID
				case "project":
					if h.ID != h.ProjectID {
						continue
					}
				default:
					continue
				}
				sub := truncate(h.Snippet, 100)
				out = append(out, SearchHit{Entity: EntityRef{Module: "projects", Type: h.Kind, ID: h.ID}, Category: category, Title: h.Title, Subtitle: sub, Tags: h.Tags, Score: scoreText(q.Term, h.Title, sub), UpdatedAt: h.Updated, Link: link})
			}
			return out, nil
		}}
}

// marketProvider 输入能力总线 b，返回只使用公开自选投影的检索器。未安装时忽略该来源，无初始化错误。
func marketProvider(b *broker.Broker) Provider {
	return funcProvider{id: "market", aliases: []string{"mkt"},
		// 输入上下文和检索词，返回匹配项；提供者拒绝时不从旧存档回填。
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if !broker.Available(b, "market-v2.watchlist.v1") || len(q.Tags) > 0 {
				return nil, nil
			}
			type listing struct {
				Items []struct{ Ref, Name, Board, Group string } `json:"items"`
			}
			res, err := broker.Invoke[struct{}, listing](ctx, b, "search", "market-v2.watchlist.v1", struct{}{})
			if err != nil {
				return nil, err
			}
			lim := perModLimit(q)
			out := make([]SearchHit, 0, lim)
			for _, w := range res.Items {
				if len(out) >= lim {
					break
				}
				ref, name, board, group := w.Ref, w.Name, w.Board, w.Group
				if ref != "" && strings.Contains(strings.ToLower(ref+" "+name+" "+group), strings.ToLower(q.Term)) {
					title := strings.TrimSpace(name)
					if title == "" {
						title = ref
					}
					sub := strings.Join(textkit.Compact(ref, board, group), " · ")
					out = append(out, SearchHit{
						Entity:   EntityRef{Module: "market", Type: "symbol", ID: ref},
						Category: "行情自选",
						Title:    title,
						Subtitle: sub,
						Score:    scoreText(q.Term, title, sub),
						Link:     UiLink{Module: "market", Ref: ref},
					})
				}
			}
			return out, nil
		},
	}
}

// networkProvider 接收可选的上下文节点查询函数，返回网络来源，无错误，未装配时跳过。
func networkProvider(listPeers func(ctx context.Context) []NetworkPeer) Provider {
	return funcProvider{
		id: "network", aliases: []string{"net"},
		// ctx（context.Context）和 q（SearchQuery）限定查询范围。只返回已授权的节点，未装配时返回空。
		fn: func(ctx context.Context, q SearchQuery) ([]SearchHit, error) {
			if listPeers == nil {
				return nil, nil
			}
			peers := listPeers(ctx)
			term := strings.ToLower(strings.TrimSpace(q.Term))
			lim := perModLimit(q)
			out := make([]SearchHit, 0, lim)
			for _, p := range peers {
				if !textkit.ContainsAll(p.Tags, q.Tags) {
					continue
				}
				sub := strings.Join(textkit.Compact(p.IP, p.DNSName), " · ")
				if term != "" &&
					!strings.Contains(strings.ToLower(p.HostName), term) &&
					!strings.Contains(strings.ToLower(p.DNSName), term) &&
					!strings.Contains(strings.ToLower(p.IP), term) {
					continue
				}
				out = append(out, SearchHit{
					Entity:   EntityRef{Module: "network", Type: "peer", ID: p.ID},
					Category: "网络节点",
					Title:    p.HostName,
					Subtitle: sub,
					Tags:     p.Tags,
					Score:    scoreText(q.Term, p.HostName, sub),
					Link:     UiLink{Module: "network", Tab: "overview", Ref: p.ID},
				})
				if len(out) >= lim {
					break
				}
			}
			return out, nil
		},
	}
}
