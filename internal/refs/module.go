// 宿主引用模块只订阅公开事件及版本化能力。删除通知只清理本机缓存，不能反向改写所有者。
package refs

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/events"
	"dashbord/internal/search"
	"dashbord/internal/store"
)

// BacklinksV1 is the public Broker capability exposed for F1 MCP (workbench_related) and F5 Copilot.
var BacklinksV1 = broker.Cap[CapabilityReq, RelatedResponse]("refs.related.v1")

// Module exposes GET /api/refs, POST /api/refs/rebuild and maintains entity_refs via 3-layer self-healing.
type Module struct {
	idx *Index
	bus *events.Bus

	mu     sync.Mutex
	timers map[string]*time.Timer
	cancel context.CancelFunc
}

func New(st *store.Store, bus *events.Bus) *Module {
	return &Module{
		idx:    NewIndex(st),
		bus:    bus,
		timers: map[string]*time.Timer{},
	}
}

func (m *Module) Index() *Index { return m.idx }
func (m *Module) ID() string    { return "refs" }

var backlinksCapabilitySpec = module.CapabilitySpec{
	ID:              BacklinksV1.ID,
	Title:           "查询跨模块实体双向关联",
	Description:     "按 (module, type, id) 返回指定实体的双向引用（被谁引用 + 关联到谁）与跳转链接，加密笔记仅返回标题不泄露摘要",
	Effect:          "read",
	Visibility:      "public",
	PermissionLabel: "查询工作台实体间的跨模块引用关系（不含加密笔记正文）",
}

// Manifest 无参数，返回引用查询及各所有者的可选元数据能力，不访问存储或触发注册，无异常。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "跨模块反向引用",
		Description:     "维护本机可再生的跨模块实体双向引用图谱（cache.db，不同步）",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		Capabilities:    []module.CapabilitySpec{backlinksCapabilitySpec},
		Consumes: []module.ConsumedCapability{
			{ID: "market-v2.references.v1", Optional: true, Degradation: "省略标的笔记关联"},
			{ID: "schedule.references.v1", Optional: true, Degradation: "省略日程和待办引用"},
			{ID: "assets.references.v1", Optional: true, Degradation: "省略素材集引用"},
			{ID: "deploy.references.v1", Optional: true, Degradation: "省略部署引用"},
			{ID: "local.references.v1", Optional: true, Degradation: "省略本机服务引用"},
			{ID: "projects.references.v1", Optional: true, Degradation: "不返回项目引用"},
			{ID: "notes.list.v1", Optional: true, Degradation: "不返回笔记引用"},
		},
	}
}

// RegisterCapabilities 接收宿主总线并在启动阶段装配元数据端口与查询能力；无返回值，缺少总线时跳过。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	m.idx.read = brokerReader(b)
	m.idx.lookup = localOwnerLookup(b)
	for _, dependency := range m.Manifest().Consumes {
		b.DeclareConsumer(m.ID(), dependency.ID)
	}
	_ = BacklinksV1.Provide(b, m.ID(), backlinksCapabilitySpec,
		func(ctx context.Context, _ broker.Caller, req CapabilityReq) (RelatedResponse, error) {
			return m.idx.queryRelated(ctx, search.EntityRef{
				Module: strings.TrimSpace(req.Module),
				Type:   strings.TrimSpace(req.Type),
				ID:     strings.TrimSpace(req.ID),
			}, true)
		})
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/refs", m.handleQuery)
	r.Get("/refs/stats", m.handleStats)
	r.Post("/refs/rebuild", m.handleRebuild)
}

// Start implements module.Starter: Layer 1 startup check + Layer 2/3 event subscriptions.
func (m *Module) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()

	if m.idx.NeedsRebuild(runCtx) {
		// 后台任务无参数与返回值，失败由后续同步或重建修复。
		go func() {
			_, _ = m.idx.RebuildAll(runCtx)
		}()
	}

	if m.bus != nil {
		m.bus.Tap(func(ev events.Event) {
			m.handleEvent(runCtx, ev)
		})
	}
	return nil
}

func (m *Module) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	for k, t := range m.timers {
		t.Stop()
		delete(m.timers, k)
	}
	return nil
}

// handleEvent 接收 ctx（context.Context）及 ev（events.Event），按稳定事件名解码本地投影。
// 无返回值，畸形消息忽略。异步清理只影响可重建缓存，避免占用事件发布者持有的连接。
func (m *Module) handleEvent(ctx context.Context, ev events.Event) {
	switch ev.Type {
	case "notes.refs_changed":
		var p struct {
			NoteID string              `json:"note_id"`
			Refs   map[string][]string `json:"refs"`
		}
		if decodePayload(ev.Payload, &p) && p.NoteID != "" {
			// 后台任务无参数与返回值，失败由后续同步或重建修复。
			go func() {
				_ = m.idx.UpdateNoteEmbeds(ctx, p.NoteID, p.Refs)
				m.scheduleModuleRebuild(ctx, "notes")
			}()
		}
	case "notes.purged":
		var p struct {
			NoteID string `json:"note_id"`
		}
		if decodePayload(ev.Payload, &p) && p.NoteID != "" {
			// 后台任务无参数与返回值，失败由后续同步或重建修复。
			go func() {
				_ = m.idx.DeleteEntity(ctx, search.EntityRef{Module: "notes", Type: "note", ID: p.NoteID})
			}()
		}
	case "projects.deleted":
		var p struct {
			ProjectID string `json:"project_id"`
		}
		if decodePayload(ev.Payload, &p) && p.ProjectID != "" {
			// 后台任务无参数与返回值，失败由后续同步或重建修复。
			go func() {
				_ = m.idx.DeleteEntity(ctx, search.EntityRef{Module: "projects", Type: "project", ID: p.ProjectID})
			}()
		}
	case events.TypeNotesChanged:
		m.scheduleModuleRebuild(ctx, "notes")
	case events.TypePracticeChanged:
		m.scheduleModuleRebuild(ctx, "practice")
	case events.TypeCollectChanged:
		m.scheduleModuleRebuild(ctx, "collect")
	case events.TypeSyncModuleChanged:
		// Layer 3: reconcile after remote sync pulls.
		m.scheduleFullRebuild(ctx)
	}
}

func (m *Module) scheduleModuleRebuild(ctx context.Context, moduleID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.timers[moduleID]; ok {
		t.Stop()
	}
	m.timers[moduleID] = time.AfterFunc(500*time.Millisecond, func() {
		if ctx.Err() != nil {
			return
		}
		_ = m.idx.RebuildModule(ctx, moduleID)
	})
}

func (m *Module) scheduleFullRebuild(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	const key = "__all__"
	if t, ok := m.timers[key]; ok {
		t.Stop()
	}
	m.timers[key] = time.AfterFunc(1200*time.Millisecond, func() {
		if ctx.Err() != nil {
			return
		}
		_, _ = m.idx.RebuildAll(ctx)
	})
}

func (m *Module) handleQuery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ref := search.EntityRef{
		Module: strings.TrimSpace(q.Get("module")),
		Type:   strings.TrimSpace(q.Get("type")),
		ID:     strings.TrimSpace(q.Get("id")),
	}
	if ref.Module == "" || ref.Type == "" || ref.ID == "" {
		httpx.WriteErr(w, http.StatusBadRequest, http.ErrMissingFile)
		return
	}
	res, err := m.idx.QueryRelated(r.Context(), ref)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleStats(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, m.idx.Stats(r.Context()))
}

func (m *Module) handleRebuild(w http.ResponseWriter, r *http.Request) {
	count, err := m.idx.RebuildAll(r.Context())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"edge_count": count,
		"stats":      m.idx.Stats(r.Context()),
	})
}

func decodePayload(raw any, dst any) bool {
	if raw == nil {
		return false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, dst) == nil
}
