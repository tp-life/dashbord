// 个人自动化只消费事件与安全动作协议。规则含失败策略跟随已有加密记录同步，本机开关、回执和执行日志均不参与跨端合并。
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
	"reflect"
	"slices"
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

// Rule 是现有加密同步规则。旧记录缺少失败开关时保持失败后继续，避免改变既有执行语义。
type Rule struct {
	StopOnFailure  bool         `json:"stop_on_failure,omitempty"`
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

// NotificationV1 是本地通知请求，不暴露推送模块实现或通道配置。
type NotificationV1 struct{ Source, Priority, Title, Body, URL, Tag string }

// NotifyV1 输入调用上下文与版本化请求，返回投递摘要或能力错误。适配器由宿主注册。
type NotifyV1 func(context.Context, NotificationV1) (string, error)

// Module 持有本机执行状态，同一工作流事件在运行中最多有一个执行者。
type Module struct {
	// ReportV1 仅在组合根创建时注入。参数为事件标识和各脱敏动作终态，不转发地址、密钥、错误详情或工具输入。
	ReportV1 func(string, map[string]string)
	st       *store.Store
	wb       *wbstore.Store
	reg      *toolregistry.Registry
	notify   NotifyV1
	running  sync.Map
	bus      *events.Bus

	mu         sync.Mutex
	lastRun    map[string]time.Time
	hourRuns   map[string][]time.Time
	cancel     context.CancelFunc
	subscribed bool
}

// New 输入本机存储、同步记录仓、工具目录、可选通知端口和事件总线，返回未启动的引擎，不执行外部操作。
func New(st *store.Store, wb *wbstore.Store, reg *toolregistry.Registry, notify NotifyV1, bus *events.Bus) *Module {
	return &Module{
		st:       st,
		wb:       wb,
		reg:      reg,
		notify:   notify,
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
	r.Post("/automation/preview", m.handlePreview)
	r.Get("/automation/runs", m.handleListRuns)
	r.Delete("/automation/runs", m.handleClearRuns)
}

// GetLocalSettings 无参数，返回本机执行权限。首次使用沿用默认开关，读取异常时拒绝执行，避免故障绕过暂停。
func (m *Module) GetLocalSettings() LocalSettings {
	out := LocalSettings{EngineEnabled: true, PausedRuleIDs: []string{}}
	ok, err := m.st.GetAppSettingJSON(localSettingKey, &out)
	if err != nil {
		return LocalSettings{}
	}
	if !ok {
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

// authorized 输入已匹配的规则快照，返回执行前的本机授权。两次只读查询不跨工具调用持锁，以免动作自身修改规则时死锁。
// 记录消失、解析失败、时间或内容变化均终止旧计划，即使相邻编辑恰好发生在同一时间精度内。
func (m *Module) authorized(rule Rule) bool {
	rec, err := m.wb.GetModuleRecord(recordModuleID, recordCollectionRules, rule.ID, false)
	if err != nil || rec == nil {
		return false
	}
	var current Rule
	if json.Unmarshal(rec.Data, &current) != nil {
		return false
	}
	current.ID = rec.ID
	current.UpdatedAt = rec.UpdatedAt
	local := m.GetLocalSettings()
	return current.Enabled && reflect.DeepEqual(rule, current) && local.EngineEnabled && !slices.Contains(local.PausedRuleIDs, rule.ID)
}

// isAllowedAction 输入工具标识，返回当前目录是否显式允许自动执行，无外部错误。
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

// HandleEvent 输入执行上下文和事件，无返回值。暂停、限频和动作错误通过本机回执说明，不把回执再次发布给工作流。
func (m *Module) HandleEvent(ctx context.Context, ev events.Event) {
	if ctx.Err() != nil || ev.Type == "" || strings.HasSuffix(ev.Type, ".changed") || ev.Type == "push.desktop" {
		return
	}
	fields, depth := flattenEvent(ev)
	results := map[string]string{}
	if id := fields["event_id"]; len(id) == 32 && m.ReportV1 != nil && (ev.Type == "market.alert" || ev.Type == "market.source.v1") {
		defer m.ReportV1(id, results)
	}
	local := m.GetLocalSettings()
	if !local.EngineEnabled {
		results["automation"] = "paused"
		return
	}
	paused := map[string]bool{}
	for _, id := range local.PausedRuleIDs {
		paused[id] = true
	}

	rules, err := m.ListRules()
	if err != nil {
		results["automation"] = "failed"
		return
	}
	matched := false
	for _, rule := range rules {
		if rule.Trigger.EventType != ev.Type {
			continue
		}
		if !matchesFilters(fields, rule.Trigger.Filters) {
			continue
		}
		matched = true
		key := "automation/" + hashHex(rule.ID)[:12]
		if !rule.Enabled || paused[rule.ID] {
			results[key] = "paused"
			continue
		}
		m.executeRule(ctx, rule, ev, fields, depth, results)
	}
	if !matched {
		results["automation"] = "unmatched"
	}
}

// executeRule 输入执行上下文、规则、事件、字段、递归深度和动作状态集合，无返回值。失败写入运行记录，未知外部结果不自动重试。
func (m *Module) executeRule(ctx context.Context, rule Rule, ev events.Event, fields map[string]string, depth int, outcomes map[string]string) {
	// 输入动作结果集合，仅收集固定枚举。并发重复或历史命中不产生第二份外部动作。
	key := "automation/" + hashHex(rule.ID)[:12]

	dedupRaw := fields["dedup_key"]
	if dedupRaw == "" {
		dedupRaw = fmt.Sprintf("%s|%s|%s", ev.Type, ev.Summary, ev.Detail)
	}
	dedupKey := hashHex(rule.ID + "|" + dedupRaw)

	if depth >= MaxRecursionDepth {
		outcomes[key] = "denied"
		m.recordRun(RunRecord{
			RuleID: rule.ID, RuleName: rule.Name, EventType: ev.Type, DedupKey: dedupKey + ":" + uuid.NewString()[:8],
			Depth: depth, Status: "blocked_recursion", ErrorMsg: fmt.Sprintf("recursion depth %d >= %d", depth, MaxRecursionDepth),
		})
		return
	}
	// 在检查本机执行日志之前先占用本事件，避免两个并发重投一起通过去重检查。运行结束后释放，不跨外部调用持锁。
	if _, busy := m.running.LoadOrStore(dedupKey, true); busy {
		return
	}
	defer m.running.Delete(dedupKey)
	if m.hasDedup(rule.ID, dedupKey) {
		return
	}
	if !m.allowRate(rule) {
		outcomes[key] = "limited"
		m.recordRun(RunRecord{
			RuleID: rule.ID, RuleName: rule.Name, EventType: ev.Type, DedupKey: dedupKey + ":" + uuid.NewString()[:8],
			Depth: depth, Status: "rate_limited", ErrorMsg: "rule cooldown or hourly limit reached",
		})
		return
	}

	type actResult struct {
		Tool   string `json:"tool"`
		Status string `json:"status"`
		Error  string `json:"error,omitempty"`
	}
	results := make([]actResult, 0, len(rule.Actions))
	errCount := 0
	var lastErr string

	for i, act := range rule.Actions {
		// 已产生外部副作用的前序步骤不能回滚。停止策略只跳过后续动作，仍逐项记录，避免用户误以为全部执行。
		if rule.StopOnFailure && errCount > 0 {
			results = append(results, actResult{Tool: act.Tool, Status: "skipped"})
			continue
		}
		// 上一步可能等待了十秒，期间用户或同步端可撤回授权。撤销不受普通失败继续策略影响。
		if ctx.Err() != nil || !m.authorized(rule) {
			errCount++
			lastErr = "执行已取消、规则变更或本机授权已撤销"
			for _, remaining := range rule.Actions[i:] {
				results = append(results, actResult{Tool: remaining.Tool, Status: "denied", Error: lastErr})
			}
			break
		}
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
		// 行情源已经通过统一推送处理同一事件。自动化不得再次以其他来源绕过静音，其他授权动作仍独立执行。
		if act.Tool == "push_notify" && (ev.Type == "market.alert" || ev.Type == "market.source.v1") && fields["event_id"] != "" {
			results = append(results, actResult{Tool: act.Tool, Status: "shared_delivery"})
			continue
		}
		// 动作位置参与幂等身份，避免同一流程的两次独立写入共用一个工具键。十秒到期后只记录错误。
		detID := DeterministicID(rule.ID, fmt.Sprintf("%s:%d:%s", dedupRaw, i, act.Tool))
		actCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var callErr error
		if act.Tool == "push_notify" {
			if m.notify == nil {
				callErr = errors.New("通知能力不可用")
			} else {
				_, callErr = m.notify(actCtx, NotificationV1{Tag: detID,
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
			state := "error"
			if errors.Is(callErr, context.DeadlineExceeded) || errors.Is(callErr, context.Canceled) {
				state = "unknown"
			}
			results = append(results, actResult{Tool: act.Tool, Status: state, Error: lastErr})
		} else {
			results = append(results, actResult{Tool: act.Tool, Status: "ok"})
		}
	}

	status := "ok"
	// 停止后未执行的步骤不应计为成功。只有实际成功或复用推送后出现失败才是部分成功。
	if errCount > 0 && !slices.ContainsFunc(results, func(r actResult) bool { return r.Status == "ok" || r.Status == "shared_delivery" }) {
		status = "error"
	} else if errCount > 0 {
		status = "partial_error"
	}
	for i, result := range results {
		state := result.Status
		if state == "error" {
			state = "failed"
		} else if state == "shared_delivery" {
			state = "shared"
		}
		outcomes[fmt.Sprintf("%s/%d", key, i+1)] = state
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

// allowRate 输入工作流，返回是否取得一次执行额度。锁内同时完成冷却与计数检查，避免并发事件分别通过。
// 首次触发从本机审计库恢复仍在窗口内的执行记录。单次只读查询无需写事务，读取失败时暂缓执行。
func (m *Module) allowRate(rule Rule) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if _, loaded := m.hourRuns[rule.ID]; !loaded && (rule.Trigger.EventType == "market.alert" || rule.Trigger.EventType == "market.source.v1") {
		if !m.restoreRate(rule.ID, now) {
			return false
		}
	}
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

// restoreRate 输入规则 ID 和时钟，返回本机最近执行是否成功载入。调用方持锁，同一进程只在首次触发读取。
// 仅扫描真正尝试执行的记录，限频或递归阻断不应延长原有冷却。先收集再整体替换，避免半次读取留下错误额度。
func (m *Module) restoreRate(id string, now time.Time) bool {
	db := m.st.CacheDB()
	if db == nil {
		return false
	}
	rows, err := db.Query(`SELECT created_at FROM automation_runs WHERE rule_id=? AND status IN ('ok','partial_error','error') ORDER BY created_at DESC LIMIT ?`, id, HardMaxRunsPerHour)
	if err != nil {
		return false
	}
	defer rows.Close()
	var recent []time.Time
	var last time.Time
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			return false
		}
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return false
		}
		if at.After(last) {
			last = at
		}
		if now.Sub(at) < time.Hour {
			recent = append(recent, at)
		}
	}
	if rows.Err() != nil {
		return false
	}
	m.hourRuns[id] = recent
	m.lastRun[id] = last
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

// handleTestRule 输入 HTTP 响应和请求，仅渲染动作参数与当前权限，不写入、不投递；读取失败返回错误状态。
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
			httpx.WriteJSON(w, http.StatusOK, m.preview(rule, sample))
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
		default:
			// 未识别的过滤运算不能当作无条件匹配，尤其是从新版本同步到旧设备的规则。
			return false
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

// preview 输入草稿和事件样本，返回过滤结果、渲染参数与当前动作授权。只调用渲染器和目录，不占用限频额度，不执行任何工具。
func (m *Module) preview(rule Rule, sample map[string]string) map[string]any {
	previews := make([]map[string]any, 0, len(rule.Actions))
	for _, act := range rule.Actions {
		rendered, err := renderArgsMap(act.ArgsTemplate, sample)
		item := map[string]any{"tool": act.Tool, "args": rendered, "allowed": m.isAllowedAction(act.Tool)}
		if act.Tool == "push_notify" && (rule.Trigger.EventType == "market.alert" || rule.Trigger.EventType == "market.source.v1") {
			item["delivery"] = "复用行情通知，遵循本机来源开关与免打扰"
		}
		if err != nil {
			item["error"] = err.Error()
		}
		previews = append(previews, item)
	}
	return map[string]any{"matched": matchesFilters(sample, rule.Trigger.Filters), "actions": previews}
}

// handlePreview 接受 HTTP 响应和未保存规则的模拟请求，无返回值。限制请求大小并拒绝空动作；不读取标的私有配置。
func (m *Module) handlePreview(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Rule   Rule
		Sample map[string]string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&input) != nil || len(input.Rule.Actions) == 0 || input.Sample == nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请提供动作与事件样本"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.preview(input.Rule, input.Sample))
}
