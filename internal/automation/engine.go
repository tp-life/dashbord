// Package automation implements the lightweight personal automation engine (F3 Phase 2):
// Trigger(EventType + Filter) -> Action(ToolRegistry AutoAction / push_notify + Template).
//
// Sync policy (AGENTS.md §1):
//   - Rules: stored in Tier 2 module_records (module_id="automation", collection="rules", LocalOnly=false),
//     automatically E2EE synced across devices via workbench's RecordsAdapter.
//   - Local engine switch & paused rule IDs: stored in app_settings["automation_local"] (excluded from sync).
//   - Execution history & dedup log: stored in cache.db automation_runs (excluded from sync).
package automation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
	"dashbord/modules/push"
)

const (
	recordModuleID        = "automation"
	recordCollectionRules = "rules"
	localSettingKey       = "automation_local"
	MaxRecursionDepth     = 2
	HardMaxRunsPerHour    = 60
)

var automationNamespaceUUID = uuid.MustParse("c9a2e9a4-7b1f-4d8e-9a3c-5f6e7d8c9b0a")

// FilterRule matches a field in the flattened event payload.
type FilterRule struct {
	Field string `json:"field"`
	Op    string `json:"op"` // "eq" | "neq" | "contains" | "prefix"
	Value string `json:"value"`
}

// TriggerSpec defines which event type and filter conditions activate a rule.
type TriggerSpec struct {
	EventType string       `json:"event_type"`
	Filters   []FilterRule `json:"filters,omitempty"`
}

// ActionSpec defines one safe ToolRegistry or push_notify action with Go template arguments.
type ActionSpec struct {
	Tool         string         `json:"tool"`
	ArgsTemplate map[string]any `json:"args_template"`
}

// Rule is a user-defined automation rule synced via module_records.
type Rule struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Enabled        bool         `json:"enabled"`
	Trigger        TriggerSpec  `json:"trigger"`
	Actions        []ActionSpec `json:"actions"`
	CooldownSec    int          `json:"cooldown_sec,omitempty"`
	MaxRunsPerHour int          `json:"max_runs_per_hour,omitempty"`
	UpdatedAt      time.Time    `json:"updated_at,omitempty"`
}

// LocalSettings controls whether this specific device executes synced automation rules.
type LocalSettings struct {
	EngineEnabled bool     `json:"engine_enabled"`
	PausedRuleIDs []string `json:"paused_rule_ids"`
}

// RunRecord is one local execution audit record stored in cache.db.
type RunRecord struct {
	ID          string    `json:"id"`
	RuleID      string    `json:"rule_id"`
	RuleName    string    `json:"rule_name"`
	EventType   string    `json:"event_type"`
	DedupKey    string    `json:"dedup_key"`
	Depth       int       `json:"depth"`
	Status      string    `json:"status"`
	ActionsJSON string    `json:"actions_json"`
	ErrorMsg    string    `json:"error_msg,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Module is the host-owned automation engine module.
type Module struct {
	st      *store.Store
	wb      *wbstore.Store
	reg     *toolregistry.Registry
	pushMod *push.Module
	bus     *events.Bus

	mu        sync.Mutex
	lastRun   map[string]time.Time
	hourRuns  map[string][]time.Time
	cancel    context.CancelFunc
	subscribed bool
}

func New(st *store.Store, wb *wbstore.Store, reg *toolregistry.Registry, pushMod *push.Module, bus *events.Bus) *Module {
	return &Module{
		st:       st,
		wb:       wb,
		reg:      reg,
		pushMod:  pushMod,
		bus:      bus,
		lastRun:  map[string]time.Time{},
		hourRuns: map[string][]time.Time{},
	}
}

func (m *Module) ID() string { return "automation" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "个人自动化引擎",
		Description:     "基于事件总线与安全工具目录的轻量 Trigger → Action 联动引擎（规则经 module_records 同步，本机可独立开关）",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
	}
}

func (m *Module) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	already := m.subscribed
	m.subscribed = true
	m.mu.Unlock()
	if !already && m.bus != nil {
		m.bus.Tap(func(ev events.Event) {
			go m.HandleEvent(runCtx, ev)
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
	return nil
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/automation/settings", m.handleGetSettings)
	r.Put("/automation/settings", m.handlePutSettings)
	r.Get("/automation/rules", m.handleListRules)
	r.Post("/automation/rules", m.handleSaveRule)
	r.Put("/automation/rules/{id}", m.handleUpdateRule)
	r.Delete("/automation/rules/{id}", m.handleDeleteRule)
	r.Post("/automation/rules/{id}/test", m.handleTestRule)
	r.Get("/automation/runs", m.handleListRuns)
	r.Delete("/automation/runs", m.handleClearRuns)
}

func (m *Module) GetLocalSettings() LocalSettings {
	out := LocalSettings{EngineEnabled: true, PausedRuleIDs: []string{}}
	ok, err := m.st.GetAppSettingJSON(localSettingKey, &out)
	if err != nil || !ok {
		return LocalSettings{EngineEnabled: true, PausedRuleIDs: []string{}}
	}
	if out.PausedRuleIDs == nil {
		out.PausedRuleIDs = []string{}
	}
	return out
}

func (m *Module) SaveLocalSettings(in LocalSettings) error {
	if in.PausedRuleIDs == nil {
		in.PausedRuleIDs = []string{}
	}
	return m.st.SaveAppSettingJSON(localSettingKey, in)
}

func (m *Module) ListRules() ([]Rule, error) {
	recs, _, err := m.wb.QueryModuleRecords(wbstore.ModuleRecordQuery{
		ModuleID:   recordModuleID,
		Collection: recordCollectionRules,
		Limit:      200,
	})
	if err != nil {
		return nil, err
	}
	out := make([]Rule, 0, len(recs))
	for _, rec := range recs {
		var r Rule
		if json.Unmarshal(rec.Data, &r) == nil {
			r.ID = rec.ID
			r.UpdatedAt = rec.UpdatedAt
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Module) SaveRule(r Rule) (Rule, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return Rule{}, errors.New("请填写规则名称")
	}
	r.Trigger.EventType = strings.TrimSpace(r.Trigger.EventType)
	if r.Trigger.EventType == "" {
		return Rule{}, errors.New("请选择触发事件类型")
	}
	if len(r.Actions) == 0 {
		return Rule{}, errors.New("至少配置一条执行动作")
	}
	for _, a := range r.Actions {
		if !m.isAllowedAction(a.Tool) {
			return Rule{}, fmt.Errorf("动作 %q 不在允许的安全自动化动作白名单内", a.Tool)
		}
	}
	if r.MaxRunsPerHour <= 0 || r.MaxRunsPerHour > HardMaxRunsPerHour {
		r.MaxRunsPerHour = 20
	}
	if r.CooldownSec < 0 {
		r.CooldownSec = 0
	}
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return Rule{}, err
	}
	rec, err := m.wb.PutModuleRecord(wbstore.ModuleRecordInput{
		ModuleID:   recordModuleID,
		Collection: recordCollectionRules,
		ID:         r.ID,
		Data:       raw,
		IdxStr1:    r.Trigger.EventType,
		SearchText: r.Name + " " + r.Trigger.EventType,
		LocalOnly:  false,
	}, false)
	if err != nil {
		return Rule{}, err
	}
	r.UpdatedAt = rec.UpdatedAt
	return r, nil
}

func (m *Module) DeleteRule(id string) error {
	_, err := m.wb.DeleteModuleRecord(recordModuleID, recordCollectionRules, id)
	return err
}

func (m *Module) isAllowedAction(toolName string) bool {
	if toolName == "push_notify" {
		return true
	}
	if m.reg == nil {
		return false
	}
	spec, ok := m.reg.Lookup(toolName)
	return ok && spec.AutoAction
}

// HandleEvent evaluates all matching rules against ev with recursion, dedup and rate-limit guards.
func (m *Module) HandleEvent(ctx context.Context, ev events.Event) {
	if ev.Type == "" || strings.HasSuffix(ev.Type, ".changed") || ev.Type == push.EventTypePushDesktop {
		return
	}
	local := m.GetLocalSettings()
	if !local.EngineEnabled {
		return
	}
	paused := map[string]bool{}
	for _, id := range local.PausedRuleIDs {
		paused[id] = true
	}

	rules, err := m.ListRules()
	if err != nil || len(rules) == 0 {
		return
	}
	fields, depth := flattenEvent(ev)
	for _, rule := range rules {
		if !rule.Enabled || paused[rule.ID] {
			continue
		}
		if rule.Trigger.EventType != ev.Type {
			continue
		}
		if !matchesFilters(fields, rule.Trigger.Filters) {
			continue
		}
		m.executeRule(ctx, rule, ev, fields, depth)
	}
}

func (m *Module) executeRule(ctx context.Context, rule Rule, ev events.Event, fields map[string]string, depth int) {
	dedupRaw := fields["dedup_key"]
	if dedupRaw == "" {
		dedupRaw = fmt.Sprintf("%s|%s|%s", ev.Type, ev.Summary, ev.Detail)
	}
	dedupKey := hashHex(rule.ID + "|" + dedupRaw)

	if depth >= MaxRecursionDepth {
		m.recordRun(RunRecord{
			RuleID: rule.ID, RuleName: rule.Name, EventType: ev.Type, DedupKey: dedupKey + ":" + uuid.NewString()[:8],
			Depth: depth, Status: "blocked_recursion", ErrorMsg: fmt.Sprintf("recursion depth %d >= %d", depth, MaxRecursionDepth),
		})
		return
	}
	if !m.allowRate(rule) {
		m.recordRun(RunRecord{
			RuleID: rule.ID, RuleName: rule.Name, EventType: ev.Type, DedupKey: dedupKey + ":" + uuid.NewString()[:8],
			Depth: depth, Status: "rate_limited", ErrorMsg: "rule cooldown or hourly limit reached",
		})
		return
	}
	if m.hasDedup(rule.ID, dedupKey) {
		return
	}

	// Deterministic UUIDv5 ensures two synced devices reacting to the same event converge cleanly.
	detID := DeterministicID(rule.ID, dedupRaw)

	type actResult struct {
		Tool   string `json:"tool"`
		Status string `json:"status"`
		Error  string `json:"error,omitempty"`
	}
	results := make([]actResult, 0, len(rule.Actions))
	errCount := 0
	var lastErr string

	for i, act := range rule.Actions {
		if !m.isAllowedAction(act.Tool) {
			errCount++
			lastErr = "disallowed action: " + act.Tool
			results = append(results, actResult{Tool: act.Tool, Status: "denied", Error: lastErr})
			continue
		}
		rendered, err := renderArgsMap(act.ArgsTemplate, fields)
		if err != nil {
			errCount++
			lastErr = err.Error()
			results = append(results, actResult{Tool: act.Tool, Status: "error", Error: lastErr})
			continue
		}
		// Inject deterministic entity ID for notes_create if omitted.
		if act.Tool == "notes_create" {
			if _, hasID := rendered["id"]; !hasID {
				rendered["id"] = DeterministicID(rule.ID, fmt.Sprintf("%s:%d", dedupRaw, i))
			}
		}
		actCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var callErr error
		if act.Tool == "push_notify" {
			if m.pushMod != nil {
				_, callErr = m.pushMod.Notify(actCtx, push.NotifyMessage{
					Source:   "automation",
					Priority: strVal(rendered["priority"], "normal"),
					Title:    strVal(rendered["title"], rule.Name),
					Body:     strVal(rendered["body"], ev.Summary),
					URL:      strVal(rendered["url"], "/#home"),
				})
			}
		} else {
			rawArgs, _ := json.Marshal(rendered)
			_, callErr = m.reg.Execute(actCtx, toolregistry.CallContext{
				Channel: "automation",
				IdemKey: detID,
			}, act.Tool, rawArgs)
		}
		cancel()
		if callErr != nil {
			errCount++
			lastErr = callErr.Error()
			results = append(results, actResult{Tool: act.Tool, Status: "error", Error: lastErr})
		} else {
			results = append(results, actResult{Tool: act.Tool, Status: "ok"})
		}
	}

	status := "ok"
	if errCount == len(rule.Actions) {
		status = "error"
	} else if errCount > 0 {
		status = "partial_error"
	}
	actJSON, _ := json.Marshal(results)
	m.recordRun(RunRecord{
		RuleID:      rule.ID,
		RuleName:    rule.Name,
		EventType:   ev.Type,
		DedupKey:    dedupKey,
		Depth:       depth,
		Status:      status,
		ActionsJSON: string(actJSON),
		ErrorMsg:    lastErr,
	})
}

// DeterministicID derives a stable UUIDv5 from (ruleID, eventDedupKey) for cross-device convergence.
func DeterministicID(ruleID, eventDedupKey string) string {
	return uuid.NewSHA1(automationNamespaceUUID, []byte(ruleID+"|"+eventDedupKey)).String()
}

func (m *Module) allowRate(rule Rule) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if rule.CooldownSec > 0 {
		if last, ok := m.lastRun[rule.ID]; ok && now.Sub(last) < time.Duration(rule.CooldownSec)*time.Second {
			return false
		}
	}
	cutoff := now.Add(-time.Hour)
	recent := m.hourRuns[rule.ID][:0]
	for _, ts := range m.hourRuns[rule.ID] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	limit := rule.MaxRunsPerHour
	if limit <= 0 || limit > HardMaxRunsPerHour {
		limit = HardMaxRunsPerHour
	}
	if len(recent) >= limit {
		m.hourRuns[rule.ID] = recent
		return false
	}
	m.hourRuns[rule.ID] = append(recent, now)
	m.lastRun[rule.ID] = now
	return true
}

func (m *Module) hasDedup(ruleID, dedupKey string) bool {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return false
	}
	var n int
	_ = cdb.QueryRow(`SELECT COUNT(*) FROM automation_runs WHERE rule_id = ? AND dedup_key = ?`, ruleID, dedupKey).Scan(&n)
	return n > 0
}

func (m *Module) recordRun(r RunRecord) {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return
	}
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	if r.ActionsJSON == "" {
		r.ActionsJSON = "[]"
	}
	_, _ = cdb.Exec(`
		INSERT OR IGNORE INTO automation_runs
			(id, rule_id, rule_name, event_type, dedup_key, depth, status, actions_json, error_msg, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.RuleID, r.RuleName, r.EventType, r.DedupKey, r.Depth, r.Status, r.ActionsJSON, r.ErrorMsg, r.CreatedAt.UTC().Format(time.RFC3339Nano))
	cutoff := time.Now().UTC().Add(-14 * 24 * time.Hour).Format(time.RFC3339Nano)
	_, _ = cdb.Exec(`DELETE FROM automation_runs WHERE created_at < ?`, cutoff)
	_, _ = cdb.Exec(`DELETE FROM automation_runs WHERE id NOT IN (SELECT id FROM automation_runs ORDER BY created_at DESC LIMIT 500)`)
}

func (m *Module) ListRuns(limit int) ([]RunRecord, error) {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return []RunRecord{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := cdb.Query(`
		SELECT id, rule_id, rule_name, event_type, dedup_key, depth, status, actions_json, error_msg, created_at
		FROM automation_runs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunRecord{}
	for rows.Next() {
		var r RunRecord
		var ts string
		if rows.Scan(&r.ID, &r.RuleID, &r.RuleName, &r.EventType, &r.DedupKey, &r.Depth, &r.Status, &r.ActionsJSON, &r.ErrorMsg, &ts) == nil {
			if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
				r.CreatedAt = parsed
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	var actions []toolregistry.ToolSpec
	if m.reg != nil {
		for _, t := range m.reg.ListAll() {
			if t.AutoAction {
				actions = append(actions, t)
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"local":             m.GetLocalSettings(),
		"available_actions": actions,
	})
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in LocalSettings
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.SaveLocalSettings(in); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"local": m.GetLocalSettings()})
}

func (m *Module) handleListRules(w http.ResponseWriter, _ *http.Request) {
	rules, err := m.ListRules()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (m *Module) handleSaveRule(w http.ResponseWriter, r *http.Request) {
	var in Rule
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	saved, err := m.SaveRule(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, saved)
}

func (m *Module) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	var in Rule
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.ID = chi.URLParam(r, "id")
	saved, err := m.SaveRule(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	if err := m.DeleteRule(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleTestRule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var sample map[string]string
	_ = json.NewDecoder(r.Body).Decode(&sample)
	if sample == nil {
		sample = map[string]string{"title": "示例事件标题", "url": "https://example.com", "repo": "tp-life/dashbord"}
	}
	rules, err := m.ListRules()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, rule := range rules {
		if rule.ID == id {
			matched := matchesFilters(sample, rule.Trigger.Filters)
			previews := make([]map[string]any, 0, len(rule.Actions))
			for _, act := range rule.Actions {
				rendered, rerr := renderArgsMap(act.ArgsTemplate, sample)
				item := map[string]any{"tool": act.Tool, "args": rendered}
				if rerr != nil {
					item["error"] = rerr.Error()
				}
				previews = append(previews, item)
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"matched": matched, "actions": previews})
			return
		}
	}
	httpx.WriteErr(w, http.StatusNotFound, errors.New("规则不存在"))
}

func (m *Module) handleListRuns(w http.ResponseWriter, _ *http.Request) {
	runs, err := m.ListRuns(100)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (m *Module) handleClearRuns(w http.ResponseWriter, _ *http.Request) {
	if cdb := m.st.CacheDB(); cdb != nil {
		_, _ = cdb.Exec(`DELETE FROM automation_runs`)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func flattenEvent(ev events.Event) (map[string]string, int) {
	fields := map[string]string{
		"type":    ev.Type,
		"source":  ev.Source,
		"summary": ev.Summary,
		"detail":  ev.Detail,
	}
	depth := 0
	if ev.Payload != nil {
		b, err := json.Marshal(ev.Payload)
		if err == nil {
			var m map[string]any
			if json.Unmarshal(b, &m) == nil {
				for k, v := range m {
					if k == "automation_depth" {
						if f, ok := v.(float64); ok {
							depth = int(f)
						}
						continue
					}
					fields[k] = fmt.Sprint(v)
				}
			}
		}
	}
	return fields, depth
}

func matchesFilters(fields map[string]string, filters []FilterRule) bool {
	for _, f := range filters {
		got := fields[f.Field]
		switch strings.ToLower(f.Op) {
		case "eq", "":
			if !strings.EqualFold(got, f.Value) {
				return false
			}
		case "neq":
			if strings.EqualFold(got, f.Value) {
				return false
			}
		case "contains":
			if !strings.Contains(strings.ToLower(got), strings.ToLower(f.Value)) {
				return false
			}
		case "prefix":
			if !strings.HasPrefix(strings.ToLower(got), strings.ToLower(f.Value)) {
				return false
			}
		}
	}
	return true
}

var tmplFuncs = template.FuncMap{
	"trim":    strings.TrimSpace,
	"nowDate": func() string { return time.Now().Format("2006-01-02") },
}

func renderArgsMap(in map[string]any, data map[string]string) (map[string]any, error) {
	out := make(map[string]any, len(in))
	for k, v := range in {
		rv, err := renderAny(v, data)
		if err != nil {
			return nil, err
		}
		out[k] = rv
	}
	return out, nil
}

func renderAny(v any, data map[string]string) (any, error) {
	switch x := v.(type) {
	case string:
		if !strings.Contains(x, "{{") {
			return x, nil
		}
		t, err := template.New("arg").Funcs(tmplFuncs).Option("missingkey=zero").Parse(x)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, data); err != nil {
			return nil, err
		}
		return buf.String(), nil
	case []any:
		res := make([]any, 0, len(x))
		for _, item := range x {
			r, err := renderAny(item, data)
			if err != nil {
				return nil, err
			}
			res = append(res, r)
		}
		return res, nil
	case map[string]any:
		return renderArgsMap(x, data)
	default:
		return v, nil
	}
}

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

func strVal(v any, fallback string) string {
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}
