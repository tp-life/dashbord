// Package mcp exposes Dashbord's curated ToolRegistry and read-only Resources over the official
// Model Context Protocol (Streamable HTTP at /api/mcp and thin stdio proxy via `dashbord mcp-stdio`).
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
)

// Module mounts /api/mcp (Streamable HTTP MCP server) and /api/mcp/settings + /api/mcp/audit.
type Module struct {
	st         *store.Store
	reg        *toolregistry.Registry
	tokens     *apitokens.Service
	bus        *events.Bus
	isServer   bool
	version    string
	httpServer *sdkmcp.StreamableHTTPHandler
}

type authCtxKey struct{}

type tokenIdentity struct {
	ID     string
	Hint   string
	Scopes []string
}

// New creates the host-owned MCP Server module.
func New(st *store.Store, reg *toolregistry.Registry, tokens *apitokens.Service, bus *events.Bus, isServer bool, version string) *Module {
	m := &Module{
		st:       st,
		reg:      reg,
		tokens:   tokens,
		bus:      bus,
		isServer: isServer,
		version:  version,
	}
	m.httpServer = sdkmcp.NewStreamableHTTPHandler(m.serverForRequest, &sdkmcp.StreamableHTTPOptions{
		Stateless: true,
	})
	return m
}

func (m *Module) ID() string   { return "mcp" }
func (m *Module) Close() error { return nil }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "MCP 接入服务",
		Description:     "将工作台精选能力与只读资源以标准 Model Context Protocol (MCP) 暴露给 Claude Code / Codex / Cursor",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
	}
}

func (m *Module) Mount(r chi.Router) {
	// Streamable HTTP MCP protocol endpoint (reached via dbt_ MCP-scoped bearer token).
	r.Handle("/mcp", http.HandlerFunc(m.handleMCP))

	// Panel-only management endpoints (protected by panel session auth; excluded from scopedRoutes).
	r.Get("/mcp/settings", m.handleGetSettings)
	r.Put("/mcp/settings", m.handlePutSettings)
	r.Get("/mcp/audit", m.handleGetAudit)
	r.Delete("/mcp/audit", m.handleClearAudit)
}

func (m *Module) handleMCP(w http.ResponseWriter, r *http.Request) {
	localCfg, err := m.st.GetMCPLocalSettings()
	if err != nil || !localCfg.Enabled {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("MCP 服务未在本机启用，请在「设置 › MCP 接入」中开启"))
		return
	}
	rawTok := bearerToken(r)
	if rawTok == "" {
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("缺少 MCP 接入令牌（Authorization: Bearer dbt_...）"))
		return
	}
	if m.tokens == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("令牌服务未初始化"))
		return
	}
	tok, err := m.tokens.Verify(rawTok, "")
	if err != nil || tok == nil || !hasAnyMCPScope(tok.Scopes) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("令牌无效或缺少 MCP 权限作用域（需要 mcp:read / mcp:write / mcp:<module>:*）"))
		return
	}

	id := tokenIdentity{ID: tok.ID, Hint: tok.Hint, Scopes: tok.Scopes}
	ctx := context.WithValue(r.Context(), authCtxKey{}, id)
	m.httpServer.ServeHTTP(w, r.WithContext(ctx))
}

func (m *Module) serverForRequest(r *http.Request) *sdkmcp.Server {
	id, ok := r.Context().Value(authCtxKey{}).(tokenIdentity)
	if !ok {
		return nil
	}
	ver := m.version
	if ver == "" {
		ver = "dev"
	}
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    "dashbord",
		Version: ver,
	}, nil)

	// Register only the tools authorized for this token's scopes & enabled modules.
	for _, spec := range m.reg.ListForMCP(id.Scopes) {
		toolSpec := spec
		srv.AddTool(&sdkmcp.Tool{
			Name:        toolSpec.Name,
			Description: toolSpec.Description,
			InputSchema: toolSpec.InputSchema,
		}, func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			var rawArgs json.RawMessage
			if req != nil && req.Params != nil && len(req.Params.Arguments) > 0 {
				rawArgs = req.Params.Arguments
			}
			call := toolregistry.CallContext{
				Channel:   "mcp",
				TokenID:   id.ID,
				TokenHint: id.Hint,
				Scopes:    id.Scopes,
			}
			res, err := m.reg.Execute(ctx, call, toolSpec.Name, rawArgs)
			if err != nil {
				return errorToolResult(err), nil
			}
			b, merr := json.MarshalIndent(res, "", "  ")
			if merr != nil {
				return errorToolResult(merr), nil
			}
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{
					&sdkmcp.TextContent{Text: string(b)},
				},
			}, nil
		})
	}

	// Register v1 read-only Resources when token holds read access.
	m.registerResources(srv, id)
	return srv
}

func (m *Module) registerResources(srv *sdkmcp.Server, id tokenIdentity) {
	// 1. dashbord://today — aggregated daily snapshot.
	if hasScope(id.Scopes, "mcp:read") || hasScope(id.Scopes, "mcp:write") {
		srv.AddResource(&sdkmcp.Resource{
			URI:         "dashbord://today",
			Name:        "today",
			Title:       "今日工作台快照",
			Description: "Aggregated today snapshot: upcoming schedule, today/overdue todos, due flashcards and GitHub inbox summary.",
			MIMEType:    "application/json",
		}, func(ctx context.Context, _ *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			call := toolregistry.CallContext{Channel: "mcp", TokenID: id.ID, TokenHint: id.Hint, Scopes: id.Scopes}
			snap := map[string]any{"date": time.Now().Format("2006-01-02")}
			if v, err := m.reg.Execute(ctx, call, "schedule_upcoming", json.RawMessage(`{"days":2}`)); err == nil {
				snap["upcoming"] = v
			}
			if v, err := m.reg.Execute(ctx, call, "schedule_list_todos", json.RawMessage(`{"view":"today"}`)); err == nil {
				snap["todos_today"] = v
			}
			if v, err := m.reg.Execute(ctx, call, "practice_due_summary", json.RawMessage(`{}`)); err == nil {
				snap["practice_due"] = v
			}
			if v, err := m.reg.Execute(ctx, call, "github_inbox_summary", json.RawMessage(`{}`)); err == nil {
				snap["github_inbox"] = v
			}
			b, _ := json.MarshalIndent(snap, "", "  ")
			return &sdkmcp.ReadResourceResult{
				Contents: []*sdkmcp.ResourceContents{{
					URI:      "dashbord://today",
					MIMEType: "application/json",
					Text:     string(b),
				}},
			}, nil
		})
	}

	// 2. dashbord://notes/{id} — single unlocked, non-AI-excluded note Markdown.
	if spec, ok := m.reg.Lookup("notes_read"); ok && toolregistry.MCPAllowed(id.Scopes, spec) {
		srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
			URITemplate: "dashbord://notes/{id}",
			Name:        "note",
			Title:       "笔记正文（Markdown）",
			Description: "Read one unlocked, non-AI-excluded note as Markdown by ID.",
			MIMEType:    "text/markdown",
		}, func(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			noteID := strings.TrimPrefix(req.Params.URI, "dashbord://notes/")
			args, _ := json.Marshal(map[string]string{"id": strings.TrimSpace(noteID)})
			call := toolregistry.CallContext{Channel: "mcp", TokenID: id.ID, TokenHint: id.Hint, Scopes: id.Scopes}
			res, err := m.reg.Execute(ctx, call, "notes_read", args)
			if err != nil {
				return nil, err
			}
			b, _ := json.Marshal(res)
			var parsed struct {
				Title   string `json:"title"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(b, &parsed)
			md := parsed.Content
			if parsed.Title != "" {
				md = "# " + parsed.Title + "\n\n" + md
			}
			return &sdkmcp.ReadResourceResult{
				Contents: []*sdkmcp.ResourceContents{{
					URI:      req.Params.URI,
					MIMEType: "text/markdown",
					Text:     md,
				}},
			}, nil
		})
	}

	// 3. dashbord://projects/{id} — single project overview JSON.
	if spec, ok := m.reg.Lookup("projects_get"); ok && toolregistry.MCPAllowed(id.Scopes, spec) {
		srv.AddResourceTemplate(&sdkmcp.ResourceTemplate{
			URITemplate: "dashbord://projects/{id}",
			Name:        "project",
			Title:       "项目概览",
			Description: "Read one project's overview, milestones and linked note info by ID.",
			MIMEType:    "application/json",
		}, func(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			projID := strings.TrimPrefix(req.Params.URI, "dashbord://projects/")
			args, _ := json.Marshal(map[string]string{"id": strings.TrimSpace(projID)})
			call := toolregistry.CallContext{Channel: "mcp", TokenID: id.ID, TokenHint: id.Hint, Scopes: id.Scopes}
			res, err := m.reg.Execute(ctx, call, "projects_get", args)
			if err != nil {
				return nil, err
			}
			b, _ := json.MarshalIndent(res, "", "  ")
			return &sdkmcp.ReadResourceResult{
				Contents: []*sdkmcp.ResourceContents{{
					URI:      req.Params.URI,
					MIMEType: "application/json",
					Text:     string(b),
				}},
			}, nil
		})
	}
}

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	localCfg, err := m.st.GetMCPLocalSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	prefs, err := m.st.GetMCPPrefs()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"local":       localCfg,
		"prefs":       prefs,
		"server_mode": m.isServer,
		"tools":       m.reg.ListAll(),
		"resources": []map[string]string{
			{"uri": "dashbord://today", "title": "今日工作台快照"},
			{"uri": "dashbord://notes/{id}", "title": "单篇未加锁笔记正文"},
			{"uri": "dashbord://projects/{id}", "title": "项目概览与里程碑"},
		},
	})
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled         *bool    `json:"enabled"`
		DisabledModules []string `json:"disabled_modules"`
		HasDisabled     bool     `json:"has_disabled_modules"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Enabled != nil {
		if err := m.st.SaveMCPLocalSettings(store.MCPLocalSettings{Enabled: *body.Enabled}); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if body.HasDisabled || body.DisabledModules != nil {
		if err := m.st.SaveMCPPrefs(store.MCPPrefs{DisabledModules: body.DisabledModules}); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if m.bus != nil {
			m.bus.Publish(events.Event{Type: events.TypePreferencesChanged, Source: "mcp"})
		}
	}
	m.handleGetSettings(w, r)
}

func (m *Module) handleGetAudit(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.ListMCPAudit(100)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": list})
}

func (m *Module) handleClearAudit(w http.ResponseWriter, _ *http.Request) {
	if err := m.st.ClearMCPAudit(); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func errorToolResult(err error) *sdkmcp.CallToolResult {
	payload := map[string]any{"error": err.Error()}
	var ce *toolregistry.CodedError
	if errors.As(err, &ce) {
		payload["error_code"] = ce.Code
		if ce.Code == toolregistry.ErrCodeNoteLocked {
			payload["locked"] = true
		}
		if ce.Code == toolregistry.ErrCodeNoteAIExcluded {
			payload["ai_exclude"] = true
		}
	}
	b, _ := json.Marshal(payload)
	return &sdkmcp.CallToolResult{
		IsError: true,
		Content: []sdkmcp.Content{
			&sdkmcp.TextContent{Text: string(b)},
		},
	}
}

func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func hasScope(scopes []string, want string) bool {
	want = strings.ToLower(want)
	for _, s := range scopes {
		if strings.ToLower(strings.TrimSpace(s)) == want {
			return true
		}
	}
	return false
}

func hasAnyMCPScope(scopes []string) bool {
	for _, s := range scopes {
		low := strings.ToLower(strings.TrimSpace(s))
		if low == "mcp:read" || low == "mcp:write" || strings.HasPrefix(low, "mcp:") {
			return true
		}
	}
	return false
}

var _ = fmt.Sprintf
