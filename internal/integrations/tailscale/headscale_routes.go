package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/store"
	"dashbord/modules/hostkit/headscale"
)

// ControlPlaneModule returns a builtin system module that mounts /api/network/profiles and
// /api/headscale/* so the Headscale control plane and shared control-server directory remain
// accessible even when the local Tailscale CLI connector is disabled.
func (t *Integration) ControlPlaneModule() module.Module {
	return &controlPlaneMod{t: t}
}

type controlPlaneMod struct {
	t *Integration
}

func (m *controlPlaneMod) ID() string   { return "headscale-cp" }
func (m *controlPlaneMod) Close() error { return nil }
func (m *controlPlaneMod) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "Headscale 控制面", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

func (m *controlPlaneMod) Mount(r chi.Router) {
	r.Get("/network/profiles", m.t.handleListProfiles)
	r.Post("/network/profiles", m.t.handleSaveProfile)
	r.Delete("/network/profiles/{id}", m.t.handleDeleteProfile)

	r.Get("/headscale/overview", m.t.handleHSOverview)
	r.Post("/headscale/mint-apikey", m.t.handleHSMintAPIKey)
	r.Post("/headscale/nodes/{nodeID}/rename", m.t.handleHSRenameNode)
	r.Post("/headscale/nodes/{nodeID}/tags", m.t.handleHSSetTags)
	r.Post("/headscale/nodes/{nodeID}/move", m.t.handleHSMoveNode)
	r.Post("/headscale/nodes/{nodeID}/expire", m.t.handleHSExpireNode)
	r.Delete("/headscale/nodes/{nodeID}", m.t.handleHSDeleteNode)
	r.Post("/headscale/routes/toggle", m.t.handleHSToggleRoute)
	r.Post("/headscale/users", m.t.handleHSCreateUser)
	r.Delete("/headscale/users/{userID}", m.t.handleHSDeleteUser)
	r.Get("/headscale/preauthkeys", m.t.handleHSListPAKs)
	r.Post("/headscale/preauthkeys", m.t.handleHSCreatePAK)
	r.Post("/headscale/preauthkeys/expire", m.t.handleHSExpirePAK)
	r.Get("/headscale/policy", m.t.handleHSGetPolicy)
	r.Put("/headscale/policy", m.t.handleHSSetPolicy)
}

func (t *Integration) resolveHeadscaleClient(profileID string) (*headscale.ControlClient, *store.TailscaleControlProfile, error) {
	if t.st == nil {
		return nil, nil, errors.New("存储不可用")
	}
	profiles, err := t.st.ListTailscaleControlProfiles()
	if err != nil {
		return nil, nil, err
	}
	var prof *store.TailscaleControlProfile
	profileID = strings.TrimSpace(profileID)
	for i := range profiles {
		if profileID != "" && profiles[i].ID == profileID {
			p := profiles[i]
			prof = &p
			break
		}
	}
	if prof == nil && profileID == "" && len(profiles) > 0 {
		// Pick first profile that has an API key or HeadscaleHostID, else first overall.
		for i := range profiles {
			if profiles[i].APIKey != "" || profiles[i].HeadscaleHostID != "" {
				p := profiles[i]
				prof = &p
				break
			}
		}
		if prof == nil {
			p := profiles[0]
			prof = &p
		}
	}

	cc := &headscale.ControlClient{}
	var target string
	if prof != nil {
		cc.ServerURL = prof.ServerURL
		cc.APIKey = prof.APIKey
		if prof.HeadscaleHostID != "" {
			target = connector.HostTarget(prof.HeadscaleHostID)
		}
	}
	// Fallback to local connector headscale_host (supports machine-local "local" override too).
	if target == "" {
		if c, err := t.st.GetConnector(ID); err == nil {
			if h := strings.TrimSpace(c.Settings["headscale_host"]); h != "" {
				if strings.EqualFold(h, "local") || strings.HasPrefix(h, "host:") {
					target = h
				} else {
					target = connector.HostTarget(h)
				}
			}
		}
	}
	if target != "" {
		if strings.EqualFold(target, connector.TargetLocal) && t.LocalAllowed != nil && !t.LocalAllowed() {
			return nil, prof, errors.New("当前服务器模式未开启本机执行能力，不允许在本机执行 headscale 命令")
		}
		if ex, err := t.commands.ResolveExecutor(target, t.HostBroker, t.local); err == nil {
			cc.Exec = ex
		}
	}
	if cc.Channel() == headscale.ChannelCLI && cc.Exec == nil {
		return nil, prof, errors.New("请先在控制面目录中配置 Headscale API Key，或关联 Headscale 所在主机")
	}
	return cc, prof, nil
}

func (t *Integration) handleHSOverview(w http.ResponseWriter, r *http.Request) {
	profileID := r.URL.Query().Get("profile_id")
	cc, prof, err := t.resolveHeadscaleClient(profileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	nodes, nerr := cc.ListNodes(ctx)
	if nerr != nil {
		fail(w, http.StatusBadGateway, nerr)
		return
	}
	routes, _ := cc.ListRoutes(ctx)
	users, _ := cc.ListUsers(ctx)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"channel":  cc.Channel(),
		"can_mint": cc.Exec != nil,
		"profile":  prof,
		"nodes":    nodes,
		"routes":   routes,
		"users":    users,
	})
}

func (t *Integration) handleHSMintAPIKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID  string `json:"profile_id"`
		Expiration string `json:"expiration"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in)
	cc, prof, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if prof == nil {
		fail(w, http.StatusBadRequest, errors.New("请先在控制面目录中添加 Headscale 控制服务器"))
		return
	}
	if cc.Exec == nil {
		fail(w, http.StatusBadRequest, errors.New("该控制面未关联可 SSH 执行的主机，无法自动签发 API Key；请手动填写 API Key"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	key, err := cc.MintAPIKey(ctx, in.Expiration)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	prof.APIKey = key
	saved, err := t.st.UpsertTailscaleControlProfile(*prof, false)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	t.ReloadFromStore()
	if t.Bus != nil {
		t.Bus.Publish(events.Event{Type: events.TypeTailscaleChanged, Source: ID, Summary: "已自动签发 Headscale API Key"})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": saved})
}

func (t *Integration) handleHSRenameNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
		Name      string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.RenameNode(ctx, chi.URLParam(r, "nodeID"), in.Name); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSSetTags(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string   `json:"profile_id"`
		Tags      []string `json:"tags"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.SetNodeTags(ctx, chi.URLParam(r, "nodeID"), in.Tags); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSMoveNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
		User      string `json:"user"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.MoveNode(ctx, chi.URLParam(r, "nodeID"), in.User); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSExpireNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in)
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.ExpireNode(ctx, chi.URLParam(r, "nodeID")); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSDeleteNode(w http.ResponseWriter, r *http.Request) {
	cc, _, err := t.resolveHeadscaleClient(r.URL.Query().Get("profile_id"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.DeleteNode(ctx, chi.URLParam(r, "nodeID")); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSToggleRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
		RouteID   string `json:"route_id"`
		NodeID    string `json:"node_id"`
		Prefix    string `json:"prefix"`
		Enable    bool   `json:"enable"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.SetRouteEnabled(ctx, in.RouteID, in.NodeID, in.Prefix, in.Enable); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSCreateUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
		Name      string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	u, err := cc.CreateUser(ctx, in.Name)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"user": u})
}

func (t *Integration) handleHSDeleteUser(w http.ResponseWriter, r *http.Request) {
	cc, _, err := t.resolveHeadscaleClient(r.URL.Query().Get("profile_id"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.DeleteUser(ctx, chi.URLParam(r, "userID"), r.URL.Query().Get("name")); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSListPAKs(w http.ResponseWriter, r *http.Request) {
	cc, _, err := t.resolveHeadscaleClient(r.URL.Query().Get("profile_id"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	keys, err := cc.ListPreAuthKeys(ctx, r.URL.Query().Get("user"), r.URL.Query().Get("user_id"))
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (t *Integration) handleHSCreatePAK(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID  string   `json:"profile_id"`
		User       string   `json:"user"`
		UserID     string   `json:"user_id"`
		Reusable   bool     `json:"reusable"`
		Ephemeral  bool     `json:"ephemeral"`
		Expiration string   `json:"expiration"`
		ACLTags    []string `json:"acl_tags"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	pk, err := cc.CreatePreAuthKey(ctx, headscale.CreatePreAuthKeyInput{
		User:       in.User,
		UserID:     in.UserID,
		Reusable:   in.Reusable,
		Ephemeral:  in.Ephemeral,
		Expiration: in.Expiration,
		ACLTags:    in.ACLTags,
	})
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"key": pk})
}

func (t *Integration) handleHSExpirePAK(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
		User      string `json:"user"`
		Key       string `json:"key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.ExpirePreAuthKey(ctx, in.User, in.Key); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (t *Integration) handleHSGetPolicy(w http.ResponseWriter, r *http.Request) {
	cc, _, err := t.resolveHeadscaleClient(r.URL.Query().Get("profile_id"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	policy, err := cc.GetPolicy(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"policy": policy, "channel": cc.Channel()})
}

func (t *Integration) handleHSSetPolicy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProfileID string `json:"profile_id"`
		Policy    string `json:"policy"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	cc, _, err := t.resolveHeadscaleClient(in.ProfileID)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := cc.SetPolicy(ctx, in.Policy); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

const (
	hsNodesFreshTTL = 20 * time.Second
	hsNodesStaleTTL = 2 * time.Minute
)

// CurrentHeadscaleNodes 在当前激活控制面属于已登记的 Headscale 服务时，返回该控制面注册节点列表。
// 仅匹配与 activeControlURL 相同的控制面，避免把其他控制面的节点混入当前组网视图；
// 使用短周期 SWR 缓存与 2.5 秒超时，避免首页与远程访问列表反复阻塞在控制面网络请求上。
func (t *Integration) CurrentHeadscaleNodes(ctx context.Context, activeControlURL string) []headscale.Node {
	if t.st == nil {
		return nil
	}
	norm := func(u string) string {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/")
	}
	want := norm(activeControlURL)
	if want == "" || strings.Contains(want, "controlplane.tailscale.com") {
		return nil
	}

	t.hsNodesMu.Lock()
	gen := t.hsNodesGen
	if t.hsNodesKey == want && !t.hsNodesAt.IsZero() {
		age := time.Since(t.hsNodesAt)
		if age < hsNodesFreshTTL {
			cp := append([]headscale.Node(nil), t.hsNodesVal...)
			t.hsNodesMu.Unlock()
			return cp
		}
		if age < hsNodesStaleTTL {
			cp := append([]headscale.Node(nil), t.hsNodesVal...)
			shouldRefresh := !t.hsNodesRefreshing
			if shouldRefresh {
				t.hsNodesRefreshing = true
			}
			t.hsNodesMu.Unlock()
			if shouldRefresh {
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
					defer cancel()
					nodes, ok := t.fetchHeadscaleNodesUncached(bgCtx, want)
					t.hsNodesMu.Lock()
					if t.hsNodesGen == gen {
						if ok {
							t.hsNodesKey = want
							t.hsNodesVal = nodes
							t.hsNodesAt = time.Now()
						}
						t.hsNodesRefreshing = false
					}
					t.hsNodesMu.Unlock()
				}()
			}
			return cp
		}
	}
	t.hsNodesMu.Unlock()

	nodes, ok := t.fetchHeadscaleNodesUncached(ctx, want)
	if !ok {
		return nil
	}
	t.hsNodesMu.Lock()
	if t.hsNodesGen == gen {
		t.hsNodesKey = want
		t.hsNodesVal = nodes
		t.hsNodesAt = time.Now()
		t.hsNodesRefreshing = false
	}
	t.hsNodesMu.Unlock()
	return append([]headscale.Node(nil), nodes...)
}

func (t *Integration) fetchHeadscaleNodesUncached(ctx context.Context, want string) ([]headscale.Node, bool) {
	norm := func(u string) string {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/")
	}
	profiles, err := t.st.ListTailscaleControlProfiles()
	if err != nil {
		return nil, false
	}
	var matchID string
	for _, p := range profiles {
		if norm(p.ServerURL) == want {
			matchID = p.ID
			break
		}
	}
	if matchID == "" {
		return nil, false
	}
	cc, _, err := t.resolveHeadscaleClient(matchID)
	if err != nil || cc == nil {
		return nil, false
	}
	qCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	nodes, err := cc.ListNodes(qCtx)
	if err != nil {
		return nil, false
	}
	return nodes, true
}
