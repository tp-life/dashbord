// Package weekly is the flagship 每周回顾 home widget (block "weekly-review"): it aggregates every
// enabled module's weekly metrics, renders a Markdown review into notes (via notes.create.v1) with an
// optional AI summary, and auto-generates on a schedule on opted-in devices.
// Sync: settings ride the existing `preferences` module ("weekly_review"); WeeklyReviewLocal is
// device-local scheduler state and is excluded; generated reviews are notes and sync with `notes`.
package weekly

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
	modhot "dashbord/modules/hot"
	notescontract "dashbord/modules/notes/contract"
	modpractice "dashbord/modules/practice"
	modrss "dashbord/modules/rss"
	modwarnings "dashbord/modules/warnings"
)

// BlockID is the home block this module contributes (must match web/src/workbench/HomeModule.tsx).
const BlockID = "weekly-review"

// Module serves /api/workspace/weekly/* (kind "system", no own feature switch).
type Module struct {
	st        *store.Store
	reporters []module.Module

	AI *ai.Service
	// Broker reaches notes: reviews are saved through notes.create.v1 (nil keeps them local).
	Broker *broker.Broker
	Bus    *events.Bus
	Now    func() time.Time
	// FeatureEnabled reports whether a module ID is enabled on this device (nil = all enabled).
	// The flagship passes the kernel workspace.Home.BlockEnabled so block→feature mapping stays in one place.
	FeatureEnabled func(id string) bool

	weeklyMu   sync.Mutex
	weeklyStop chan struct{}
	weeklyDone chan struct{}
}

// New creates the module. reporters are the modules asked for module.WeeklyReporter stats, in order.
func New(st *store.Store, reporters ...module.Module) *Module {
	return &Module{st: st, reporters: reporters}
}

func (w *Module) ID() string { return "weekly" }

// Register implements host.Registrar: weekly takes the AI service (summary) and the broker (reviews
// are saved through notes.create.v1) from the host.
func (w *Module) Register(h host.Context) error {
	w.AI = h.AI()
	w.Broker = h.Broker()
	return nil
}

func (w *Module) saveNote(ctx context.Context, req notescontract.CreateReq) (notescontract.Note, error) {
	return notescontract.CreateV1.Invoke(ctx, w.Broker, w.ID(), req)
}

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
		Consumes:     []module.ConsumedCapability{{ID: "market-v2.activity.v1", Optional: true, Degradation: "省略预警统计"}, {ID: notescontract.CreateV1.ID, Optional: true}},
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
		func(_ context.Context, _ broker.Caller, _ WeeklyLatestReq) (WeeklyLatestRes, error) {
			return w.latestWeeklyCapability(), nil
		})
}

// ExtractNextStepsFromMarkdown 从周报 Markdown 的「## 下周建议」小节中提取非空列表项。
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

func (w *Module) latestWeeklyCapability() WeeklyLatestRes {
	if w.st == nil {
		return WeeklyLatestRes{}
	}
	loc, _ := w.st.GetWeeklyReviewLocal()
	if loc.LastReport != nil {
		steps := loc.LastReport.NextSteps
		if len(steps) == 0 && loc.LastReport.Markdown != "" {
			steps = ExtractNextStepsFromMarkdown(loc.LastReport.Markdown)
		}
		return WeeklyLatestRes{
			Week:      loc.LastReport.Week,
			NoteID:    loc.LastReport.NoteID,
			Overview:  loc.LastReport.Overview,
			NextSteps: steps,
		}
	}
	// 本机尚无缓存时（如新同步设备），回退查找周报目录下的最新未排除、未加锁笔记。
	cfg, _ := w.st.GetWeeklyReviewSettings()
	parentID := cfg.ParentNoteID
	if parentID == "" {
		parentID = store.WeeklyReviewRootID()
	}
	ns := w.st.NotesStore()
	list, err := ns.ListNotes("")
	if err != nil {
		return WeeklyLatestRes{}
	}
	protMap, _ := ns.EffectiveProtectionMap()
	var bestID string
	var bestUpdated time.Time
	var bestTitle string
	for _, n := range list {
		if n.DeletedAt != nil || n.ParentID != parentID {
			continue
		}
		if p, ok := protMap[n.ID]; ok && !p.AllowedForAI() {
			continue
		}
		if bestID == "" || n.UpdatedAt.After(bestUpdated) {
			bestID = n.ID
			bestUpdated = n.UpdatedAt
			bestTitle = n.Title
		}
	}
	if bestID == "" {
		return WeeklyLatestRes{}
	}
	full, err := ns.GetNote(bestID)
	if err != nil || full == nil || full.Locked || full.AIExclude {
		return WeeklyLatestRes{}
	}
	week := strings.TrimSpace(strings.TrimPrefix(bestTitle, "周报 ·"))
	return WeeklyLatestRes{
		Week:      week,
		NoteID:    full.ID,
		Overview:  extractFirstParagraph(full.Content),
		NextSteps: ExtractNextStepsFromMarkdown(full.Content),
	}
}

// HomeBlocks keeps the block's historical priority/span so saved and default layouts are unchanged.
// FeatureID "-" opts out of feature gating (the block is always available).
func (w *Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{{ID: BlockID, Title: "每周回顾", Priority: 50, DefaultSpan: 6, FeatureID: "-"}}
}

func (w *Module) Mount(r chi.Router) {
	w.mountWeekly(r)
	w.mountRollup(r)
}

func (w *Module) blockEnabled(id string) bool {
	return w.FeatureEnabled == nil || w.FeatureEnabled(id)
}

// ISOWeekBounds returns the ISO week label (e.g. "2026-W49") and local-time Monday 00:00 bounds
// for both the current week [from, to) and previous week [prevFrom, prevTo).
func ISOWeekBounds(t time.Time) (isoWeek string, from, to, prevFrom, prevTo time.Time) {
	loc := t.Location()
	y, w := t.ISOWeek()
	isoWeek = fmt.Sprintf("%04d-W%02d", y, w)
	// Walk back to Monday 00:00 local time.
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

func (w *Module) weeklyNow() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Module) isWeeklyModuleIncluded(modID string, cfg store.WeeklyReviewSettings) bool {
	if modID != "warnings" && modID != "activity" && !w.blockEnabled(modID) {
		return false
	}
	if len(cfg.Modules) == 0 {
		return true
	}
	for _, m := range cfg.Modules {
		if m == modID {
			return true
		}
	}
	return false
}

// CollectWeeklySections aggregates weekly metrics across all enabled modules (and local activity).
// Individual module errors are isolated and annotated on their section rather than failing the review.
func (w *Module) CollectWeeklySections(ctx context.Context, from, to time.Time) []module.WeeklySection {
	cfg, _ := w.st.GetWeeklyReviewSettings()
	prevFrom, prevTo := from.AddDate(0, 0, -7), from

	// 1. Collect from any builtins implementing module.WeeklyReporter directly.
	seen := map[string]bool{}
	var sections []module.WeeklySection
	for _, b := range w.reporters {
		rep, ok := b.(module.WeeklyReporter)
		if !ok {
			continue
		}
		if !w.isWeeklyModuleIncluded(b.ID(), cfg) {
			continue
		}
		seen[b.ID()] = true
		sec, err := rep.WeeklyStats(ctx, from, to)
		if err != nil {
			sections = append(sections, module.WeeklySection{
				Module: b.ID(),
				Title:  b.ID(),
				Error:  err.Error(),
			})
			continue
		}
		sections = append(sections, sec)
	}

	// 2. Store-backed collectors for all 8 domains (skipped if module disabled or already reported above).
	collectors := []struct {
		id string
		fn func(from, to, pFrom, pTo time.Time) (module.WeeklySection, error)
	}{
		{"practice", w.weeklyPracticeStats},
		{"codelab", w.weeklyCodelabStats},
		{"rss", w.weeklyRSSStats},
		{"hot", w.weeklyHotStats},
		{"notes", w.weeklyNotesStats},
		{"warnings", w.weeklyWarningsStats},
		{"activity", w.weeklyActivityStats},
	}
	for _, c := range collectors {
		if seen[c.id] || !w.isWeeklyModuleIncluded(c.id, cfg) {
			continue
		}
		sec, err := c.fn(from, to, prevFrom, prevTo)
		if err != nil {
			sections = append(sections, module.WeeklySection{Module: c.id, Title: c.id, Error: err.Error()})
			continue
		}
		seen[c.id] = true
		sections = append(sections, sec)
	}
	sections = append(sections, w.collectExtendedSections(ctx, from, to, seen)...)
	return sections
}

func inRange(t, from, to time.Time) bool {
	return !t.Before(from) && t.Before(to)
}

func (w *Module) weeklyPracticeStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "practice", Title: "学习", Lists: map[string][]module.WeeklyListItem{}}
	ps := w.st.PracticeStore()
	atts, err := ps.ListPracticeAttempts("")
	if err != nil {
		return sec, err
	}
	revs, _ := ps.ListPracticeCardReviews("")
	ivs, _ := ps.ListPracticeInterviews()
	cards, _ := ps.ListPracticeCards("", "")
	cardMap := map[string]modpractice.PracticeCard{}
	for _, c := range cards {
		cardMap[c.ID] = c
	}

	curAtt, prevAtt := 0, 0
	for _, a := range atts {
		if inRange(a.FinishedAt, from, to) {
			curAtt++
		} else if inRange(a.FinishedAt, pFrom, pTo) {
			prevAtt++
		}
	}
	curRev, prevRev, curLapse := 0, 0, 0
	lapseByCard := map[string]int{}
	for _, r := range revs {
		if inRange(r.ReviewedAt, from, to) {
			curRev++
			if r.Grade == "again" {
				curLapse++
				lapseByCard[r.CardID]++
			}
		} else if inRange(r.ReviewedAt, pFrom, pTo) {
			prevRev++
		}
	}
	curIV, prevIV := 0, 0
	for _, iv := range ivs {
		if inRange(iv.StartedAt, from, to) {
			curIV++
		} else if inRange(iv.StartedAt, pFrom, pTo) {
			prevIV++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "做题记录", Current: curAtt, Previous: prevAtt, Unit: "次"},
		{Label: "知识卡片复习", Current: curRev, Previous: prevRev, Unit: "次"},
		{Label: "模拟面试", Current: curIV, Previous: prevIV, Unit: "场"},
	}
	if len(lapseByCard) > 0 {
		type kv struct {
			id string
			n  int
		}
		var list []kv
		for k, v := range lapseByCard {
			list = append(list, kv{k, v})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].n > list[j].n })
		for i, item := range list {
			if i >= 5 {
				break
			}
			front := item.id
			if c, ok := cardMap[item.id]; ok {
				front = c.Front
			}
			sec.Lists["最常忘的卡片"] = append(sec.Lists["最常忘的卡片"], module.WeeklyListItem{
				Title:  front,
				Detail: fmt.Sprintf("本周遗忘 %d 次", item.n),
			})
		}
	}
	return sec, nil
}

func (w *Module) weeklyCodelabStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "codelab", Title: "源码", Lists: map[string][]module.WeeklyListItem{}}
	cs := w.st.CodelabStore()
	progs, err := cs.ListCodelabProgress("")
	if err != nil {
		return sec, err
	}
	qas, _ := cs.ListCodelabQA("")
	reads, _ := cs.ListCodelabFilesRead("", "")

	curSteps, prevSteps := 0, 0
	for _, p := range progs {
		t := time.Unix(p.DoneAt, 0)
		if inRange(t, from, to) {
			curSteps++
		} else if inRange(t, pFrom, pTo) {
			prevSteps++
		}
	}
	curQA, prevQA := 0, 0
	for _, q := range qas {
		t := time.Unix(q.CreatedAt, 0)
		if inRange(t, from, to) {
			curQA++
		} else if inRange(t, pFrom, pTo) {
			prevQA++
		}
	}
	curRead, prevRead := 0, 0
	for _, rd := range reads {
		t := time.Unix(rd.ReadAt, 0)
		if inRange(t, from, to) {
			curRead++
		} else if inRange(t, pFrom, pTo) {
			prevRead++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "完成路线步骤", Current: curSteps, Previous: prevSteps, Unit: "步"},
		{Label: "已读源码文件", Current: curRead, Previous: prevRead, Unit: "个"},
		{Label: "源码问答", Current: curQA, Previous: prevQA, Unit: "次"},
	}
	return sec, nil
}

func (w *Module) weeklyRSSStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "rss", Title: "阅读", Lists: map[string][]module.WeeklyListItem{}}
	arts, err := w.st.RSSStore().ListRSSArticles(modrss.RSSFilter{Limit: 200})
	if err != nil {
		return sec, err
	}
	curRead, prevRead, curStar, prevStar := 0, 0, 0, 0
	for _, a := range arts {
		if inRange(a.SortAt, from, to) {
			if a.Read {
				curRead++
			}
			if a.Starred {
				curStar++
			}
		} else if inRange(a.SortAt, pFrom, pTo) {
			if a.Read {
				prevRead++
			}
			if a.Starred {
				prevStar++
			}
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "已读文章/视频", Current: curRead, Previous: prevRead, Unit: "篇"},
		{Label: "新增收藏", Current: curStar, Previous: prevStar, Unit: "篇"},
	}
	return sec, nil
}

func (w *Module) weeklyHotStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "hot", Title: "热点雷达", Lists: map[string][]module.WeeklyListItem{}}
	hs := w.st.HotStore()
	kws, err := hs.ListHotKeywords()
	if err != nil {
		return sec, err
	}
	watch, block := modhot.HotWords(kws)
	hits := func(from, to time.Time) ([]modhot.HotItem, error) {
		if len(watch) == 0 {
			return nil, nil
		}
		items, _, err := hs.ListHotItemsBetween(from.Unix(), to.Unix())
		out := items[:0]
		for _, it := range items {
			if len(modhot.HotMatches(it.Title, watch)) > 0 && len(modhot.HotMatches(it.Title, block)) == 0 {
				out = append(out, it)
			}
		}
		return out, err
	}
	cur, err := hits(from, to)
	if err != nil {
		return sec, err
	}
	for _, it := range cur[:min(len(cur), 5)] {
		sec.Lists["盯梢词命中"] = append(sec.Lists["盯梢词命中"], module.WeeklyListItem{Title: it.Title, Detail: it.Source})
	}
	metric := module.WeeklyMetric{Label: "盯梢词命中", Current: len(cur), Unit: "条"}
	// Samples are kept for a limited time (7 days by default), often too short for a comparison.
	if oldest := hs.OldestHotSample(); oldest > 0 && oldest <= pFrom.Unix()+24*3600 {
		prev, err := hits(pFrom, pTo)
		if err != nil {
			return sec, err
		}
		metric.Previous = len(prev)
	} else {
		metric.NoPrevious = true
	}
	sec.Metrics = []module.WeeklyMetric{metric}
	return sec, nil
}

func (w *Module) weeklyNotesStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "notes", Title: "笔记"}
	notes, err := w.st.NotesStore().ListNotes("")
	if err != nil {
		return sec, err
	}
	curNew, prevNew, curUpd, prevUpd := 0, 0, 0, 0
	for _, n := range notes {
		if inRange(n.CreatedAt, from, to) {
			curNew++
		} else if inRange(n.CreatedAt, pFrom, pTo) {
			prevNew++
		}
		if inRange(n.UpdatedAt, from, to) {
			curUpd++
		} else if inRange(n.UpdatedAt, pFrom, pTo) {
			prevUpd++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "新建笔记", Current: curNew, Previous: prevNew, Unit: "篇"},
		{Label: "编辑笔记", Current: curUpd, Previous: prevUpd, Unit: "篇"},
	}
	return sec, nil
}

func (w *Module) weeklyWarningsStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "warnings", Title: "自我警示", Lists: map[string][]module.WeeklyListItem{}}
	ws := w.st.WarningsStore()
	list, err := ws.ListWarnings("", "")
	if err != nil {
		return sec, err
	}
	curRelapse, prevRelapse, curResolved := 0, 0, 0
	type streakRow struct {
		text string
		days int
	}
	var streaks []streakRow
	for _, wn := range list {
		evs, _ := ws.ListWarningEvents(wn.ID)
		modwarnings.ReplayWarningState(&wn, evs, w.weeklyNow())
		if wn.Status == modwarnings.WarningStatusActive && wn.StreakDays > 0 {
			streaks = append(streaks, streakRow{text: wn.Text, days: wn.StreakDays})
		}
		for _, ev := range evs {
			if ev.Kind == modwarnings.WarningEventRelapse {
				if inRange(ev.At, from, to) {
					curRelapse++
					sec.Lists["本周再犯"] = append(sec.Lists["本周再犯"], module.WeeklyListItem{Title: wn.Text, Detail: ev.Note})
				} else if inRange(ev.At, pFrom, pTo) {
					prevRelapse++
				}
			} else if ev.Kind == modwarnings.WarningEventResolve && inRange(ev.At, from, to) {
				curResolved++
				sec.Lists["本周解除"] = append(sec.Lists["本周解除"], module.WeeklyListItem{Title: wn.Text, Detail: ev.Note})
			}
		}
	}
	sort.Slice(streaks, func(i, j int) bool { return streaks[i].days > streaks[j].days })
	for i, sr := range streaks {
		if i >= 3 {
			break
		}
		sec.Lists["坚持最长"] = append(sec.Lists["坚持最长"], module.WeeklyListItem{Title: sr.text, Detail: fmt.Sprintf("已坚持 %d 天", sr.days)})
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "警示再犯", Current: curRelapse, Previous: prevRelapse, Unit: "次"},
		{Label: "本周解除警示", Current: curResolved, Previous: 0, Unit: "条"},
	}
	return sec, nil
}

func (w *Module) weeklyActivityStats(from, to, pFrom, pTo time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{Module: "activity", Title: "活动流（本机）", LocalOnly: true}
	items, err := w.st.ListActivity(store.ActivityFilter{Limit: 500})
	if err != nil {
		return sec, err
	}
	cur, prev := 0, 0
	for _, it := range items {
		if inRange(it.At, from, to) {
			cur++
		} else if inRange(it.At, pFrom, pTo) {
			prev++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "本机工作事件", Current: cur, Previous: prev, Unit: "条"},
	}
	return sec, nil
}

// ---------------------------------------------------------------- Deterministic Markdown Table & Generation

// RenderMetricsTable generates the deterministic Markdown metrics table directly on the backend (never by AI).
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

// PreserveUserReflection keeps any "## 我的反思" section written by the user when regenerating a weekly note.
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

func totalSignalCount(sections []module.WeeklySection) int {
	sum := 0
	for _, s := range sections {
		for _, m := range s.Metrics {
			sum += m.Current
		}
	}
	return sum
}

// GenerateWeeklyReview builds a structured weekly review for the ISO week containing now,
// saving it deterministically under the "周报" root note (or local cache if Notes is disabled).
func (w *Module) GenerateWeeklyReview(ctx context.Context, now time.Time, force bool) (*store.CachedWeeklyReport, error) {
	isoWeek, from, to, _, _ := ISOWeekBounds(now)
	noteID := store.WeeklyReviewNoteID(isoWeek)
	loc, _ := w.st.GetWeeklyReviewLocal()

	// Check existing note first when !force (idempotent, never overwrites unless user confirms regenerate).
	var existingContent string
	notesEnabled := notescontract.CreateV1.Available(w.Broker) && w.blockEnabled("notes")
	if notesEnabled {
		if existing, err := w.st.NotesStore().GetNote(noteID); err == nil && existing != nil && existing.DeletedAt == nil {
			existingContent = existing.Content
			if !force {
				rep := &store.CachedWeeklyReport{
					Week:        isoWeek,
					NoteID:      existing.ID,
					Overview:    extractFirstParagraph(existing.Content),
					Markdown:    existing.Content,
					GeneratedAt: existing.UpdatedAt.Unix(),
				}
				return rep, nil
			}
		}
	} else if !force && loc.Reports != nil {
		if prev, ok := loc.Reports[isoWeek]; ok {
			return &prev, nil
		}
	}

	sections := w.CollectWeeklySections(ctx, from, to)
	tableMD := RenderMetricsTable(sections)

	overview := fmt.Sprintf("这是 %s（%s – %s）的每周回顾数据汇总。", isoWeek, from.Format("01-02"), to.AddDate(0, 0, -1).Format("01-02"))
	var nextSteps []string
	var narrativeMD string

	// Only call AI if data is non-sparse (>= 3 total points) and AI is configured.
	if w.AI != nil && w.AI.Configured() && totalSignalCount(sections) >= 3 {
		secJSON, _ := json.Marshal(sections)
		prompt := fmt.Sprintf(`请根据以下本周真实统计数据写一份简洁深刻的中文每周回顾。
严格遵守：绝不编造任何未出现的数字，只解读给定 JSON 里的数据！
严格输出 JSON：
{
  "overview": "3-4 句话概括本周整体进展",
  "next_steps": ["下周具体可执行建议1", "建议2", "建议3"],
  "narrative_md": "包含以下小节的 Markdown：\n## 进步与退步\n...\n## 反复遗忘的知识点\n...\n## 本周关注\n..."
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

	if notesEnabled {
		cfg, _ := w.st.GetWeeklyReviewSettings()
		parentID := cfg.ParentNoteID
		if parentID == "" {
			parentID = store.WeeklyReviewRootID()
			// Ensure deterministic root "周报" folder note exists.
			_, _ = w.saveNote(ctx, notescontract.CreateReq{ID: parentID, Title: "周报", Markdown: "# 每周回顾\n\n每周自动汇总学习、源码、阅读、日程与警示数据。\n", Source: "每周回顾"})
		}
		if note, err := w.saveNote(ctx, notescontract.CreateReq{ID: noteID, ParentID: parentID, Title: fmt.Sprintf("周报 · %s", isoWeek), Markdown: finalMD, Overwrite: force, Source: "每周回顾"}); err == nil {
			savedNoteID = note.ID
		}
	}

	report := store.CachedWeeklyReport{
		Week:        isoWeek,
		NoteID:      savedNoteID,
		Overview:    overview,
		NextSteps:   nextSteps,
		Markdown:    finalMD,
		GeneratedAt: now.UTC().Unix(),
	}
	if loc.Reports == nil {
		loc.Reports = map[string]store.CachedWeeklyReport{}
	}
	loc.Reports[isoWeek] = report
	loc.LastReport = &report
	_ = w.st.SaveWeeklyReviewLocal(loc)
	if w.Bus != nil {
		w.Bus.Publish(events.Event{
			Type:    "weekly.generated",
			Source:  "weekly",
			Summary: "每周回顾已生成：" + isoWeek,
			Detail:  report.Overview,
			Link:    &events.Link{Module: "notes", Ref: report.NoteID},
			Payload: map[string]any{
				"week":      isoWeek,
				"note_id":   report.NoteID,
				"summary":   report.Overview,
				"dedup_key": "weekly:" + isoWeek,
			},
		})
	}
	return &report, nil
}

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

// ---------------------------------------------------------------- Weekly Scheduler (Sunday 21:00 + Missed-Run Catchup)

// ShouldAutoGenerate checks if the scheduled time for this week (or a recently missed previous
// week within 72 hours, e.g. Monday morning catch-up) has passed and hasn't been auto-generated yet.
func ShouldAutoGenerate(now time.Time, cfg store.WeeklyReviewSettings, loc store.WeeklyReviewLocal) (week string, target time.Time, ok bool) {
	if !cfg.AutoEnabled || !loc.AutoGenOnThisDevice {
		return "", time.Time{}, false
	}
	isoWeek, from, _, prevFrom, _ := ISOWeekBounds(now)
	offsetDays := cfg.Weekday - 1
	if cfg.Weekday == 0 {
		offsetDays = 6 // Sunday is day +6 from Monday
	}
	triggerAt := time.Date(from.Year(), from.Month(), from.Day()+offsetDays, cfg.Hour, cfg.Minute, 0, 0, now.Location())
	if !now.Before(triggerAt) {
		if loc.LastAutoWeek != isoWeek {
			return isoWeek, now, true
		}
		return "", time.Time{}, false
	}
	// Missed-run catch-up for the immediately preceding week (within 72h of its scheduled trigger).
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

// Start implements module.Starter so the kernel starts the weekly review scheduler on App.Run.
func (w *Module) Start() { w.StartWeeklyScheduler() }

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
		// Initial catch-up check shortly after startup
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

func (w *Module) checkAutoWeekly() {
	cfg, _ := w.st.GetWeeklyReviewSettings()
	loc, _ := w.st.GetWeeklyReviewLocal()
	now := w.weeklyNow()
	if week, target, ok := ShouldAutoGenerate(now, cfg, loc); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := w.GenerateWeeklyReview(ctx, target, false); err == nil {
			loc2, _ := w.st.GetWeeklyReviewLocal()
			loc2.LastAutoWeek = week
			_ = w.st.SaveWeeklyReviewLocal(loc2)
		}
	}
}

// ---------------------------------------------------------------- HTTP Handlers

func (w *Module) handleWeeklyCurrent(rw http.ResponseWriter, r *http.Request) {
	now := w.weeklyNow()
	isoWeek, from, to, _, _ := ISOWeekBounds(now)
	sections := w.CollectWeeklySections(r.Context(), from, to)
	loc, _ := w.st.GetWeeklyReviewLocal()
	cfg, _ := w.st.GetWeeklyReviewSettings()
	httpx.WriteJSON(rw, http.StatusOK, map[string]any{
		"week":        isoWeek,
		"from":        from.Format("2006-01-02"),
		"to":          to.AddDate(0, 0, -1).Format("2006-01-02"),
		"sections":    sections,
		"last_report": loc.LastReport,
		"settings":    cfg,
		"local":       loc,
	})
}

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
	httpx.WriteJSON(rw, http.StatusOK, rep)
}

func (w *Module) handleWeeklyGetSettings(rw http.ResponseWriter, r *http.Request) {
	cfg, _ := w.st.GetWeeklyReviewSettings()
	loc, _ := w.st.GetWeeklyReviewLocal()
	httpx.WriteJSON(rw, http.StatusOK, map[string]any{"settings": cfg, "local": loc})
}

func (w *Module) handleWeeklyPutSettings(rw http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings *store.WeeklyReviewSettings `json:"settings"`
		Local    *store.WeeklyReviewLocal    `json:"local"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(rw, http.StatusBadRequest, errors.New("参数格式错误"))
		return
	}
	if body.Settings != nil {
		_ = w.st.SaveWeeklyReviewSettings(*body.Settings)
	}
	if body.Local != nil {
		cur, _ := w.st.GetWeeklyReviewLocal()
		cur.AutoGenOnThisDevice = body.Local.AutoGenOnThisDevice
		_ = w.st.SaveWeeklyReviewLocal(cur)
	}
	w.handleWeeklyGetSettings(rw, r)
}
