// 全域检索按可见模块和请求权限聚合结果，单一来源失败不阻塞其他来源。
package search

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/textkit"
)

// SearchV1 is the public Broker capability exposed for F1 MCP and F5 Copilot.
var SearchV1 = broker.Cap[CapabilityReq, SearchResponse]("search.query.v1")

// DefaultProviderTimeout caps each module's search latency so one slow query never stalls ⌘K.
const DefaultProviderTimeout = 150 * time.Millisecond

// Module is the host-owned unified search aggregator.
type Module struct {
	providers       []Provider
	ModuleAllowed   func(moduleID string) bool
	ProviderTimeout time.Duration
}

// New creates the unified search module with the given providers.
func New(providers ...Provider) *Module {
	return &Module{
		providers:       providers,
		ProviderTimeout: DefaultProviderTimeout,
	}
}

func (m *Module) ID() string   { return "search" }
func (m *Module) Close() error { return nil }

var searchCapabilitySpec = module.CapabilitySpec{
	ID:              SearchV1.ID,
	Title:           "全域跨模块聚合检索",
	Description:     "并发检索所有已启用业务模块（支持 @模块 与 #tag 过滤），返回标准化实体标识与跳转链接，严格过滤加密笔记正文",
	Effect:          "read",
	Visibility:      "public",
	PermissionLabel: "跨模块检索工作台条目（不含加密笔记正文）",
}

// Manifest 无参数，返回检索能力及各数据来源的可选依赖，不访问存储或触发注册，无异常。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "全域检索",
		Description:     "跨 18 个业务模块的统一聚合检索服务（⌘K / MCP / 副驾驶共用）",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		Capabilities:    []module.CapabilitySpec{searchCapabilitySpec},
		Consumes: []module.ConsumedCapability{
			{ID: "deploy.search.v1", Optional: true, Degradation: "部署不可用时省略主机与实例"},
			{ID: "market-v2.watchlist.v1", Optional: true, Degradation: "省略自选结果"},
			{ID: "projects.search.v1", Optional: true, Degradation: "项目未启用时仅展示其他模块结果"},
			{ID: "notes.query.v1", Optional: true, Degradation: "笔记未启用时仅展示其他模块结果"},
		},
	}
}

// RegisterCapabilities publishes workbench.search.v1 on the host capability broker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	_ = SearchV1.Provide(b, m.ID(), searchCapabilitySpec,
		func(ctx context.Context, _ broker.Caller, req CapabilityReq) (SearchResponse, error) {
			lim := req.Limit
			if lim <= 0 {
				lim = 20
			}
			if lim > 50 {
				lim = 50
			}
			q := ParseQuery(req.Query, req.Modules, req.Tags, lim)
			q.ForAI = true
			return m.Search(ctx, q), nil
		})
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/search", m.handleSearch)
}

// handleSearch 接收 w（http.ResponseWriter）和 r（*http.Request），写入授权结果，无返回值。无效条数沿用默认值。
func (m *Module) handleSearch(w http.ResponseWriter, r *http.Request) {
	rawQ := r.URL.Query().Get("q")
	var mods []string
	if csv := strings.TrimSpace(r.URL.Query().Get("modules")); csv != "" {
		mods = textkit.Compact(strings.Split(csv, ",")...)
	}
	var tags []string
	if t := strings.TrimSpace(r.URL.Query().Get("tag")); t != "" {
		tags = textkit.Compact(strings.Split(t, ",")...)
	}
	lim := 40
	if lstr := strings.TrimSpace(r.URL.Query().Get("limit")); lstr != "" {
		if n, err := strconv.Atoi(lstr); err == nil && n > 0 {
			lim = n
		}
	}
	q := ParseQuery(rawQ, mods, tags, lim)
	res := m.Search(r.Context(), q)
	httpx.WriteJSON(w, http.StatusOK, res)
}

// Search 接收查询上下文和检索条件，返回授权范围内的聚合结果。各来源独立超时，失败时保留其他来源。
func (m *Module) Search(ctx context.Context, q SearchQuery) SearchResponse {
	res := SearchResponse{
		Query:   q.Raw,
		Term:    q.Term,
		Modules: q.Modules,
		Tags:    q.Tags,
		Hits:    []SearchHit{},
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Term == "" && len(q.Modules) == 0 && len(q.Tags) == 0 {
		return res
	}
	modFilter := map[string]bool{}
	for _, id := range q.Modules {
		modFilter[id] = true
	}

	timeout := m.ProviderTimeout
	if timeout <= 0 {
		timeout = DefaultProviderTimeout
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		allHits  []SearchHit
		timedOut []string
		failed   []string
	)
	for _, prov := range m.providers {
		id := prov.ModuleID()
		if len(modFilter) > 0 && !modFilter[id] {
			continue
		}
		if !ModuleVisible(ctx, id) || m.ModuleAllowed != nil && !m.ModuleAllowed(id) {
			continue
		}
		wg.Add(1)
		// p（Provider）独占超时和回执，无返回值。即使某来源忽略取消，其他来源的结果仍可按时返回。
		go func(p Provider) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			// 每个查询只有一次回执，缓冲允许迟到的来源退出，不再触碰已经返回的聚合集合。
			type result struct {
				hits []SearchHit
				err  error
			}
			done := make(chan result, 1)
			// 无参数，查询结果与错误经单个消息交回，不向客户端透传来源诊断。
			go func() {
				hits, err := p.Search(pctx, q)
				done <- result{hits, err}
			}()
			var reply result
			select {
			case reply = <-done:
			case <-pctx.Done():
			}
			// 等待期间可能停用模块或撤销授权，不能只依据开始检索时的开关展示旧结果。
			if ctx.Err() != nil || !ModuleVisible(ctx, id) || m.ModuleAllowed != nil && !m.ModuleAllowed(id) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case pctx.Err() == context.DeadlineExceeded:
				timedOut = append(timedOut, id)
			case reply.err != nil:
				failed = append(failed, id)
			default:
				allHits = append(allHits, reply.hits...)
			}
		}(prov)
	}
	wg.Wait()

	// 接收 i、j（int，候选位置），返回排序先后，无错误。分数和时间相同时以稳定标识消除并发顺序的影响。
	sort.SliceStable(allHits, func(i, j int) bool {
		if allHits[i].Score != allHits[j].Score {
			return allHits[i].Score > allHits[j].Score
		}
		a, b := allHits[i], allHits[j]
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		if a.Entity.Module != b.Entity.Module {
			return a.Entity.Module < b.Entity.Module
		}
		if a.Entity.Type != b.Entity.Type {
			return a.Entity.Type < b.Entity.Type
		}
		return a.Entity.ID < b.Entity.ID
	})
	if len(allHits) > q.Limit {
		allHits = allHits[:q.Limit]
	}
	sort.Strings(timedOut)
	sort.Strings(failed)
	res.FailedModules = failed
	if len(allHits) > 0 {
		res.Hits = allHits
	}
	res.TimedOutModules = timedOut
	return res
}
