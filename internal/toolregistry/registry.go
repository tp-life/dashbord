// Package toolregistry provides the unified flagship tool catalog, JSON Schema reflection,
// privacy guardrails (locked / ai_exclude / no-delete / no-privileged) and local audit logging
// shared by F1 (MCP Server), F3 (Automation Engine) and F5 (Workbench Copilot).
package toolregistry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/invopop/jsonschema"
	"github.com/tp-life/workbench/broker"

	"dashbord/internal/store"
)

// RiskLevel classifies whether a tool only reads or performs a controlled additive/state mutation.
type RiskLevel string

const (
	RiskRead  RiskLevel = "read"
	RiskWrite RiskLevel = "write"
)

var validToolNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// CodedError carries a stable machine-readable error code (e.g. ERR_NOTE_LOCKED).
type CodedError struct {
	Code    string
	Message string
}

func (e *CodedError) Error() string { return e.Message }

// Common structured error codes enforced by the registry.
const (
	ErrCodeDisabled       = "ERR_MCP_DISABLED"
	ErrCodePermission     = "ERR_PERMISSION_DENIED"
	ErrCodeNotFound       = "ERR_TOOL_NOT_FOUND"
	ErrCodeModuleDisabled = "ERR_MODULE_DISABLED"
	ErrCodeNoteLocked     = "ERR_NOTE_LOCKED"
	ErrCodeNoteAIExcluded = "ERR_NOTE_AI_EXCLUDED"
)

// CallContext carries caller identity and scope grants for permission and audit enforcement.
type CallContext struct {
	Channel   string // "mcp" | "copilot" | "automation"
	TokenID   string
	TokenHint string
	Scopes    []string
	IdemKey   string
}

// ToolSpec describes a single curated tool exposed through the registry.
type ToolSpec struct {
	// 外部工具只在本机已授权提供者可用时进入设置目录，不影响普通内置工具的禁用项管理。
	RequiresProvider bool                                                                              `json:"-"`
	Name             string                                                                            `json:"name"`
	CapabilityID     string                                                                            `json:"capability_id"`
	Module           string                                                                            `json:"module"`
	Title            string                                                                            `json:"title"`
	Description      string                                                                            `json:"description"`
	Risk             RiskLevel                                                                         `json:"risk"`
	MCPExposed       bool                                                                              `json:"mcp_exposed"`
	CopilotRead      bool                                                                              `json:"copilot_read"`
	AutoAction       bool                                                                              `json:"auto_action"`
	InputSchema      json.RawMessage                                                                   `json:"input_schema"`
	Invoke           func(ctx context.Context, call CallContext, rawArgs json.RawMessage) (any, error) `json:"-"`
}

// Registry holds all curated tools and enforces module switches, scope grants and audit logging.
type Registry struct {
	st            *store.Store
	broker        *broker.Broker
	moduleEnabled func(moduleID string) bool

	mu    sync.RWMutex
	tools map[string]ToolSpec
	order []string
}

// New creates a ToolRegistry bound to the flagship store and capability broker.
func New(st *store.Store, b *broker.Broker, moduleEnabled func(string) bool) *Registry {
	return &Registry{
		st:            st,
		broker:        b,
		moduleEnabled: moduleEnabled,
		tools:         map[string]ToolSpec{},
	}
}

// Register adds a ToolSpec after validating its MCP-safe name and non-privileged risk level.
func (r *Registry) Register(spec ToolSpec) error {
	if !validToolNameRe.MatchString(spec.Name) {
		return fmt.Errorf("invalid tool name %q: must match %s", spec.Name, validToolNameRe.String())
	}
	if spec.Risk != RiskRead && spec.Risk != RiskWrite {
		return fmt.Errorf("tool %q has unsupported risk %q", spec.Name, spec.Risk)
	}
	if len(spec.InputSchema) == 0 {
		spec.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[spec.Name]; !exists {
		r.order = append(r.order, spec.Name)
	}
	r.tools[spec.Name] = spec
	return nil
}

// SchemaFor reflects a clean inline JSON Schema from any Go request struct type.
func SchemaFor[T any]() json.RawMessage {
	reflector := &jsonschema.Reflector{
		DoNotReference:             true,
		ExpandedStruct:             true,
		AllowAdditionalProperties:  false,
		RequiredFromJSONSchemaTags: true,
	}
	var zero T
	t := reflect.TypeOf(zero)
	if t == nil || (t.Kind() == reflect.Struct && t.NumField() == 0) {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	sc := reflector.Reflect(zero)
	sc.Version = ""
	sc.ID = ""
	b, err := json.Marshal(sc)
	if err != nil {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return json.RawMessage(b)
}

// MCPAllowed reports whether scopes authorize calling spec.
func MCPAllowed(scopes []string, spec ToolSpec) bool {
	if !spec.MCPExposed {
		return false
	}
	has := map[string]bool{}
	for _, s := range scopes {
		has[strings.ToLower(strings.TrimSpace(s))] = true
	}
	mod := strings.ToLower(spec.Module)
	if spec.Risk == RiskWrite {
		return has["mcp:write"] || has["mcp:"+mod+":write"]
	}
	return has["mcp:read"] || has["mcp:write"] || has["mcp:"+mod+":read"] || has["mcp:"+mod+":write"]
}

func (r *Registry) isModuleAvailable(moduleID string, disabled map[string]bool) bool {
	if disabled[strings.ToLower(moduleID)] {
		return false
	}
	if moduleID == "workbench" {
		return true
	}
	if r.moduleEnabled != nil && !r.moduleEnabled(moduleID) {
		return false
	}
	return true
}

func (r *Registry) disabledModulesSet() map[string]bool {
	out := map[string]bool{}
	if r.st == nil {
		return out
	}
	if prefs, err := r.st.GetMCPPrefs(); err == nil {
		for _, m := range prefs.DisabledModules {
			out[strings.ToLower(m)] = true
		}
	}
	return out
}

// ListAll 无参数，按登记顺序返回本机设置可展示的工具。提供者缺失或状态读取失败时省略其可选工具。
func (r *Registry) ListAll() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		spec := r.tools[name]
		if spec.RequiresProvider && !broker.Available(r.broker, spec.CapabilityID) {
			continue
		}
		out = append(out, spec)
	}
	return out
}

// ListForMCP returns the tools currently visible to an MCP client holding scopes.
func (r *Registry) ListForMCP(scopes []string) []ToolSpec {
	disabled := r.disabledModulesSet()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		spec := r.tools[name]
		if !MCPAllowed(scopes, spec) {
			continue
		}
		if !r.isModuleAvailable(spec.Module, disabled) {
			continue
		}
		out = append(out, spec)
	}
	return out
}

// Lookup finds a tool by name.
func (r *Registry) Lookup(name string) (ToolSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Execute runs a tool by name with full scope checks, module gating, and audit logging.
func (r *Registry) Execute(ctx context.Context, call CallContext, name string, rawArgs json.RawMessage) (any, error) {
	start := time.Now()
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}
	spec, ok := r.Lookup(name)
	if !ok {
		err := &CodedError{Code: ErrCodeNotFound, Message: fmt.Sprintf("unknown tool %q", name)}
		r.recordAudit(call, ToolSpec{Name: name, Risk: RiskRead}, rawArgs, "denied", err, start)
		return nil, err
	}
	if call.Channel == "mcp" {
		if !MCPAllowed(call.Scopes, spec) {
			err := &CodedError{Code: ErrCodePermission, Message: fmt.Sprintf("token lacks scope for tool %q", name)}
			r.recordAudit(call, spec, rawArgs, "denied", err, start)
			return nil, err
		}
		if !r.isModuleAvailable(spec.Module, r.disabledModulesSet()) {
			err := &CodedError{Code: ErrCodeModuleDisabled, Message: fmt.Sprintf("module %q is disabled for MCP", spec.Module)}
			r.recordAudit(call, spec, rawArgs, "denied", err, start)
			return nil, err
		}
	}

	res, err := spec.Invoke(ctx, call, rawArgs)
	status := "ok"
	if err != nil {
		status = "error"
		var ce *CodedError
		if errors.As(err, &ce) && (ce.Code == ErrCodePermission || ce.Code == ErrCodeNoteLocked || ce.Code == ErrCodeNoteAIExcluded) {
			status = "denied"
		}
	}
	r.recordAudit(call, spec, rawArgs, status, err, start)
	return res, err
}

// recordAudit 接收调用身份、工具、参数、状态、错误和开始时间。无返回值，缓存不可用时跳过。
// 审计只写本机缓存，独立于业务事务；项目与聚合工具的任意参数都可能含敏感原文，整段省略。
func (r *Registry) recordAudit(call CallContext, spec ToolSpec, rawArgs json.RawMessage, status string, err error, start time.Time) {
	if r.st == nil {
		return
	}
	errCode := ""
	if err != nil {
		var ce *CodedError
		if errors.As(err, &ce) {
			errCode = ce.Code
		} else {
			errCode = "ERR_EXECUTION"
		}
	}
	if spec.Module == "projects" || spec.Module == "workbench" {
		rawArgs = nil
	}
	r.st.RecordMCPAudit(store.MCPAuditEntry{
		Channel:     call.Channel,
		TokenHint:   call.TokenHint,
		ToolName:    spec.Name,
		ModuleID:    spec.Module,
		Risk:        string(spec.Risk),
		ArgsSummary: redactArgs(rawArgs),
		Status:      status,
		ErrorCode:   errCode,
		DurationMs:  time.Since(start).Milliseconds(),
	})
}

func redactArgs(raw json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		s := strings.TrimSpace(string(raw))
		if len(s) > 256 {
			return s[:256] + "…"
		}
		return s
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		low := strings.ToLower(k)
		if strings.Contains(low, "password") || strings.Contains(low, "token") || strings.Contains(low, "secret") {
			parts = append(parts, k+"=[REDACTED]")
			continue
		}
		b, _ := json.Marshal(m[k])
		val := string(b)
		if len(val) > 96 {
			val = val[:96] + "…"
		}
		parts = append(parts, k+"="+val)
	}
	out := strings.Join(parts, ", ")
	if len(out) > 480 {
		return out[:480] + "…"
	}
	return out
}
