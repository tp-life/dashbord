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

func (m *Module) handleSearch(w http.ResponseWriter, r *http.Request) {
	rawQ := r.URL.Query().Get("q")
	var mods []string
	if csv := strings.TrimSpace(r.URL.Query().Get("modules")); csv != "" {
		mods = splitCSV(csv)
	}
	var tags []string
	if t := strings.TrimSpace(r.URL.Query().Get("tag")); t != "" {
		tags = splitCSV(t)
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
		go func(p Provider) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			done := make(chan struct{})
			var hits []SearchHit
			var err error
			go func() {
				hits, err = p.Search(pctx, q)
				close(done)
			}()
			select {
			case <-done:
				if err == nil && len(hits) > 0 {
					mu.Lock()
					allHits = append(allHits, hits...)
					mu.Unlock()
				} else if pctx.Err() == context.DeadlineExceeded {
					mu.Lock()
					timedOut = append(timedOut, p.ModuleID())
					mu.Unlock()
				}
			case <-pctx.Done():
				mu.Lock()
				timedOut = append(timedOut, p.ModuleID())
				mu.Unlock()
			}
		}(prov)
	}
	wg.Wait()

	sort.SliceStable(allHits, func(i, j int) bool {
		if allHits[i].Score != allHits[j].Score {
			return allHits[i].Score > allHits[j].Score
		}
		return allHits[i].UpdatedAt > allHits[j].UpdatedAt
	})
	if len(allHits) > q.Limit {
		allHits = allHits[:q.Limit]
	}
	sort.Strings(timedOut)
	res.Hits = allHits
	res.TimedOutModules = timedOut
	return res
}
