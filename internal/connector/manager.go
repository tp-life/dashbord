package connector

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

const healthInterval = 30 * time.Second

// Manager owns every integration: it loads and saves configs, runs periodic health checks, mounts
// integration routes under /api/x/<id>, and serves the settings API under /api/connectors.
// It is itself a module (kind "system") and reports one manifest per integration.
type Manager struct {
	st    *store.Store
	bus   *events.Bus
	integ []Integration
	byID  map[string]Integration

	mu      sync.RWMutex
	enabled map[string]bool
	status  map[string]Status
	probe   RuntimeProbe
	control ServiceController

	rtMu    sync.Mutex
	rtCache map[string]*runtimeCacheEntry

	jobMu sync.Mutex
	jobs  map[string]*installJob

	startOnce sync.Once
	stop      chan struct{}
	wg        sync.WaitGroup
}

// NewManager registers integrations; IDs must be unique.
func NewManager(st *store.Store, bus *events.Bus, integrations ...Integration) *Manager {
	m := &Manager{
		st: st, bus: bus, byID: map[string]Integration{},
		enabled: map[string]bool{}, status: map[string]Status{},
		rtCache: map[string]*runtimeCacheEntry{},
		stop:    make(chan struct{}),
		jobs:    map[string]*installJob{},
	}
	for _, in := range integrations {
		if _, dup := m.byID[in.ID()]; dup {
			panic("duplicate integration id: " + in.ID())
		}
		m.integ = append(m.integ, in)
		m.byID[in.ID()] = in
	}
	return m
}

// Start applies the saved configs and begins background health checks.
// Implements module.Starter; safe to call more than once.
func (m *Manager) Start() {
	m.startOnce.Do(func() {
		for _, in := range m.integ {
			cfg, err := m.load(in.ID())
			if err != nil {
				log.Printf("加载外部工具配置 %s 失败: %v", in.ID(), err)
				continue
			}
			m.apply(in, cfg)
			if cfg.Enabled {
				go m.check(in)
			}
			// Pre-warm runtime probe cache in background so the first /api/workspace/summary does not block.
			go m.warmRuntime(in.ID())
		}
		m.wg.Add(1)
		go m.healthLoop()
	})
}

func (m *Manager) load(id string) (Config, error) {
	c, err := m.st.GetConnector(id)
	if err != nil {
		return Config{}, err
	}
	return Config{Enabled: c.Enabled, Settings: c.Settings, Secrets: c.Secrets}, nil
}

func (m *Manager) apply(in Integration, cfg Config) {
	in.Configure(cfg)
	m.mu.Lock()
	m.enabled[in.ID()] = cfg.Enabled
	if !cfg.Enabled {
		m.status[in.ID()] = Status{State: StateDisabled, CheckedAt: time.Now()}
	} else if _, ok := m.status[in.ID()]; !ok || m.status[in.ID()].State == StateDisabled {
		m.status[in.ID()] = Status{State: StateUnknown, CheckedAt: time.Now()}
	}
	m.mu.Unlock()
	m.invalidateRuntime(in.ID())
}

func (m *Manager) healthLoop() {
	defer m.wg.Done()
	t := time.NewTicker(healthInterval)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			for _, in := range m.integ {
				if m.Enabled(in.ID()) {
					m.check(in)
				}
			}
		}
	}
}

// check probes one integration with its saved config and records (and publishes) state changes.
func (m *Manager) check(in Integration) Status {
	cfg, err := m.load(in.ID())
	if err != nil {
		return Status{State: StateError, Message: err.Error(), CheckedAt: time.Now()}
	}
	if !cfg.Enabled {
		return Status{State: StateDisabled, CheckedAt: time.Now()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := in.Check(ctx, cfg)
	st.CheckedAt = time.Now()
	m.mu.Lock()
	prev := m.status[in.ID()]
	m.status[in.ID()] = st
	m.mu.Unlock()
	if prev.State != st.State {
		title := in.Spec().Title
		ev := events.Event{
			Type: events.TypeConnectorStatus, Source: in.ID(), Detail: st.Message,
			Link:    &events.Link{Module: in.ID()},
			Payload: events.ConnectorStatus{ID: in.ID(), State: st.State, Prev: prev.State, Message: st.Message},
		}
		switch st.State {
		case StateOK:
			ev.Severity, ev.Summary = events.SeverityOK, title+" 已连接"
		case StateError:
			ev.Severity, ev.Summary = events.SeverityError, title+" 连接失败"
		default:
			ev.Severity, ev.Summary = events.SeverityInfo, title+" 状态未知"
		}
		m.bus.Publish(ev)
	}
	return st
}

// Enabled reports whether the user turned the integration on.
func (m *Manager) Enabled(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enabled[id]
}

// Status returns the last health check result.
func (m *Manager) Status(id string) Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s, ok := m.status[id]; ok {
		return s
	}
	return Status{State: StateDisabled}
}

// ---------- module.Module ----------

func (m *Manager) ID() string { return "connectors" }

// Manifest 无参数，返回连接器管理器的运行声明。远程目标缺席时保留本机执行和连接器设置，无错误。
func (m *Manager) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "外部工具", Kind: module.KindSystem, Enabled: true, State: StateOK, Consumes: []module.ConsumedCapability{
		{ID: connectorTargetV1, Optional: true, Degradation: "无法读取远端命令目标"},
		{ID: hostDialV1, Optional: true, Degradation: "只能在本机运行连接器命令"},
		{ID: "deploy.host_links.v1", Optional: true, Degradation: "组网节点不显示关联主机"},
	}}
}

// Manifests reports one entry per integration (see module.ManifestProvider).
func (m *Manager) Manifests() []module.Manifest {
	out := make([]module.Manifest, 0, len(m.integ))
	for _, in := range m.integ {
		spec := in.Spec()
		st := m.Status(in.ID())
		out = append(out, module.Manifest{
			ID: in.ID(), Title: spec.Title, Description: spec.Description, Kind: module.KindConnector,
			Enabled: m.Enabled(in.ID()), State: st.State, Message: st.Message,
		})
	}
	return out
}

func (m *Manager) Close() error {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	m.wg.Wait()
	var errs []error
	for _, in := range m.integ {
		if err := in.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) Mount(r chi.Router) {
	r.Get("/connectors", m.handleList)
	r.Put("/connectors/{id}", m.handleSave)
	r.Post("/connectors/{id}/test", m.handleTest)
	r.Post("/connectors/{id}/check", m.handleCheck)
	r.Get("/connectors/{id}/install", m.handleInstallStatus)
	r.Post("/connectors/{id}/install", m.handleInstall)
	r.Get("/connectors/states", m.handleStates)
	r.Post("/connectors/{id}/service", m.handleService)
	r.Get("/connectors/{id}/runtime", m.handleRuntime)
	r.Get("/events/log", m.handleEventLog)

	for _, in := range m.integ {
		in := in
		r.Route("/x/"+in.ID(), func(sub chi.Router) {
			sub.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if !m.Enabled(in.ID()) {
						httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": in.Spec().Title + " 未启用，请先在「外部工具」中配置并启用"})
						return
					}
					next.ServeHTTP(w, req)
				})
			})
			in.Mount(sub)
		})
	}
}

// ---------- settings API ----------

type connectorView struct {
	Spec       Spec              `json:"spec"`
	Enabled    bool              `json:"enabled"`
	Settings   map[string]string `json:"settings"`
	SecretsSet []string          `json:"secrets_set"`
	// Installable is true when dashbord can install (or adopt) the tool on this machine.
	Installable bool      `json:"installable"`
	Status      Status    `json:"status"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (m *Manager) view(in Integration) (connectorView, error) {
	c, err := m.st.GetConnector(in.ID())
	if err != nil {
		return connectorView{}, err
	}
	set := make([]string, 0, len(c.Secrets))
	for k, v := range c.Secrets {
		if v != "" {
			set = append(set, k)
		}
	}
	sort.Strings(set)
	_, installable := in.(Installer)
	return connectorView{Spec: in.Spec(), Enabled: c.Enabled, Settings: c.Settings, SecretsSet: set, Installable: installable, Status: m.Status(in.ID()), UpdatedAt: c.UpdatedAt}, nil
}

func (m *Manager) handleList(w http.ResponseWriter, r *http.Request) {
	out := make([]connectorView, 0, len(m.integ))
	for _, in := range m.integ {
		v, err := m.view(in)
		if err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		out = append(out, v)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"connectors": out})
}

func (m *Manager) integration(w http.ResponseWriter, r *http.Request) Integration {
	in := m.byID[chi.URLParam(r, "id")]
	if in == nil {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": "未知的外部工具"})
	}
	return in
}

// sanitizeInput keeps only declared fields, routing secret fields into Secrets.
func sanitizeInput(spec Spec, in store.ConnectorInput) store.ConnectorInput {
	out := store.ConnectorInput{Enabled: in.Enabled, Settings: map[string]string{}, Secrets: map[string]string{}}
	for _, f := range spec.Fields {
		if f.Secret() {
			if v, ok := in.Secrets[f.Key]; ok {
				out.Secrets[f.Key] = v
			} else if v, ok := in.Settings[f.Key]; ok {
				out.Secrets[f.Key] = v
			}
			continue
		}
		if v, ok := in.Settings[f.Key]; ok {
			out.Settings[f.Key] = v
		}
	}
	for _, k := range in.ClearSecrets {
		for _, f := range spec.Fields {
			if f.Key == k && f.Secret() {
				out.ClearSecrets = append(out.ClearSecrets, k)
			}
		}
	}
	return out
}

func validateRequired(spec Spec, cfg Config) error {
	if !cfg.Enabled {
		return nil
	}
	var missing []string
	for _, f := range spec.Fields {
		if f.Required && strings.TrimSpace(cfg.Get(spec, f.Key)) == "" {
			missing = append(missing, f.Label)
		}
	}
	if len(missing) > 0 {
		return errors.New("请填写：" + strings.Join(missing, "、"))
	}
	return nil
}

// merged returns the stored config overlaid with unsaved input (empty secrets keep the stored ones).
func (m *Manager) merged(spec Spec, in store.ConnectorInput) (Config, error) {
	cur, err := m.load(spec.ID)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{Enabled: in.Enabled, Settings: in.Settings, Secrets: map[string]string{}}
	for k, v := range cur.Secrets {
		cfg.Secrets[k] = v
	}
	for k, v := range in.Secrets {
		if v != "" {
			cfg.Secrets[k] = v
		}
	}
	for _, k := range in.ClearSecrets {
		delete(cfg.Secrets, k)
	}
	return cfg, nil
}

func decodeInput(w http.ResponseWriter, r *http.Request, spec Spec) (store.ConnectorInput, bool) {
	var raw store.ConnectorInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return raw, false
	}
	return sanitizeInput(spec, raw), true
}

func (m *Manager) handleSave(w http.ResponseWriter, r *http.Request) {
	in := m.integration(w, r)
	if in == nil {
		return
	}
	spec := in.Spec()
	input, ok := decodeInput(w, r, spec)
	if !ok {
		return
	}
	cfg, err := m.merged(spec, input)
	if err == nil {
		err = validateRequired(spec, cfg)
	}
	if err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if _, err := m.st.SaveConnector(in.ID(), input); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	saved, _ := m.load(in.ID())
	m.apply(in, saved)
	if saved.Enabled {
		m.check(in)
	}
	v, err := m.view(in)
	if err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

// handleTest checks connectivity with the submitted (unsaved) values.
func (m *Manager) handleTest(w http.ResponseWriter, r *http.Request) {
	in := m.integration(w, r)
	if in == nil {
		return
	}
	spec := in.Spec()
	input, ok := decodeInput(w, r, spec)
	if !ok {
		return
	}
	input.Enabled = true
	cfg, err := m.merged(spec, input)
	if err == nil {
		err = validateRequired(spec, cfg)
	}
	if err != nil {
		httpx.WriteJSON(w, http.StatusOK, Status{State: StateError, Message: err.Error(), CheckedAt: time.Now()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st := in.Check(ctx, cfg)
	st.CheckedAt = time.Now()
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (m *Manager) handleCheck(w http.ResponseWriter, r *http.Request) {
	in := m.integration(w, r)
	if in == nil {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.check(in))
}

func (m *Manager) handleEventLog(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deliveries": m.bus.Log()})
}
