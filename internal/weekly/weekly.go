// Package weekly 通过内核插槽汇总周期数据，通过版本化能力读写周报。
// 周报配置沿用 preferences，已保存的周报随 notes 同步，调度状态和本机报告不进入同步或备份。
package weekly

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/weekly/preferences"
	"dashbord/modules/hostkit/period"
)

// BlockID 保留已有首页块的标识，确保设备布局向后兼容。
const BlockID = "weekly-review"

// Module 编排宿主周期回顾，自身没有独立开关。
type Module struct {
	st        Repository
	reporters []module.Module

	AI *ai.Service
	// Broker 用于访问已授权的笔记和可选行情来源，缺席时仅保存在本机。
	Broker *broker.Broker
	Bus    *events.Bus
	Now    func() time.Time
	// FeatureEnabled 按当前设备的功能开关决定是否访问来源，未装配时默认可用。
	// 旗舰由内核负责解析首页块与功能的映射。
	FeatureEnabled func(id string) bool

	localMu    sync.Mutex
	weeklyMu   sync.Mutex
	weeklyStop chan struct{}
	weeklyDone chan struct{}

	// sectionsCache caches handleWeeklyCurrent's aggregated metrics per (window + authorized sources)
	// so repeated home loads avoid re-running ~15 module queries on every mount.
	secCacheMu  sync.Mutex
	secCacheKey string
	secCacheAt  time.Time
	secCacheVal []module.WeeklySection
	secInflight map[string]*weeklySectionsCall
}

type weeklySectionsCall struct {
	done chan struct{}
	val  []module.WeeklySection
}

const weeklySectionsCacheTTL = 60 * time.Second

// Repository 是周报所需的宿主端口，只能读取设置、本机状态和活动数量，不提供业务仓储或原始数据库。
type Repository interface {
	// GetWeeklyReviewSettings 无参数，返回可携带偏好及读取错误。
	GetWeeklyReviewSettings() (preferences.WeeklyReviewSettings, error)
	// SaveWeeklyReviewSettings 接收用户设置，返回保存错误。
	SaveWeeklyReviewSettings(preferences.WeeklyReviewSettings) error
	// GetWeeklyReviewLocal 无参数，返回当前设备调度状态和读取错误。
	GetWeeklyReviewLocal() (preferences.WeeklyReviewLocal, error)
	// SaveWeeklyReviewLocal 接收本机状态，返回写入错误。
	SaveWeeklyReviewLocal(preferences.WeeklyReviewLocal) error
	// ActivityCounts 接收上下文与上期、本期、下期起点，返回本期和上期数量及查询错误。
	ActivityCounts(context.Context, time.Time, time.Time, time.Time) (int, int, error)
}

// New 接收 st（Repository，宿主端口）、reporters（可变数量的 module.Module），返回周报服务，无错误。
func New(st Repository, reporters ...module.Module) *Module {
	return &Module{st: st, reporters: reporters}
}

// ID 无参数，返回宿主身份标识，无错误。
func (w *Module) ID() string { return "weekly" }

// Register 接收 h（host.Context，当前宿主），装配摘要与消息端口，无错误。
func (w *Module) Register(h host.Context) error {
	w.AI = h.AI()
	w.Broker = h.Broker()
	return nil
}

// Close 无参数，等待调度退出，返回空错误。
func (w *Module) Close() error {
	w.stopWeeklyScheduler()
	return nil
}

var weeklyCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:          "weekly.latest.v1",
		Title:       "读取最近一期周报的下周行动建议",
		Description: "返回最近一份每周回顾的周次、关联笔记 ID 及结构化下周行动建议（供日程今日规划等模块通过 Broker 消费，A14 整改）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
}

// WeeklyLatestReq / WeeklyLatestRes 是 weekly.latest.v1 的输入输出结构。
type WeeklyLatestReq struct{}

type WeeklyLatestRes struct {
	Week      string   `json:"week,omitempty"`
	NoteID    string   `json:"note_id,omitempty"`
	Overview  string   `json:"overview,omitempty"`
	NextSteps []string `json:"next_steps,omitempty"`
}

// Manifest 无参数，返回周报提供的读取能力，不访问存储或触发注册，无异常。
func (w *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:           w.ID(),
		Title:        "每周回顾",
		Kind:         module.KindSystem,
		Enabled:      true,
		State:        "ok",
		Capabilities: weeklyCapabilitySpecs,
		Consumes:     []module.ConsumedCapability{{ID: "market-v2.activity.v1", Optional: true, Degradation: "省略预警统计"}, {ID: reviewRead, Optional: true, Degradation: "仅显示本机报告"}, {ID: reviewWrite, Optional: true, Degradation: "不写入笔记"}},
	}
}

// RegisterCapabilities 接受宿主能力总线并注册 weekly.latest.v1。无返回值，未装配总线时跳过。
// 周报能力使用提供方自己的命名空间，避免拓扑校验阻止宿主装配。
func (w *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := w.Manifest()
	latest := broker.Cap[WeeklyLatestReq, WeeklyLatestRes]("weekly.latest.v1")
	_ = latest.Provide(b, w.ID(), man.MustCapability(latest.ID),
		func(ctx context.Context, _ broker.Caller, _ WeeklyLatestReq) (WeeklyLatestRes, error) {
			return w.latestWeeklyCapability(ctx), nil
		})
}

// ExtractNextStepsFromMarkdown 接收 md（string，已授权正文），返回最多八条下周行动建议，无错误。
func ExtractNextStepsFromMarkdown(md string) []string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	inSec := false
	var out []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "## ") {
			if strings.Contains(t, "下周建议") {
				inSec = true
				continue
			}
			if inSec {
				break
			}
		}
		if !inSec || t == "" {
			continue
		}
		// 去掉常见列表前缀（"1. " / "- " / "* " / "- [ ] "）
		item := t
		item = strings.TrimPrefix(item, "- [ ] ")
		item = strings.TrimPrefix(item, "- [x] ")
		item = strings.TrimPrefix(item, "- ")
		item = strings.TrimPrefix(item, "* ")
		if dot := strings.Index(item, ". "); dot > 0 && dot <= 3 {
			allDigits := true
			for _, ch := range item[:dot] {
				if ch < '0' || ch > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				item = strings.TrimSpace(item[dot+2:])
			}
		}
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// latestWeeklyCapability 接收 ctx（context.Context），返回最近一期已授权的行动建议，来源不可用时返回空结果。
func (w *Module) latestWeeklyCapability(ctx context.Context) WeeklyLatestRes {
	report := w.latestReport(ctx)
	if report == nil {
		return WeeklyLatestRes{}
	}
	steps := report.NextSteps
	if len(steps) == 0 {
		steps = ExtractNextStepsFromMarkdown(report.Markdown)
	}
	return WeeklyLatestRes{Week: report.Week, NoteID: report.NoteID, Overview: report.Overview, NextSteps: steps}
}

// HomeBlocks 无参数，返回历史首页块规格，不修改设备布局，无错误。
func (w *Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{{ID: BlockID, Title: "每周回顾", Priority: 50, DefaultSpan: 6, FeatureID: "-"}}
}

// Mount 接收 r（chi.Router，宿主路由），无返回值，路由冲突由宿主处理。
func (w *Module) Mount(r chi.Router) {
	w.mountWeekly(r)
	w.mountRollup(r)
}

// blockEnabled 接收 id（string，功能标识），返回本机是否允许采集，无错误。
func (w *Module) blockEnabled(id string) bool {
	return w.FeatureEnabled == nil || w.FeatureEnabled(id)
}

// ISOWeekBounds 接收 t（time.Time），返回当地 ISO 周次、本周及前一周的左闭右开区间，无错误。
func ISOWeekBounds(t time.Time) (isoWeek string, from, to, prevFrom, prevTo time.Time) {
	loc := t.Location()
	y, w := t.ISOWeek()
	isoWeek = fmt.Sprintf("%04d-W%02d", y, w)
	// 使用当地周一零点计算区间，周日归到即将结束的一周。
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7 // Sunday -> 7
	}
	monday := time.Date(t.Year(), t.Month(), t.Day()-(wd-1), 0, 0, 0, 0, loc)
	from = monday
	to = monday.AddDate(0, 0, 7)
	prevFrom = monday.AddDate(0, 0, -7)
	prevTo = monday
	return
}

// mountWeekly 接收 r（提供读写方法的路由接口），登记周报入口，无返回值，路由冲突由宿主处理。
func (w *Module) mountWeekly(r interface {
	Get(pattern string, handlerFn http.HandlerFunc)
	Post(pattern string, handlerFn http.HandlerFunc)
	Put(pattern string, handlerFn http.HandlerFunc)
}) {
	r.Get("/workspace/weekly/current", w.handleWeeklyCurrent)
	r.Post("/workspace/weekly/generate", w.handleWeeklyGenerate)
	r.Get("/workspace/weekly/settings", w.handleWeeklyGetSettings)
	r.Put("/workspace/weekly/settings", w.handleWeeklyPutSettings)
}

// weeklyNow 无参数，返回注入时钟或本机当前时间，无错误。
func (w *Module) weeklyNow() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// includeSource 接收 id（string，统计来源）、feature（string，实际控制开关）、cfg（preferences.WeeklyReviewSettings，个人选择）。
// 返回是否纳入当前回顾，无错误。父功能与独立的统计偏好分别核对，明确排除的来源不发起查询。
func (w *Module) includeSource(id, feature string, cfg preferences.WeeklyReviewSettings) bool {
	if !w.blockEnabled(feature) {
		return false
	}
	if len(cfg.Modules) == 0 {
		return true
	}
	for _, selected := range cfg.Modules {
		if selected == id {
			return true
		}
	}
	return false
}

// CollectWeeklySections 接收 ctx（context.Context，取消信号）、from 和 to（time.Time，左闭右开）。
// 返回已启用来源的有序统计。某一来源不可用时保留其他贡献，不将数据库诊断、路径或私有字段写入周报。
func (w *Module) CollectWeeklySections(ctx context.Context, from, to time.Time) []module.WeeklySection {
	cfg, err := w.st.GetWeeklyReviewSettings()
	if err != nil {
		// 设置无法确认时不能回退到全部来源，以免采集用户已明确排除的内容。
		return []module.WeeklySection{{Module: w.ID(), Title: "每周回顾", Error: "无法读取回顾范围"}}
	}
	return w.collectSources(ctx, from, to, cfg)
}

// collectSources 接收 ctx（context.Context）、from、to（time.Time）和 cfg（preferences.WeeklyReviewSettings）。
// 返回同一套选择下的区间结果。各来源并发采集以缩短等待时间，结果保持原有顺序，单个来源错误以脱敏分区返回。
func (w *Module) collectSources(ctx context.Context, from, to time.Time, cfg preferences.WeeklyReviewSettings) []module.WeeklySection {
	type task struct {
		id  string
		run func(context.Context) (module.WeeklySection, error)
	}
	seen := map[string]bool{}
	tasks := make([]task, 0, len(w.reporters)+2)
	for _, owner := range w.reporters {
		rep, ok := owner.(module.WeeklyReporter)
		if !ok || seen[owner.ID()] || !w.includeSource(owner.ID(), module.LifecycleFeatureOf(owner), cfg) {
			continue
		}
		id := owner.ID()
		seen[id] = true
		r := rep
		tasks = append(tasks, task{id: id, run: func(c context.Context) (module.WeeklySection, error) {
			return r.WeeklyStats(c, from, to)
		}})
	}
	// 本机活动是宿主自身的运行记录。外部行情连接器只通过已登记的读取能力贡献数量。
	if !seen["activity"] && w.includeSource("activity", "activity", cfg) {
		seen["activity"] = true
		tasks = append(tasks, task{id: "activity", run: func(c context.Context) (module.WeeklySection, error) {
			return w.weeklyActivityStats(c, from, to)
		}})
	}
	includeMarket := !seen["market"] && w.includeSource("market", "market", cfg) && w.Broker != nil
	if includeMarket {
		seen["market"] = true
	}

	type slot struct {
		ok  bool
		sec module.WeeklySection
	}
	slots := make([]slot, len(tasks))
	var marketSlot slot
	var wg sync.WaitGroup

	normalize := func(id string, sec module.WeeklySection, err error) module.WeeklySection {
		if err != nil || sec.Error != "" || sec.Module != id {
			title := id
			if sec.Module == id && sec.Title != "" {
				title = sec.Title
			}
			return module.WeeklySection{Module: id, Title: title, Error: "暂时无法读取该来源的统计"}
		}
		return sec
	}

	for i, t := range tasks {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(i int, t task) {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			sec, err := t.run(ctx)
			slots[i] = slot{ok: true, sec: normalize(t.id, sec, err)}
		}(i, t)
	}
	if includeMarket && ctx.Err() == nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			if sec, ok := w.marketActivity(ctx, from, to); ok {
				marketSlot = slot{ok: true, sec: normalize("market", sec, nil)}
			}
		}()
	}
	wg.Wait()

	sections := make([]module.WeeklySection, 0, len(tasks)+1)
	for _, s := range slots {
		if s.ok {
			sections = append(sections, s.sec)
		}
	}
	if marketSlot.ok {
		sections = append(sections, marketSlot.sec)
	}
	return sections
}

// InvalidateSectionsCache clears the short-TTL home metrics cache (called on settings change or report generation).
func (w *Module) InvalidateSectionsCache() {
	w.secCacheMu.Lock()
	w.secCacheKey = ""
	w.secCacheAt = time.Time{}
	w.secCacheVal = nil
	w.secCacheMu.Unlock()
}

// sectionsCacheKey encodes the time window and the exact currently-authorized source IDs so any
// feature toggle or settings change bypasses stale entries immediately.
func (w *Module) sectionsCacheKey(from, to time.Time, cfg preferences.WeeklyReviewSettings) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d:%d|", from.Unix(), to.Unix())
	seen := map[string]bool{}
	for _, owner := range w.reporters {
		if _, ok := owner.(module.WeeklyReporter); !ok || seen[owner.ID()] {
			continue
		}
		if w.includeSource(owner.ID(), module.LifecycleFeatureOf(owner), cfg) {
			seen[owner.ID()] = true
			sb.WriteString(owner.ID())
			sb.WriteByte(',')
		}
	}
	if !seen["activity"] && w.includeSource("activity", "activity", cfg) {
		sb.WriteString("activity,")
	}
	if !seen["market"] && w.includeSource("market", "market", cfg) && w.Broker != nil {
		sb.WriteString("market,")
	}
	return sb.String()
}

func (w *Module) cachedSections(ctx context.Context, from, to time.Time, cfg preferences.WeeklyReviewSettings) []module.WeeklySection {
	key := w.sectionsCacheKey(from, to, cfg)
	now := w.weeklyNow()

	w.secCacheMu.Lock()
	if w.secCacheKey == key && !w.secCacheAt.IsZero() && now.Sub(w.secCacheAt) >= 0 && now.Sub(w.secCacheAt) < weeklySectionsCacheTTL && w.secCacheVal != nil {
		val := slices.Clone(w.secCacheVal)
		w.secCacheMu.Unlock()
		return val
	}
	if w.secInflight == nil {
		w.secInflight = map[string]*weeklySectionsCall{}
	}
	if call, ok := w.secInflight[key]; ok {
		w.secCacheMu.Unlock()
		select {
		case <-call.done:
			return slices.Clone(call.val)
		case <-ctx.Done():
			return nil
		}
	}
	call := &weeklySectionsCall{done: make(chan struct{})}
	w.secInflight[key] = call
	w.secCacheMu.Unlock()

	// Decouple from a single caller's cancellation so coalesced readers share the completed result.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	sections := w.collectSources(cctx, from, to, cfg)
	call.val = sections

	w.secCacheMu.Lock()
	delete(w.secInflight, key)
	if cctx.Err() == nil {
		w.secCacheKey = key
		w.secCacheAt = w.weeklyNow()
		w.secCacheVal = sections
	}
	w.secCacheMu.Unlock()
	close(call.done)
	return slices.Clone(sections)
}

// weeklyActivityStats 接收 ctx（context.Context）、from 与 to（time.Time，统计区间），返回本机活动统计或读取错误。
func (w *Module) weeklyActivityStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	current, previous, err := w.st.ActivityCounts(ctx, period.Previous(from, to), from, to)
	return module.WeeklySection{Module: "activity", Title: "活动流（本机）", LocalOnly: true,
		Metrics: []module.WeeklyMetric{{Label: "本机工作事件", Current: current, Previous: previous, Unit: "条"}}}, err
}

// RenderMetricsTable 接收 sections（[]module.WeeklySection），返回确定性的统计表或无数据提示，无错误。
func RenderMetricsTable(sections []module.WeeklySection) string {
	var sb strings.Builder
	sb.WriteString("| 模块 | 指标 | 本周 | 上周 | 变化 |\n")
	sb.WriteString("|---|---|---:|---:|---|\n")
	rows := 0
	for _, s := range sections {
		title := s.Title
		if s.LocalOnly && !strings.Contains(title, "本机") {
			title += "（本机）"
		}
		if s.Error != "" {
			sb.WriteString(fmt.Sprintf("| %s | 获取失败 | - | - | %s |\n", title, s.Error))
			rows++
			continue
		}
		for _, m := range s.Metrics {
			if m.Current == 0 && m.Previous == 0 {
				continue
			}
			diff := m.Current - m.Previous
			delta := "→ 0"
			if diff > 0 {
				delta = fmt.Sprintf("↑ +%d", diff)
			} else if diff < 0 {
				delta = fmt.Sprintf("↓ %d", diff)
			}
			prev := fmt.Sprintf("%d %s", m.Previous, m.Unit)
			if m.NoPrevious {
				prev, delta = "—", "—"
			}
			sb.WriteString(fmt.Sprintf("| %s | %s | %d %s | %s | %s |\n", title, m.Label, m.Current, m.Unit, prev, delta))
			rows++
		}
	}
	if rows == 0 {
		return "_本周暂无可统计的活跃数据。_\n"
	}
	return sb.String()
}

// PreserveUserReflection 接收 existingMD、newMD（string，原文与新稿），返回保留用户反思的正文，无错误。
func PreserveUserReflection(existingMD, newMD string) string {
	const marker = "## 我的反思"
	idx := strings.Index(existingMD, marker)
	if idx < 0 {
		return newMD
	}
	refl := strings.TrimSpace(existingMD[idx:])
	if refl == "" || refl == marker {
		return newMD
	}
	if existingIdx := strings.Index(newMD, marker); existingIdx >= 0 {
		return strings.TrimSpace(newMD[:existingIdx]) + "\n\n" + refl + "\n"
	}
	return strings.TrimSpace(newMD) + "\n\n" + refl + "\n"
}

// totalSignalCount 接收 sections（[]module.WeeklySection），返回可用于摘要的活动信号数量，无错误。
func totalSignalCount(sections []module.WeeklySection) int {
	sum := 0
	for _, s := range sections {
		if s.LocalOnly || s.Error != "" {
			continue
		}
		for _, m := range s.Metrics {
			sum += m.Current
		}
	}
	return sum
}

// confirmScope 接收 cfg（preferences.WeeklyReviewSettings，开始生成时的范围）和 sections（[]module.WeeklySection，本次贡献）。
// 生成期间偏好或参与来源开关变化时返回错误，阻止将用户刚排除的内容交给模型或落入笔记。
func (w *Module) confirmScope(cfg preferences.WeeklyReviewSettings, sections []module.WeeklySection) error {
	changed := errors.New("周报目录或汇总范围已变化，请重新生成")
	current, err := w.st.GetWeeklyReviewSettings()
	if err != nil || current.ParentNoteID != cfg.ParentNoteID || !slices.Equal(current.Modules, cfg.Modules) {
		return changed
	}
	for _, section := range sections {
		feature := section.Module
		for _, owner := range w.reporters {
			if owner.ID() == section.Module {
				feature = module.LifecycleFeatureOf(owner)
				break
			}
		}
		if !w.includeSource(section.Module, feature, current) {
			return changed
		}
	}
	return nil
}

// GenerateWeeklyReview 接收 ctx（context.Context）、now（time.Time，目标周）及 force（bool，是否重新生成）。
// 返回可见的已有周报或新结果，读写失败、权限变化和版本冲突均返回错误，不自动重试发布。
func (w *Module) GenerateWeeklyReview(ctx context.Context, now time.Time, force bool) (*preferences.CachedWeeklyReport, error) {
	isoWeek, from, to, _, _ := ISOWeekBounds(now)
	noteID := preferences.WeeklyReviewNoteID(isoWeek)
	cfg, err := w.st.GetWeeklyReviewSettings()
	if err != nil {
		return nil, errors.New("无法核对周报设置")
	}
	request := reportRequest{ID: noteID, ParentID: reportParent(cfg)}
	var existingContent string
	notesEnabled := w.blockEnabled("notes") && broker.Available(w.Broker, reviewRead) && broker.Available(w.Broker, reviewWrite)
	if notesEnabled {
		existing, err := w.exchangeReport(ctx, reviewRead, request)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			if !force {
				view := existing.reportView(isoWeek)
				// 新设备首次读到已有周报也登记引用，避免自动补生成时反复扫描目录，或继续展示旧的本机版本。
				if err := w.rememberReport(*view); err != nil {
					return nil, errors.New("无法登记现有周报")
				}
				return view, nil
			}
			request.Expected = &existing.UpdatedAt
			existingContent = existing.Content
		}
	} else if !force {
		loc, err := w.st.GetWeeklyReviewLocal()
		if err != nil {
			return nil, errors.New("无法核对本机报告")
		}
		if prev, ok := loc.Reports[isoWeek]; ok && prev.NoteID == "" {
			return &prev, nil
		}
	}

	sections := w.collectSources(ctx, from, to, cfg)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tableMD := RenderMetricsTable(sections)

	overview := fmt.Sprintf("这是 %s（%s – %s）的每周回顾数据汇总。", isoWeek, from.Format("01-02"), to.AddDate(0, 0, -1).Format("01-02"))
	var nextSteps []string
	var narrativeMD string

	// 只有已配置模型且至少有三个活动信号时才请求摘要。调用前重新核对来源，避免传出等待期间已被禁用的数据。
	if w.AI != nil && w.AI.Configured() && totalSignalCount(sections) >= 3 {
		if err := w.confirmScope(cfg, sections); err != nil {
			return nil, err
		}
		// 本机活动、失败诊断及各来源的自由文本明细不发送给模型，避免个人反思和警示备注随统计出站。
		var metrics []module.WeeklySection
		for _, section := range sections {
			if section.LocalOnly || section.Error != "" {
				continue
			}
			section.Lists = nil
			metrics = append(metrics, section)
		}
		secJSON, _ := json.Marshal(metrics)
		prompt := fmt.Sprintf(`请根据以下本周真实统计数据写一份简洁深刻的中文每周回顾。
严格遵守：绝不编造任何未出现的数字，只解读给定 JSON 里的数据！
严格输出 JSON：
{
  "overview": "3-4 句话概括本周整体进展",
  "next_steps": ["下周具体可执行建议1", "建议2", "建议3"],
  "narrative_md": "依据已有统计写出变化趋势与本周关注，缺少对比数据时不判断趋势"
}

周次：%s（%s 至 %s）
结构化统计数据：
%s`, isoWeek, from.Format("2006-01-02"), to.AddDate(0, 0, -1).Format("2006-01-02"), string(secJSON))
		if res, err := w.AI.Stream(ctx, ai.Request{
			System:   "你是严谨的个人复盘教练，严格基于给定事实数据输出合法 JSON。",
			Messages: []ai.Message{{Role: "user", Content: prompt}},
		}, nil); err == nil {
			raw := strings.TrimSpace(res.Text)
			if i := strings.Index(raw, "{"); i >= 0 {
				if j := strings.LastIndex(raw, "}"); j > i {
					raw = raw[i : j+1]
				}
			}
			var parsed struct {
				Overview    string   `json:"overview"`
				NextSteps   []string `json:"next_steps"`
				NarrativeMD string   `json:"narrative_md"`
			}
			if json.Unmarshal([]byte(raw), &parsed) == nil && parsed.Overview != "" {
				overview = parsed.Overview
				nextSteps = parsed.NextSteps
				narrativeMD = parsed.NarrativeMD
			}
		}
	}

	var md strings.Builder
	md.WriteString(fmt.Sprintf("# 每周回顾 · %s\n\n", isoWeek))
	md.WriteString(fmt.Sprintf("> 周期：%s – %s\n\n", from.Format("2006-01-02"), to.AddDate(0, 0, -1).Format("2006-01-02")))
	md.WriteString("## 本周概览\n\n" + overview + "\n\n")
	md.WriteString("## 数据表（本周 vs 上周）\n\n" + tableMD + "\n")
	if narrativeMD != "" {
		md.WriteString(narrativeMD + "\n\n")
	}
	if len(nextSteps) > 0 {
		md.WriteString("## 下周建议\n\n")
		for i, st := range nextSteps {
			md.WriteString(fmt.Sprintf("%d. %s\n", i+1, st))
		}
		md.WriteString("\n")
	}
	md.WriteString("## 我的反思\n\n（在这里补充你本周的想法与总结；重新生成周报时会保留本节内容）\n")

	finalMD := PreserveUserReflection(existingContent, md.String())
	savedNoteID := ""

	// 摘要生成可能持续较久。只有明确确认的目录和版本可接收结果，不能在等待期间切换到新目录。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := w.confirmScope(cfg, sections); err != nil {
		return nil, err
	}
	if notesEnabled {
		request.Title = "周报 · " + isoWeek
		request.Content = finalMD
		request.CreateParent = cfg.ParentNoteID == ""
		saved, err := w.exchangeReport(ctx, reviewWrite, request)
		if err != nil {
			return nil, err
		}
		savedNoteID = saved.ID
	}

	report := preferences.CachedWeeklyReport{
		Week:        isoWeek,
		NoteID:      savedNoteID,
		Overview:    overview,
		NextSteps:   nextSteps,
		Markdown:    finalMD,
		GeneratedAt: now.UTC().Unix(),
	}
	if err := w.rememberReport(report); err != nil {
		return nil, errors.New("周报已生成，本机登记失败，请先核实保存结果")
	}
	if w.Bus != nil {
		var link *events.Link
		if report.NoteID != "" {
			link = &events.Link{Module: "notes", Ref: report.NoteID}
		}
		w.Bus.Publish(events.Event{
			Type:    "weekly.generated",
			Source:  "weekly",
			Summary: "每周回顾已生成：" + isoWeek,
			// 活动流可长期保留。仅通知周次，正文和摘要只能通过重新授权的读取路径展示。
			Link: link,
			Payload: map[string]any{
				"week":      isoWeek,
				"note_id":   report.NoteID,
				"dedup_key": "weekly:" + isoWeek,
			},
		})
	}
	return &report, nil
}

// extractFirstParagraph 接收 md（string，已授权正文），返回首行可读概览或空串，无错误。
func extractFirstParagraph(md string) string {
	for _, line := range strings.Split(md, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ">") || strings.HasPrefix(t, "|") {
			continue
		}
		return t
	}
	return ""
}

// ShouldAutoGenerate 接收 now（time.Time）、cfg（周报偏好）及 loc（本机状态），返回目标周、生成时间及是否触发，无错误。
func ShouldAutoGenerate(now time.Time, cfg preferences.WeeklyReviewSettings, loc preferences.WeeklyReviewLocal) (week string, target time.Time, ok bool) {
	if !cfg.AutoEnabled || !loc.AutoGenOnThisDevice {
		return "", time.Time{}, false
	}
	isoWeek, from, _, prevFrom, _ := ISOWeekBounds(now)
	offsetDays := cfg.Weekday - 1
	if cfg.Weekday == 0 {
		offsetDays = 6 // 周日距离本周周一六个日历日
	}
	triggerAt := time.Date(from.Year(), from.Month(), from.Day()+offsetDays, cfg.Hour, cfg.Minute, 0, 0, now.Location())
	if !now.Before(triggerAt) {
		if loc.LastAutoWeek != isoWeek {
			return isoWeek, now, true
		}
		return "", time.Time{}, false
	}
	// 只在上周触发时间起的 72 小时内补生成一次，防止长时间关机后连续生成旧报告。
	prevTrigger := time.Date(prevFrom.Year(), prevFrom.Month(), prevFrom.Day()+offsetDays, cfg.Hour, cfg.Minute, 0, 0, now.Location())
	prevWeek, _, _, _, _ := ISOWeekBounds(prevFrom)
	if !now.Before(prevTrigger) && now.Sub(prevTrigger) <= 72*time.Hour && loc.LastAutoWeek != prevWeek && loc.LastAutoWeek != isoWeek {
		if loc.Reports == nil {
			return prevWeek, prevTrigger, true
		}
		if _, exists := loc.Reports[prevWeek]; !exists {
			return prevWeek, prevTrigger, true
		}
	}
	return "", time.Time{}, false
}

// Start 无参数，随宿主启动本机调度，无返回值，重复调用安全。
func (w *Module) Start() { w.StartWeeklyScheduler() }

// StartWeeklyScheduler 无参数，在锁内确保每台设备仅启动一个调度协程，无返回值。后台失败留待后续调度处理。
func (w *Module) StartWeeklyScheduler() {
	w.weeklyMu.Lock()
	if w.weeklyStop != nil {
		w.weeklyMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	w.weeklyStop, w.weeklyDone = stop, done
	w.weeklyMu.Unlock()

	go func() {
		defer close(done)
		// 延迟首次补生成，优先让宿主装配并完成初始化，停机时提前退出等待。
		initT := time.NewTimer(15 * time.Second)
		select {
		case <-stop:
			initT.Stop()
			return
		case <-initT.C:
			w.checkAutoWeekly()
		}
		tk := time.NewTicker(10 * time.Minute)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				w.checkAutoWeekly()
			}
		}
	}()
}

// stopWeeklyScheduler 无参数，发送停止信号并等待在途任务结束，无返回值，重复关闭不会报错。
func (w *Module) stopWeeklyScheduler() {
	w.weeklyMu.Lock()
	stop, done := w.weeklyStop, w.weeklyDone
	w.weeklyStop, w.weeklyDone = nil, nil
	w.weeklyMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

// checkAutoWeekly 无参数，在两分钟超时内尝试生成，无返回值。设置不可读时跳过，生成失败不标记完成。
func (w *Module) checkAutoWeekly() {
	cfg, err := w.st.GetWeeklyReviewSettings()
	if err != nil {
		return
	}
	loc, err := w.st.GetWeeklyReviewLocal()
	if err != nil {
		return
	}
	now := w.weeklyNow()
	if week, target, ok := ShouldAutoGenerate(now, cfg, loc); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := w.GenerateWeeklyReview(ctx, target, false); err == nil {
			// 仅标记本次已完成的周次，保留运行期间用户对自动生成开关的修改。
			_ = w.updateLocal(func(loc *preferences.WeeklyReviewLocal) { loc.LastAutoWeek = week })
		}
	}
}

// handleWeeklyCurrent 接收 rw（http.ResponseWriter）及 r（*http.Request），无返回值。查询当前周报和授权摘要，读取偏好失败返回服务错误。
func (w *Module) handleWeeklyCurrent(rw http.ResponseWriter, r *http.Request) {
	now := w.weeklyNow()
	isoWeek, from, to, _, _ := ISOWeekBounds(now)
	loc := w.localSettings()
	cfg, err := w.st.GetWeeklyReviewSettings()
	if err != nil {
		httpx.WriteErr(rw, http.StatusInternalServerError, errors.New("无法读取周报设置"))
		return
	}
	sections := w.cachedSections(r.Context(), from, to, cfg)
	httpx.WriteJSON(rw, http.StatusOK, map[string]any{
		"week":        isoWeek,
		"from":        from.Format("2006-01-02"),
		"to":          to.AddDate(0, 0, -1).Format("2006-01-02"),
		"sections":    sections,
		"last_report": w.latestReport(r.Context()),
		"settings":    cfg,
		"local":       loc,
	})
}

// handleWeeklyGenerate 接收 rw（http.ResponseWriter）及 r（*http.Request），无返回值。按用户请求生成单周报告，生成失败返回脱敏错误。
func (w *Module) handleWeeklyGenerate(rw http.ResponseWriter, r *http.Request) {
	var body struct {
		Force bool `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rep, err := w.GenerateWeeklyReview(r.Context(), w.weeklyNow(), body.Force)
	if err != nil {
		httpx.WriteErr(rw, http.StatusInternalServerError, err)
		return
	}
	w.InvalidateSectionsCache()
	httpx.WriteJSON(rw, http.StatusOK, rep)
}

// handleWeeklyGetSettings 接收 rw（http.ResponseWriter）及 r（*http.Request），无返回值。读取周报偏好和本机开关，偏好异常时返回服务错误。
func (w *Module) handleWeeklyGetSettings(rw http.ResponseWriter, r *http.Request) {
	cfg, err := w.st.GetWeeklyReviewSettings()
	if err != nil {
		httpx.WriteErr(rw, http.StatusInternalServerError, errors.New("无法读取周报设置"))
		return
	}
	loc := w.localSettings()
	httpx.WriteJSON(rw, http.StatusOK, map[string]any{"settings": cfg, "local": loc})
}

// handleWeeklyPutSettings 接收 rw（http.ResponseWriter）及 r（*http.Request），无返回值。保存用户偏好及本机开关，输入无效或持久化失败返回相应错误。
func (w *Module) handleWeeklyPutSettings(rw http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings *preferences.WeeklyReviewSettings `json:"settings"`
		Local    *preferences.WeeklyReviewLocal    `json:"local"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(rw, http.StatusBadRequest, errors.New("参数格式错误"))
		return
	}
	if body.Settings != nil {
		if err := w.st.SaveWeeklyReviewSettings(*body.Settings); err != nil {
			httpx.WriteErr(rw, http.StatusInternalServerError, errors.New("周报偏好保存失败"))
			return
		}
	}
	if body.Local != nil {
		// 只允许设置开关，拒绝把客户端附带的周报和执行状态写入本机缓存。
		if err := w.updateLocal(func(loc *preferences.WeeklyReviewLocal) { loc.AutoGenOnThisDevice = body.Local.AutoGenOnThisDevice }); err != nil {
			httpx.WriteErr(rw, http.StatusInternalServerError, errors.New("本机自动生成设置保存失败"))
			return
		}
	}
	w.InvalidateSectionsCache()
	w.handleWeeklyGetSettings(rw, r)
}
