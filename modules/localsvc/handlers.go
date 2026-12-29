// 本机服务请求由当前设备处理。新增项目关联需先经项目所有者授权，旧表单不得覆盖并发解绑。
package localsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"

	"dashbord/modules/hostkit/wsx"
)

var (
	writeJSON = httpx.WriteJSON
	writeErr  = httpx.WriteErr
)

// Mount implements module.Module.
func (m *Module) Mount(r chi.Router) {
	r.Route("/local", func(r chi.Router) {
		r.Get("/capabilities", m.handleCapabilities)
		r.Get("/overview", m.handleOverview)
		r.Get("/discover", m.handleDiscover)
		r.Post("/discover/about", m.handleDiscoverAbout)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handleSaveSettings)

		r.Get("/services", m.handleListServices)
		r.Post("/services", m.handleCreateService)
		r.Get("/services/{id}", m.handleGetService)
		r.Put("/services/{id}", m.handleUpdateService)
		r.Delete("/services/{id}", m.handleDeleteService)
		r.Post("/services/{id}/control", m.handleControl)
		r.Post("/services/{id}/rebuild", m.handleRebuild)
		r.Get("/services/{id}/processes", m.handleProcesses)
		r.Post("/services/{id}/processes/{pid}/signal", m.handleSignal)
		r.Get("/services/{id}/metrics", m.handleMetrics)
		r.Get("/services/{id}/inspect", m.handleInspect)
		r.Get("/services/{id}/about", m.handleAbout)
		r.Get("/services/{id}/config", m.handleListConfig)
		r.Get("/services/{id}/config/file", m.handleReadConfig)
		r.Put("/services/{id}/config/file", m.handleWriteConfig)
		r.Get("/services/{id}/ws/logs", m.handleWSLogs)
	})
}

func (m *Module) loadService(w http.ResponseWriter, r *http.Request) (*LocalService, Provider, bool) {
	svc, err := m.st.GetLocalService(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return nil, nil, false
	}
	p, ok := m.provider(svc.Kind)
	if !ok || !p.Available() {
		writeErr(w, http.StatusBadRequest, errors.New("当前系统不支持该类型的服务: "+svc.Kind))
		return nil, nil, false
	}
	return svc, p, true
}

func (m *Module) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	kinds := make([]map[string]any, 0, len(m.order))
	for _, k := range m.order {
		kinds = append(kinds, map[string]any{"kind": k, "available": m.providers[k].Available()})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"os":        runtime.GOOS,
		"arch":      runtime.GOARCH,
		"providers": kinds,
		"sudo":      m.sudoInfo(r.Context()),
	})
}

func (m *Module) handleOverview(w http.ResponseWriter, r *http.Request) {
	m.touch()
	snaps, err := m.snapshots(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	counts := map[string]int{"total": len(snaps)}
	for _, s := range snaps {
		switch s.Status.State {
		case StateRunning:
			counts["running"]++
		case StateFailed, StateNotFound, StateUnknown:
			counts["abnormal"]++
		default:
			counts["stopped"]++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host":     m.host(r.Context()),
		"counts":   counts,
		"services": snaps,
	})
}

type discoverResponse struct {
	Candidates []Candidate       `json:"candidates"`
	Errors     map[string]string `json:"errors"`
}

func (m *Module) handleDiscover(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	fresh := r.URL.Query().Get("refresh") == "1"
	key := kind + "|" + strings.ToLower(q)

	m.discMu.Lock()
	ent, ok := m.discCache[key]
	m.discMu.Unlock()
	var resp discoverResponse
	if ok && !fresh && time.Since(ent.at) < 30*time.Second {
		resp = ent.resp
	} else {
		resp = m.discover(r.Context(), kind, q)
		m.discMu.Lock()
		if len(m.discCache) > 200 {
			m.discCache = map[string]discEntry{}
		}
		m.discCache[key] = discEntry{at: time.Now(), resp: resp}
		m.discMu.Unlock()
	}

	// Mark already-managed candidates (never cached: management changes often).
	managed := map[string]string{}
	if list, err := m.st.ListLocalServices(); err == nil {
		for _, s := range list {
			if s.Ref != "" {
				managed[s.Kind+"|"+s.Scope+"|"+s.Ref] = s.ID
			}
		}
	}
	out := discoverResponse{Errors: resp.Errors, Candidates: make([]Candidate, len(resp.Candidates))}
	for i, c := range resp.Candidates {
		c.ManagedID = managed[c.Kind+"|"+c.Scope+"|"+c.Ref]
		out.Candidates[i] = c
	}
	limit := 300
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l < limit {
		limit = l
	}
	if len(out.Candidates) > limit {
		out.Candidates = out.Candidates[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (m *Module) discover(ctx context.Context, kind, q string) discoverResponse {
	resp := discoverResponse{Candidates: []Candidate{}, Errors: map[string]string{}}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	results := map[string][]Candidate{}
	for _, k := range m.order {
		p := m.providers[k]
		if (kind != "" && k != kind) || !p.Available() {
			continue
		}
		if k == LocalKindAttach && kind == "" && q == "" {
			continue // the running-process overview is only listed when asked for explicitly
		}
		wg.Add(1)
		go func(k string, p Provider) {
			defer wg.Done()
			c, err := p.Discover(ctx, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				resp.Errors[k] = err.Error()
				return
			}
			results[k] = c
		}(k, p)
	}
	wg.Wait()
	for _, k := range m.order { // stable provider order
		resp.Candidates = append(resp.Candidates, results[k]...)
	}
	return resp
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	ls, err := m.st.GetLocalSettings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ls)
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var in LocalSettingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ls, err := m.st.SaveLocalSettings(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m.invalidateSudoCache()
	m.kick()
	writeJSON(w, http.StatusOK, ls)
}

func (m *Module) handleListServices(w http.ResponseWriter, r *http.Request) {
	m.touch()
	snaps, err := m.snapshots(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, snaps)
}

// decodeService 从 r（*http.Request）读取服务配置和可选版本，返回 LocalService 或 JSON 格式错误。
func decodeService(r *http.Request) (LocalService, error) {
	var in LocalService
	err := json.NewDecoder(r.Body).Decode(&in)
	return in, err
}

// handleCreateService 接收 w（响应）和 r（创建请求），无返回值。校验服务类型和新项目关联后才落盘。
// 目标缺席、无权或已回收时不创建服务，不发起进程采样。
func (m *Module) handleCreateService(w http.ResponseWriter, r *http.Request) {
	in, err := decodeService(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if p, ok := m.provider(in.Kind); !ok || !p.Available() {
		writeErr(w, http.StatusBadRequest, errors.New("当前系统不支持该类型的服务: "+in.Kind))
		return
	}
	if err := m.checkProjectBinding(r.Context(), "", in.ProjectID); err != nil {
		writeBindingError(w, err)
		return
	}
	svc, err := m.st.CreateLocalService(in)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrDuplicateLocalService) {
			code = http.StatusConflict
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusCreated, m.sampleOne(r.Context(), svc, nil))
}

func (m *Module) handleGetService(w http.ResponseWriter, r *http.Request) {
	m.touch()
	svc, err := m.st.GetLocalService(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, m.sampleOne(r.Context(), svc, nil))
}

// handleUpdateService 接收 w（响应）及 r（服务编辑请求），无返回值。编辑失效或目标不可用时返回对应错误。
// 只对改变的项目标识要求新的授权，核对期间发生并发修改时由仓储条件更新拒绝覆盖。
func (m *Module) handleUpdateService(w http.ResponseWriter, r *http.Request) {
	in, err := decodeService(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := chi.URLParam(r, "id")
	base, err := m.st.serviceVersion(r.Context(), id)
	if err != nil {
		writeBindingError(w, err)
		return
	}
	// 旧客户端不带版本时只允许保留原关联。否则旧表单可能误解绑或覆盖用户后来选定的项目。
	if (in.UpdatedAt.IsZero() && strings.TrimSpace(in.ProjectID) != base.project) ||
		(!in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(base.updated)) {
		writeBindingError(w, errServiceChanged)
		return
	}
	if err = m.checkProjectBinding(r.Context(), base.project, in.ProjectID); err != nil {
		writeBindingError(w, err)
		return
	}
	svc, err := m.st.updateServiceVersion(id, in, base)
	if errors.Is(err, errServiceChanged) {
		writeBindingError(w, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, m.sampleOne(r.Context(), svc, nil))
}

func (m *Module) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	svc, err := m.st.GetLocalService(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	// Processes dashbord spawned would otherwise become unmanaged orphans; system services are left untouched.
	if r.URL.Query().Get("stop") == "1" || svc.Kind == LocalKindProcess {
		if p, ok := m.provider(svc.Kind); ok && p.Available() {
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			_ = p.Control(ctx, svc, "stop")
			cancel()
		}
	}
	if err := m.st.DeleteLocalService(svc.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.sup.Forget(svc.ID)
	m.forgetSniff(svc.ID)
	m.forgetAbout(svc.ID)
	m.mu.Lock()
	delete(m.snaps, svc.ID)
	delete(m.hist, svc.ID)
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleControl(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !validActions[body.Action] {
		writeErr(w, http.StatusBadRequest, errors.New("action 必须是 start / stop / restart / enable / disable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := p.Control(ctx, svc, body.Action); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrSudoRequired) {
			code = http.StatusForbidden
		}
		writeErr(w, code, err)
		return
	}
	// Give the service a moment to transition before reporting the new state.
	time.Sleep(400 * time.Millisecond)
	snap := m.sampleOne(r.Context(), svc, nil)
	m.kick()
	writeJSON(w, http.StatusOK, snap)
}

func (m *Module) servicePIDs(ctx context.Context, svc *LocalService, p Provider) ([]int32, *procTable, error) {
	st, err := p.Status(ctx, svc)
	if err != nil {
		return nil, nil, err
	}
	t := m.col.table(ctx)
	return t.expand(st.PIDs), t, nil
}

func (m *Module) handleProcesses(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	pids, t, err := m.servicePIDs(r.Context(), svc, p)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, m.col.procInfos(r.Context(), pids, t))
}

func (m *Module) handleSignal(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	pid, err := strconv.Atoi(chi.URLParam(r, "pid"))
	if err != nil || pid <= 1 {
		writeErr(w, http.StatusBadRequest, errors.New("非法的 PID"))
		return
	}
	var body struct {
		Signal string `json:"signal"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sig := map[string]syscall.Signal{"TERM": syscall.SIGTERM, "KILL": syscall.SIGKILL, "HUP": syscall.SIGHUP, "INT": syscall.SIGINT}[strings.ToUpper(body.Signal)]
	if sig == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("signal 必须是 TERM / KILL / HUP / INT"))
		return
	}
	pids, _, err := m.servicePIDs(r.Context(), svc, p)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	allowed := false
	for _, x := range pids {
		if int(x) == pid {
			allowed = true
		}
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, errors.New("该进程不属于此服务的进程树"))
		return
	}
	if err := signalPIDs(r.Context(), m.r, []int{pid}, sig); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m.kick()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleMetrics(w http.ResponseWriter, r *http.Request) {
	m.touch()
	writeJSON(w, http.StatusOK, map[string]any{"points": m.history(chi.URLParam(r, "id"))})
}

func (m *Module) handleInspect(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	ins, ok := p.(Inspector)
	if !ok {
		writeErr(w, http.StatusBadRequest, ErrUnsupported)
		return
	}
	doc, err := ins.Inspect(r.Context(), svc)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (m *Module) handleAbout(w http.ResponseWriter, r *http.Request) {
	m.touch()
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, m.about(r.Context(), p, svc, r.URL.Query().Get("refresh") == "1"))
}

func (m *Module) handleListConfig(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, m.cfg.statAll(r.Context(), allowedConfigFiles(r.Context(), p, svc, m.detectConfigs(r.Context(), p, svc, true))))
}

func (m *Module) handleReadConfig(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	cf, err := findAllowed(allowedConfigFiles(r.Context(), p, svc, m.detectConfigs(r.Context(), p, svc, false)), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	if err := m.cfg.read(r.Context(), cf); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrSudoRequired) {
			code = http.StatusForbidden
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, cf)
}

func (m *Module) handleWriteConfig(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		MTime   string `json:"mtime"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cf, err := findAllowed(allowedConfigFiles(r.Context(), p, svc, m.detectConfigs(r.Context(), p, svc, false)), body.Path)
	if err != nil {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	if err := m.cfg.write(r.Context(), cf, body.Content, body.MTime); err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, ErrConfigConflict):
			code = http.StatusConflict
		case errors.Is(err, ErrSudoRequired):
			code = http.StatusForbidden
		}
		writeErr(w, code, err)
		return
	}
	note := "配置已保存，重启服务后生效"
	if hook, ok := p.(ConfigWriteHook); ok {
		if n, err := hook.AfterConfigWrite(r.Context(), svc, cf.Path); err != nil {
			note = "配置已保存，但后续处理失败: " + err.Error()
		} else if n != "" {
			note = n
		}
	}
	fillStat(cf)
	writeJSON(w, http.StatusOK, map[string]any{"file": cf, "note": note})
}

func (m *Module) handleWSLogs(w http.ResponseWriter, r *http.Request) {
	svc, p, ok := m.loadService(w, r)
	if !ok {
		return
	}
	n := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("n")); err == nil && v > 0 && v <= 5000 {
		n = v
	}
	conn, err := wsx.WSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := wsx.NewWSWriter(conn)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()

	rc, err := p.Logs(ctx, svc, true, n)
	if err != nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
		return
	}
	defer rc.Close()
	_ = out.SendJSON(map[string]any{"type": "info", "message": "正在实时追踪日志: " + svc.Name})
	go func() {
		<-ctx.Done()
		_ = rc.Close()
	}()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if err := out.SendJSON(map[string]any{"type": "line", "message": sc.Text()}); err != nil {
			return
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		_ = out.SendJSON(map[string]any{"type": "error", "message": err.Error()})
	} else if ctx.Err() == nil {
		_ = out.SendJSON(map[string]any{"type": "info", "message": "日志流已结束"})
	}
}

// handleDiscoverAbout introduces a not-yet-managed candidate from the discover list.
func (m *Module) handleDiscoverAbout(w http.ResponseWriter, r *http.Request) {
	var c Candidate
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&c); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := m.previewAbout(r.Context(), c)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
