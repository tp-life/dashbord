// 学习模块组合根及 HTTP 适配器，负责装配存储、能力和训练入口。
package practice

import (
	"context"
	"crypto/sha256"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"dashbord/modules/practice/infrastructure"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// CalendarItem is a decoupled calendar item emitted by practice for host schedule integration.
type CalendarItem struct {
	ID      string
	Title   string
	AllDay  bool
	StartAt time.Time
	EndAt   time.Time
	Source  string
	Ref     string
	Done    bool
	Link    *events.Link
}

// PlannerProblemRef is one problem entry in PlannerSummary.
type PlannerProblemRef struct {
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty"`
}

// PlannerSummary tells the host daily planner what is due in practice today.
type PlannerSummary struct {
	CardsDue int                 `json:"cards_due"`
	Problems []PlannerProblemRef `json:"problems"`
}

// Module implements the Learning (Practice) built-in module:
// 组合题库、运行器、复习调度、知识卡片和模拟面试。
type Module struct {
	disabled rollout
	Store    *Store
	Events   *events.Bus
	AI       LLMStreamer
	Tutor    application.TutorModel
	// Speech 独立绑定宿主语音配置，未提供时仍可载入字幕，不能回退到文本模型。
	Speech    application.SpeechModel
	tutorGate application.TutorGate
	tutorWake chan struct{}
	noteGate  noteGate
	// 只合并唤醒信号。任务状态保存在本机库，宿主重启时无需从内存恢复队列。
	batchWake   chan struct{}
	chapterWake chan struct{}
	// Broker reaches notes (save as note, notes.create.v1); nil disables saving.
	Broker  *broker.Broker
	LC      *LeetCodeClient
	DataDir string
	Now     func() time.Time

	// 本机通知能力由宿主组合根注入，缺少任一端口时只保留站内建议。
	AdviceAvailable func() bool
	NotifyAdviceV1  func(context.Context, AdviceNoticeV1) error
	DraftOwner      func(*http.Request) string
	// 内核的本机设置按整项保存，同一模块的并发请求须先串行比对原值，以免旧页面重新开启已撤销的面试权限。
	settingsMu sync.Mutex
	runMu      sync.Mutex
	proofs     map[string]runProof
	labProofs  map[string]labReceipt
	catalogMu  sync.Mutex
	catalog    CatalogSyncStatus
	dailyMu    sync.Mutex
	dailyTry   time.Time          // last attempt to fetch the problem of the day
	stop       context.CancelFunc // ends background work on Close
	ctx        context.Context
}

// New creates the practice module backed by the host kernel's *wbstore.Store.
func New(wb *wbstore.Store, dataDir string) *Module {
	return NewWithStore(NewStore(wb), dataDir)
}

// NewWithStore 接收已配置仓储 st（*Store）和数据目录 dataDir（string），返回初始化后的学习模块。
// 启动时冻结本机开放范围，避免一次操作中途变更权限。无额外返回错误，存储初始化沿用宿主处理。
func NewWithStore(st *Store, dataDir string) *Module {
	m := &Module{
		disabled:    disabledExtensions(os.Getenv("DASHBORD_PRACTICE_DISABLED")),
		Store:       st,
		batchWake:   make(chan struct{}, 1),
		tutorWake:   make(chan struct{}, 1),
		chapterWake: make(chan struct{}, 1),
		LC:          NewLeetCodeClient(nil),
		DataDir:     dataDir,
		Now:         time.Now,
	}
	m.ctx, m.stop = context.WithCancel(context.Background())
	m.seedBuiltins()
	go st.retryPending(m.ctx)
	return m
}

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter 无参数，返回绑定本机导师撤销处理的同步适配器。远端变更提交后立刻废止依赖旧记忆的临时操作，无错误。
func (m *Module) SyncAdapter() syncer.Adapter {
	a := NewPracticeAdapter(m.Store)
	a.invalidateMemory = m.tutorGate.InvalidateMemories
	// 无参回调在远端事务提交后复查本机授权。来源缺失时中止受影响的请求，不修改同步记录。
	a.recheckSources = func() {
		m.tutorGate.RecheckMemories(m.Store)
		m.tutorGate.RecheckReports(m.Store)
	}
	a.invalidateBudget = m.tutorGate.InvalidateBudget
	return a
}

func (m *Module) ID() string { return "practice" }

// Close 无参数，取消仍在执行的导师请求与后台任务。未启动后台任务的宿主也可安全调用，始终返回空错误。
func (m *Module) Close() error {
	m.tutorGate.Close()
	if m.stop != nil {
		m.stop()
	}
	return nil
}

// aiReady reports whether an AI model is configured (the service itself always exists in the app).
func (m *Module) aiReady() bool { return m.AI != nil && m.AI.Configured() }

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// statementText is the plain-text statement given to the AI, cut to a bounded length.
func statementText(c *PracticeContentCache, limit int) string {
	if c == nil {
		return ""
	}
	return truncateRunes(strings.TrimSpace(html.UnescapeString(htmlTagRe.ReplaceAllString(c.HTML, ""))), limit)
}

// now 无参数，返回最近确认计划时区的当前时间。无计划或旧库暂不可读时沿用宿主时间，不改变事件时间戳。
func (m *Module) now() time.Time {
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	if m.Store != nil {
		now, _ = m.Store.reviewTime(now)
	}
	return now
}

// emitChanged 无参数，事务提交后先核对仍在使用的学习依据，再通知界面刷新。来源失效时取消依赖它的请求，无返回值。
func (m *Module) emitChanged() {
	m.tutorGate.RecheckMemories(m.Store)
	if m.Events != nil {
		m.Events.Publish(events.Event{
			Type:     TypePracticeChanged,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  "practice updated",
		})
	}
}

func (m *Module) seedBuiltins() {
	seeds := BuiltinProblems()
	probs := make([]PracticeProblem, 0, len(seeds))
	for _, s := range seeds {
		probs = append(probs, s.Problem)
	}
	_ = m.Store.UpsertPracticeProblems(append(probs, builtinCatalog().Problems...))
	for _, l := range BuiltinLists() {
		cur, err := m.Store.GetPracticeList(l.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			continue
		}
		if err == nil && cur.Name == l.Name && cur.Kind == l.Kind && slices.Equal(cur.Slugs, l.Slugs) {
			continue
		}
		l.UpdatedAt = 1 // keeps the user's own lists first
		_ = m.Store.SyncUpsertPracticeList(l)
	}
}

func (m *Module) builtinSeedMap() map[string]BuiltinProblemSeed {
	out := map[string]BuiltinProblemSeed{}
	for _, s := range BuiltinProblems() {
		out[s.Problem.Slug] = s
	}
	return out
}

// ---------------------------------------------------------------- Summary & CalendarSource

// Summary 接收宿主上下文，返回学习摘要与可选错误。休假仅显示状态，原始训练记录继续保留。
func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	now := m.now()
	today, err := m.confirmedToday(now)
	if err != nil {
		return module.Summary{}, err
	}
	dueProbs, dueCards := today.DueProblems, today.DueCards
	cfg, _ := m.Store.GetPracticeSettings()
	doneToday := 0
	for _, it := range today.Items {
		if it.DoneToday {
			doneToday++
		}
	}
	target := len(today.Items)
	headline := fmt.Sprintf("今日 %d/%d · 待复习 %d 题 %d 卡", doneToday, target, dueProbs, dueCards)
	metrics := []module.Metric{
		{Key: "today", Label: "今日", Value: fmt.Sprintf("%d/%d", doneToday, target)},
		{Key: "due_probs", Label: "待复习题", Value: strconv.Itoa(dueProbs)},
		{Key: "due_cards", Label: "待复习卡", Value: strconv.Itoa(dueCards)},
	}
	// 关闭激励同时隐藏摘要字段，避免首页或其它宿主组件继续显示连续天数。
	if !cfg.HideStreak {
		headline += fmt.Sprintf(" · 连续 %d 天", today.Streak)
		metrics = append(metrics, module.Metric{Key: "streak", Label: "连续打卡", Value: fmt.Sprintf("%d 天", today.Streak)})
	}
	if today.ReviewPaused {
		headline = "复习休假中，自动派题已暂停"
	}
	return module.Summary{
		ModuleID:  m.ID(),
		Title:     "学习",
		Kind:      module.KindBuiltin,
		State:     module.ToneOK,
		Headline:  headline,
		UpdatedAt: now.UTC(),
		Metrics:   metrics,
	}, nil
}

// CalendarItems 接收起止时间，返回范围内的学习日历提醒或读取错误。休假不发布新提醒，不操作已预约的时间块。
func (m *Module) CalendarItems(from, to time.Time) ([]CalendarItem, error) {
	cfg, _ := m.Store.GetPracticeSettings()
	if !cfg.ShowInCalendar {
		return nil, nil
	}
	now := m.now()
	if m.reviewWindow(now).Paused {
		return nil, nil
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	// 按已确认时区的下一个日界结束，夏令时切换日不一定有 24 小时。
	dayEnd := dayStart.AddDate(0, 0, 1)
	if !dayStart.Before(to) || !dayEnd.After(from) {
		return nil, nil
	}
	plan, err := m.confirmedToday(now)
	if err != nil {
		return nil, err
	}
	dueProbs, dueCards := plan.DueProblems, plan.DueCards
	done := 0
	for _, it := range plan.Items {
		if it.DoneToday {
			done++
		}
	}
	title := fmt.Sprintf("今日学习 (%d/%d 题 · %d 卡待复习)", done, len(plan.Items), dueCards)
	if dueProbs > 0 {
		title = fmt.Sprintf("今日学习 (%d/%d 题 · %d 题 %d 卡待复习)", done, len(plan.Items), dueProbs, dueCards)
	}
	return []CalendarItem{{
		ID:      "practice:" + dayStart.Format("2006-01-02"),
		Title:   title,
		AllDay:  true,
		StartAt: dayStart,
		EndAt:   dayEnd,
		Source:  "practice",
		Ref:     dayStart.Format("2006-01-02"),
		Done:    len(plan.Items) > 0 && done >= len(plan.Items),
		Link:    &events.Link{Module: "practice"},
	}}, nil
}

// Mount 接收宿主路由器 r，登记学习能力、导师操作和源码入口，无返回值。路由冲突由宿主在组装时报告。
func (m *Module) Mount(r chi.Router) {
	r.Route("/practice", func(r chi.Router) {
		// Today & Overview
		r.Get("/today", m.handleToday)
		// 工作台只按已经展示的组件请求必要摘要，隐藏组件不预取任何个人记录。
		r.Get("/home", m.handleHomeSummary)
		r.Get("/study-week", m.handleStudyWeek)
		r.Get("/navigation", m.handleNavigation)
		r.Get("/knowledge", m.handleKnowledge)
		r.Get("/materials", m.handleMaterials)
		r.Post("/materials", m.handleMaterialChange)
		r.Post("/materials/original", m.handleReadingMark)
		r.Post("/materials/tutor-passage", m.handleTutorPassage)
		r.Post("/materials/marks", m.handleMarkBatch)
		r.Post("/materials/reading", m.handleReading)
		r.Post("/materials/card", m.handleMaterialCard)
		r.Post("/materials/exchange", m.handleMaterialExchange)
		r.Post("/materials/match", m.handleMaterialMatch)
		r.Get("/materials/chapters", m.handleChapters)
		r.Post("/materials/chapters", m.handleChapters)
		r.Post("/knowledge/relations", m.handleRelation)
		r.Post("/knowledge/merge", m.handleConceptMerge)
		r.Post("/knowledge/preview", m.handleMaterialPreview)
		r.Post("/navigation", m.handleNavigation)
		// 离线入口只验证本机工作区，不返回学习内容。
		r.Get("/offline-access", m.handleOfflineAccess)
		r.Get("/preview-access", m.handlePreviewAccess)
		r.Get("/study-day", m.handleStudyDay)
		r.Post("/study-day", m.handleStudyDay)
		r.Post("/study-day/preview", m.handleStudyDay)
		r.Post("/study-day/compare", m.handlePlanComparison)
		r.Post("/study-day/calendar", m.handleStudyBooking)
		r.Post("/study-day/note", m.handleFocusNote)
		r.Get("/tutor/advice", m.handleAdvice)
		r.Post("/tutor/advice", m.handleAdvice)
		r.Get("/tutor/memories", m.handleMemories)
		r.Post("/tutor/memories", m.handleMemories)
		r.Get("/tutor/queue", m.handleTutorQueue)
		r.Post("/tutor/queue", m.handleTutorQueue)
		r.Get("/tutor", m.handleTutor)
		r.Post("/tutor", m.handleTutor)
		r.Get("/goals", m.handleGoals)
		r.Post("/goals/records", m.handleGoalRecords)
		r.Post("/goals", m.handleGoals)
		r.Post("/goals/exchange", m.handleRouteExchange)
		r.Get("/reports", m.handleReports)
		r.Post("/reports", m.handleReports)
		r.Get("/stats", m.handleStats)
		r.Get("/mistakes", m.handleMistakes)
		r.Get("/problems/{slug}/solutions", m.handleSolutions)
		// 环境检测与保存可独立使用。执行入口另受宿主能力及本机隔离核验约束。
		r.Get("/research", m.handleResearch)
		r.Post("/research", m.disabled.guard("research", m.handleResearchSave))
		r.Post("/research/trace", m.disabled.guard("research", m.handleResearchTrace))
		// 课程目录仅提供本地模板。项目查询必须由本人按次显式授权。
		// 分享操作统一确认工作区，GET 只返回候选标签，正文须经显式选择。
		r.Get("/share", m.handleShare)
		r.Post("/share", m.handleShare)
		r.Get("/growth", m.handleGrowth)
		r.Post("/growth", m.handleGrowth)
		r.Get("/library", m.handleLibrary)
		r.Post("/library", m.handleLibrary)
		r.Get("/subjects", m.handleSubjects)
		r.Post("/subjects", m.disabled.guard("subjects", m.handleSubjects))
		r.Get("/language", m.handleLanguage)
		r.Post("/language", m.disabled.guard("english", m.handleLanguage))
		r.Get("/lab/cache", m.handleCacheCourse)
		r.Post("/lab/targets", m.disabled.guard("workshop", m.handleCacheTargets))
		r.Get("/lab", m.handleLab)
		r.Post("/lab", m.handleLabSave)
		r.Post("/lab/run", m.handleLabRun)
		r.Get("/training", m.handleDrills)
		r.Get("/training/offline", m.handleDrillDownload)
		r.Post("/training", m.handleDrills)
		r.Get("/mastery", m.handleMastery)
		r.Get("/mastery/attention", m.handleMasteryAttention)
		r.Post("/mastery", m.handleMastery)
		r.Put("/attempts/{id}/cause", m.handleCause)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handlePutSettings)
		r.Post("/settings/retry-sync", m.handleRetrySync)
		r.Get("/settings/personal", m.handlePersonalExport)
		r.Post("/settings/personal", m.handlePersonalExport)

		// Problems & Catalog
		r.Get("/problems", m.handleListProblems)
		r.Post("/problems/sync-catalog", m.handleSyncCatalog)
		r.Get("/problems/sync-catalog", m.handleCatalogStatus)
		r.Get("/problems/{slug}", m.handleGetProblem)
		r.Put("/problems/{slug}/draft", m.handleSaveDraft)
		r.Put("/problems/{slug}/flags", m.handleSaveFlags)
		r.Post("/problems/{slug}/run", m.handleRunProblem)
		r.Post("/problems/{slug}/format", m.handleFormatGo)
		r.Post("/problems/{slug}/check", m.handleCheckGo)
		r.Post("/problems/{slug}/attempts", m.handleCreateAttempt)
		r.Delete("/attempts/{id}", m.handleDeleteAttempt)
		r.Post("/attempts/{id}/review", m.handleReviewAttempt)
		r.Post("/attempts/{id}/save-note", m.handleSaveAttemptNote)
		r.Post("/problems/{slug}/hint", m.handleHint)
		r.Post("/problems/{slug}/answer", m.handleGetOrGenAnswer)
		r.Get("/problems/{slug}/community-solutions", m.handleCommunitySolutions)
		r.Post("/problems/{slug}/ask", m.handleAskProblem)

		// Review queue (problems + cards unified)
		r.Get("/review", m.handleReviewQueue)
		r.Get("/review/outlook", m.handleReviewOutlook)
		r.Post("/review/break", m.handleReviewBreak)
		r.Post("/review/relearn", m.handleRelearn)
		r.Post("/review/doubts", m.handleReviewDoubt)
		r.Get("/review-policy", m.handleReviewPolicy)
		r.Get("/review-policy/retention", m.handleRetentionAdvice)
		r.Post("/review-policy/preview", m.handleReviewPolicy)
		r.Post("/review-policy/confirm", m.handleReviewPolicy)

		// Lists
		r.Get("/lists", m.handleListLists)
		r.Post("/lists", m.handleCreateList)
		r.Put("/lists/{id}", m.handleUpdateList)
		r.Delete("/lists/{id}", m.handleDeleteList)

		// Decks & Knowledge Cards
		r.Get("/decks", m.handleListDecks)
		r.Post("/decks", m.handleCreateDeck)
		r.Put("/decks/{id}", m.handleUpdateDeck)
		r.Delete("/decks/{id}", m.handleDeleteDeck)
		r.Get("/cards", m.handleListCards)
		r.Post("/cards", m.handleCreateCard)
		r.Put("/cards/{id}", m.handleUpdateCard)
		r.Delete("/cards/{id}", m.handleDeleteCard)
		r.Post("/cards/{id}/review", m.handleReviewCard)
		r.Get("/cards/{id}/ratings", m.handleRatings)
		r.Post("/cards/{id}/ratings", m.handleRatings)
		r.Delete("/card-reviews/{id}", m.handleUndoCardReview)
		r.Post("/cards/batch", m.handleBatchCards)
		r.Post("/cards/generate", m.handleGenerateCards)
		r.Post("/cards/import", m.handleCardExchange)
		r.Post("/cards/exchange", m.handleCardExchange)
		r.Get("/cards/export", m.handleExportCards)

		// 两类自练复盘共用本机授权查询，单独保存各自的输入结构。
		r.Get("/interviews/review-access", m.handleJobReview)
		r.Post("/interviews/design-review", m.disabled.guard("architecture", m.handleDesignReview))
		r.Get("/interviews/job-review", m.handleJobReview)
		r.Post("/interviews/job-review", m.disabled.guard("job", m.handleJobReview))
		r.Get("/interviews/design-topics", m.handleDesignTopics)
		r.Get("/interviews", m.handleListInterviews)
		r.Post("/interviews", m.handleStartInterview)
		r.Get("/interviews/{id}", m.handleGetInterview)
		// 复盘出题单独核对当前身份和弱项，普通面试详情不附加任何发布权限。
		r.Get("/interviews/{id}/weaknesses", m.handleInterviewWeaknesses)
		r.Post("/interviews/{id}/message", m.handleInterviewMessage)
		r.Post("/interviews/{id}/finish", m.handleFinishInterview)
		r.Post("/interviews/{id}/save-note", m.handleSaveInterviewNote)
		r.Delete("/interviews/{id}", m.handleDeleteInterview)
	})
}

// ---------------------------------------------------------------- Schedule Replay & Deterministic Today

type TodayItem struct {
	Slug        string        `json:"slug"`
	FrontendID  string        `json:"frontend_id"`
	Title       string        `json:"title"`
	TitleCN     string        `json:"title_cn"`
	Difficulty  string        `json:"difficulty"`
	Tags        []string      `json:"tags"`
	Reason      string        `json:"reason"` // daily | review | list | weak_tag
	OverdueDays int           `json:"overdue_days,omitempty"`
	DoneToday   bool          `json:"done_today"`
	Schedule    ScheduleState `json:"schedule"`
}

// TodayPlan 只公开是否暂停，不公开返学日期和休假版本。
type TodayPlan struct {
	Accepted     bool        `json:"accepted,omitempty"`
	ReviewPaused bool        `json:"review_paused,omitempty"`
	Date         string      `json:"date"`
	Streak       int         `json:"streak"`
	Items        []TodayItem `json:"items"`
	DueProblems  int         `json:"due_problems"`
	DueCards     int         `json:"due_cards"`
	PendingCards int         `json:"pending_cards"`
	DailyDone    int         `json:"daily_done"`
}

// reviewPolicy 无参数，返回当前可重放策略。旧库不可读时只读入口保守沿用旧排期，确认接口会显式报错。
func (m *Module) reviewPolicy() domain.ReviewPolicy {
	env, err := m.Store.reviewEnv()
	if err == nil {
		if r, _, e := m.Store.reviewHead(env); e == nil {
			return r.Policy
		}
	}
	return domain.DefaultPolicy(false)
}

// replayUnit 接收有效策略 p、单元评分 events 和截止时刻 now，返回独立排期，无错误。
func replayUnit(p domain.ReviewPolicy, events []ReviewEvent, now time.Time) ScheduleState {
	return domain.ReplayReview(p, events, now, infrastructure.NewMemoryModel(p))
}

// problemSchedules 无参数，返回题目标识到排期的投影，读取失败时没有可展示的题目。
func (m *Module) problemSchedules() map[string]ScheduleState {
	attempts, _ := m.Store.ListPracticeAttempts("")
	return schedulesOf(attempts, m.reviewPolicy(), m.now())
}

// schedulesOf 接收作答列表、已选策略和截止时刻，返回按稳定题目标识分组的排期，不修改原列表，无错误。
func schedulesOf(attempts []PracticeAttempt, p domain.ReviewPolicy, now time.Time) map[string]ScheduleState {
	bySlug := map[string][]ReviewEvent{}
	for _, a := range attempts {
		bySlug[a.Slug] = append(bySlug[a.Slug], ReviewEvent{ID: a.ID, At: a.FinishedAt, Grade: a.Grade})
	}
	out := make(map[string]ScheduleState, len(bySlug))
	for slug, evs := range bySlug {
		out[slug] = replayUnit(p, evs, now)
	}
	return out
}

// CardUnit 将每个挖空的排期单独展示，问答卡使用零号单元。
type CardUnit struct {
	// 仅在重练队列提供原评分及临时顺序，避免正式到期与重练共用一次交互。
	Review      string        `json:"review_id,omitempty"`
	Order       int64         `json:"order,omitempty"`
	Repeats     int           `json:"repeats,omitempty"`
	Version     string        `json:"version,omitempty"`
	Card        PracticeCard  `json:"card"`
	Cloze       int           `json:"cloze"`
	Schedule    ScheduleState `json:"schedule"`
	IsNew       bool          `json:"is_new"`
	OverdueDays int           `json:"overdue_days"`
}

// dailyCardQueue 接收规划时刻 now，返回剩余队列。新卡同时占用总额和新增额度，读取偏好失败时沿用默认上限。
func (m *Module) dailyCardQueue(now time.Time) []CardUnit {
	w := m.reviewWindow(now)
	if w.Paused {
		return []CardUnit{}
	}
	queue, _, _ := m.cardsForWindow(now, w)
	return queue
}

// cardReviewUnits 接收规划时刻 now 及休假投影 w，返回到期单元、新单元、候选重练单元、今日初学数、已评分数和已补数量。缺失数据按空集处理。
// 各挖空独立重放。时钟超前的评分不占用当日额度，也不会将对应单元推迟到未来。
func (m *Module) cardReviewUnits(now time.Time, w domain.ReviewWindow) (due, newUnits, candidates []CardUnit, newToday, seenToday, done int) {
	policy := m.reviewPolicy()
	decks, _ := m.Store.ListPracticeDecks()
	suspendedDecks := map[string]bool{}
	for _, d := range decks {
		if d.Suspended {
			suspendedDecks[d.ID] = true
		}
	}
	cards, _ := m.Store.ListPracticeCards("", "active")
	reviews, _ := m.Store.ListPracticeCardReviews("")
	type key struct {
		cardID string
		cloze  int
	}
	byKey := map[key][]ReviewEvent{}
	for _, r := range reviews {
		k := key{r.CardID, r.Cloze}
		byKey[k] = append(byKey[k], ReviewEvent{ID: r.ID, At: r.ReviewedAt, Grade: r.Grade})
	}
	today := calendarDay(now, now.Location())
	// 仓储按时间升序读取。最早一条判断是否首次学习，最后一条判断是否已经占用今日额度。
	start := batchStart(now, w)
	for _, evs := range byKey {
		// 未来评分仍需要在排期中标记待核实，但不能占今日名额或掩盖之前已经提交的有效评分。
		for len(evs) > 0 && evs[len(evs)-1].At.After(now) {
			evs = evs[:len(evs)-1]
		}
		if len(evs) == 0 {
			continue
		}
		// 按返学时区回放本日首次评分前的记录，每个挖空独立占用名额，避免刷新后无限补发。
		if !w.Paused && w.Return != "" && !evs[len(evs)-1].At.Before(start) {
			i := 0
			for i < len(evs) && evs[i].At.Before(start) {
				i++
			}
			if i > 0 && w.Backlog(replayUnit(policy, evs[:i], now)) {
				done++
			}
		}
		if calendarDay(evs[len(evs)-1].At, now.Location()) != today {
			continue
		}
		seenToday++
		if calendarDay(evs[0].At, now.Location()) == today {
			newToday++
		}
	}
	for _, c := range cards {
		if suspendedDecks[c.DeckID] {
			continue
		}
		clozes := []int{0}
		if c.Kind == "cloze" {
			clozes = ParseClozeIndices(c.Front)
		}
		for _, cl := range clozes {
			evs := byKey[key{c.ID, cl}]
			st := replayUnit(policy, evs, now)
			if st.TotalCount == 0 {
				newUnits = append(newUnits, CardUnit{
					Card:     c,
					Cloze:    cl,
					Schedule: st,
					IsNew:    true,
				})
				continue
			}
			if st.IsDue(now) {
				due = append(due, CardUnit{
					Card:        c,
					Cloze:       cl,
					Schedule:    st,
					OverdueDays: st.OverdueDays(now),
				})
			} else if st.LastGrade == "again" && !w.Paused {
				// 最新正式评分决定能否重练。下一次正式到期后只派发正式任务，不把临时练习混入排期或限额。
				candidates = append(candidates, CardUnit{Card: c, Cloze: cl, Schedule: st, Review: st.LastID})
			}
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].OverdueDays != due[j].OverdueDays {
			return due[i].OverdueDays > due[j].OverdueDays
		}
		// 同一到期日优先低于保持目标的单元。保留更早逾期项及返学批次的优先权，避免长期积压。
		if diff := due[i].Schedule.RiskPriority() - due[j].Schedule.RiskPriority(); diff != 0 {
			return diff > 0
		}
		if due[i].Card.ID != due[j].Card.ID {
			return due[i].Card.ID < due[j].Card.ID
		}
		return due[i].Cloze < due[j].Cloze
	})
	sort.Slice(newUnits, func(i, j int) bool {
		if newUnits[i].Card.CreatedAt != newUnits[j].Card.CreatedAt {
			return newUnits[i].Card.CreatedAt < newUnits[j].Card.CreatedAt
		}
		if newUnits[i].Card.ID != newUnits[j].Card.ID {
			return newUnits[i].Card.ID < newUnits[j].Card.ID
		}
		return newUnits[i].Cloze < newUnits[j].Cloze
	})
	return due, newUnits, candidates, newToday, seenToday, done
}

// countDue 接收当前时间，返回实际可派发的题目和卡片数。休假与读取错误均避免发出额外提醒。
func (m *Module) countDue(now time.Time) (int, int) {
	w := m.reviewWindow(now)
	if w.Paused {
		return 0, 0
	}
	batch, err := m.problemBatch(now, w, m.problemSchedules(), m.skippedSlugs())
	if err != nil {
		return 0, 0
	}
	cards, _, _ := m.cardsForWindow(now, w)
	return len(batch.Allowed), len(cards)
}

// skippedSlugs are the problems taken out of the schedule (suspended or mastered).
func (m *Module) skippedSlugs() map[string]bool {
	flags, _ := m.Store.ListPracticeProblemFlags()
	skip := map[string]bool{}
	for _, f := range flags {
		if f.Suspended || f.Mastered {
			skip[f.Slug] = true
		}
	}
	return skip
}

// dailyProblems 接收规划时间、按提交顺序排列的作答和可选的已采纳题目，返回当日题目。题面缓存缺失时使用标识占位，未配置来源时回退到本地题池。
// 只根据今天之前的记录选题，今天的成绩仅标记进度。切换预算时不重复拉取源码活动或计算连续学习天数。
func (m *Module) dailyProblems(now time.Time, attempts []PracticeAttempt, accepted []domain.Task) []TodayItem {
	w := m.reviewWindow(now)
	if w.Paused {
		return []TodayItem{}
	}
	dateStr := now.Format("2006-01-02")
	cfg, _ := m.Store.GetPracticeSettings()
	problems, _ := m.Store.ListPracticeProblems()
	probMap := map[string]PracticeProblem{}
	for _, p := range problems {
		probMap[p.Slug] = p
	}

	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	doneTodaySet := map[string]bool{}
	var earlier, visible []PracticeAttempt
	for _, a := range attempts {
		if a.FinishedAt.After(now) {
			continue
		}
		visible = append(visible, a)
		if a.FinishedAt.Before(dayStart) {
			earlier = append(earlier, a)
		} else {
			doneTodaySet[a.Slug] = true
		}
	}
	policy := m.reviewPolicy()
	current := schedulesOf(visible, policy, now)
	// 采纳后不重抽题目。远端每日题晚到、不同设备的题库差异和新偏好仅影响下一次建议。
	// 完成标志仍取真实作答，不接受专注计时或日程完成作为成绩。没有本地题面时保留采纳时的标题。
	if accepted != nil {
		items := make([]TodayItem, 0, len(accepted))
		for _, t := range accepted {
			p := probMap[t.Ref]
			item := TodayItem{Slug: t.Ref, FrontendID: p.FrontendID, Title: t.Title, Difficulty: p.Difficulty, Tags: p.Tags, DoneToday: doneTodaySet[t.Ref], Schedule: current[t.Ref], Reason: "planned"}
			if t.Kind == "review" {
				item.Reason = "review"
				item.OverdueDays = item.Schedule.OverdueDays(now)
			}
			items = append(items, item)
		}
		return items
	}
	scheds := schedulesOf(earlier, policy, now)
	skip := m.skippedSlugs()
	// 把今日仍应等待的积压题从所有自动来源剔除，防止每日题、题单和薄弱标签绕过恢复上限。
	if w.Return != "" {
		batch, err := m.problemBatch(now, w, current, skip)
		if err != nil {
			return []TodayItem{}
		}
		for slug, st := range current {
			if st.IsDue(now) && !batch.Allowed[slug] {
				skip[slug] = true
			}
		}
	}
	for slug := range doneTodaySet {
		delete(skip, slug) // 当天做过的题即使刚标记掌握也要保留进度。
	}

	picked := map[string]bool{}
	var items []TodayItem
	// addItem 接收题目标识、推荐原因及逾期天数，按首次选中顺序去重，无返回值。
	addItem := func(slug, reason string, overdue int) {
		if picked[slug] {
			return
		}
		p, ok := probMap[slug]
		if !ok {
			p = PracticeProblem{Slug: slug, Title: slug, Difficulty: "Medium"}
		}
		picked[slug] = true
		items = append(items, TodayItem{
			Slug:        p.Slug,
			FrontendID:  p.FrontendID,
			Title:       p.Title,
			TitleCN:     p.TitleCN,
			Difficulty:  p.Difficulty,
			Tags:        p.Tags,
			Reason:      reason,
			OverdueDays: overdue,
			DoneToday:   doneTodaySet[slug],
			Schedule:    current[slug],
		})
	}

	// listSlugs 接收题单标识，返回题目顺序。已删除或尚未同步时返回空集合。
	listSlugs := func(id string) []string {
		l, err := m.Store.GetPracticeList(id)
		if err != nil {
			return nil
		}
		return l.Slugs
	}
	// next 接收题目标识序列，返回第一道可尝试的免费题。无候选时返回空字符串。
	next := func(slugs []string) string {
		for _, slug := range slugs {
			if _, attempted := scheds[slug]; !attempted && !picked[slug] && !skip[slug] && !probMap[slug].PaidOnly {
				return slug
			}
		}
		return ""
	}
	sourceSlugs := listSlugs(cfg.RecommendSource)

	// 官方每日题暂不可用或需要会员时，按题单顺序选取未完成题。
	freePool := m.recommendPool(problems)
	fallback := next(sourceSlugs)
	if fallback == "" {
		fallback = next(listSlugs(defaultDailyList))
	}
	if fallback == "" && len(freePool) > 0 {
		// 固定起点循环一周，先找未作答的题。全都做过时沿用第一道可用题，不能因起点已暂停而放弃整池。
		start := deterministicIndex("daily:"+dateStr, len(freePool))
		for i := range freePool {
			slug := freePool[(start+i)%len(freePool)].Slug
			if skip[slug] || slug == "" {
				continue
			}
			if fallback == "" {
				fallback = slug
			}
			if _, seen := scheds[slug]; !seen {
				fallback = slug
				break
			}
		}
	}
	daily := fallback
	if off, err := m.Store.GetPracticeDailyCache(beijingDate(now)); err == nil && off.Slug != "" && !off.PaidOnly && !probMap[off.Slug].PaidOnly && !skip[off.Slug] {
		solvedBefore := false // 官方题晚到时保留已经完成的替代题。
		for _, a := range visible {
			solvedBefore = solvedBefore || (a.Slug == fallback && !a.FinishedAt.Before(dayStart) && a.FinishedAt.Unix() < off.FetchedAt)
		}
		if !solvedBefore || doneTodaySet[off.Slug] {
			daily = off.Slug
		}
	}
	// 只有一个名额且用户开启到期复习时，先为最早到期的题目保留位置。
	// 不改写已有排期，关闭复习后仍沿用每日题及题单回退。
	reserveReview := cfg.IncludeReview && cfg.DailyCount == 1
	if daily != "" && !reserveReview && !skip[daily] {
		// 每日题与到期题重合时只占一格。保留复习身份，短时预算与自动调度都能识别该任务。
		if st, ok := scheds[daily]; cfg.IncludeReview && ok && st.IsDue(now) {
			addItem(daily, "review", st.OverdueDays(now))
		} else {
			addItem(daily, "daily", 0)
		}
	}

	// 复习开启后优先选择最早到期的题，同日按题目标识稳定排序。
	if cfg.IncludeReview && len(items) < cfg.DailyCount {
		type dueCandidate struct {
			slug    string
			overdue int
			dueAt   time.Time
		}
		var dues []dueCandidate
		for slug, st := range scheds {
			if skip[slug] || picked[slug] || probMap[slug].PaidOnly || !st.IsDue(now) {
				continue
			}
			dues = append(dues, dueCandidate{slug: slug, overdue: st.OverdueDays(now), dueAt: *st.DueAt})
		}
		sort.Slice(dues, func(i, j int) bool {
			if dues[i].overdue != dues[j].overdue {
				return dues[i].overdue > dues[j].overdue
			}
			if diff := scheds[dues[i].slug].RiskPriority() - scheds[dues[j].slug].RiskPriority(); diff != 0 {
				return diff > 0
			}
			if !dues[i].dueAt.Equal(dues[j].dueAt) {
				return dues[i].dueAt.Before(dues[j].dueAt)
			}
			return dues[i].slug < dues[j].slug
		})
		if len(dues) > 0 {
			addItem(dues[0].slug, "review", dues[0].overdue)
		}
	}

	if reserveReview && len(items) == 0 && daily != "" && !skip[daily] {
		addItem(daily, "daily", 0)
	}

	// 其余位置先按用户选定的题单顺序安排。
	for len(items) < cfg.DailyCount {
		slug := next(sourceSlugs)
		if slug == "" {
			break // 未选择题单或题单已完成，后续按标签补位。
		}
		addItem(slug, "list", 0)
	}

	// 按薄弱标签和难度偏好补齐空位，面试细节不会写入任务内容。
	if len(items) < cfg.DailyCount && len(freePool) > 0 {
		weakBoost := m.interviewWeakTagSet(dayStart)
		tagScores := m.computeTagMastery(m.masteryScope(problems, earlier), earlier, dayStart)
		tagScoreMap := map[string]float64{}
		for _, ts := range tagScores {
			tagScoreMap[ts.Tag] = ts.Score
		}
		var candidates []PracticeProblem
		for _, p := range freePool {
			if picked[p.Slug] || skip[p.Slug] {
				continue
			}
			if _, attempted := scheds[p.Slug]; attempted {
				continue
			}
			if matchesDiffPref(p.Difficulty, cfg.DifficultyPref) {
				candidates = append(candidates, p)
			}
		}
		if len(candidates) == 0 {
			for _, p := range freePool {
				if !picked[p.Slug] && !skip[p.Slug] {
					candidates = append(candidates, p)
				}
			}
		}
		// 同分时使用日期和题目标识打破平局，避免刷新改变次序。
		sort.Slice(candidates, func(i, j int) bool {
			si := problemWeaknessScore(candidates[i], tagScoreMap, weakBoost)
			sj := problemWeaknessScore(candidates[j], tagScoreMap, weakBoost)
			if math.Abs(si-sj) > 1e-6 {
				return si < sj
			}
			return deterministicHash(dateStr+":"+candidates[i].Slug) < deterministicHash(dateStr+":"+candidates[j].Slug)
		})
		for _, c := range candidates {
			if len(items) >= cfg.DailyCount {
				break
			}
			addItem(c.Slug, "weak_tag", 0)
		}
	}

	return items
}

// buildTodayPlan 接收当前时间，返回旧版今日题目与统计。沿用原入口的容错规则，未读取到记录时按空集合展示。
func (m *Module) buildTodayPlan(now time.Time) TodayPlan {
	// 公开能力和其他消费方保留原有推荐范围，不能通过摘要间接读取用户采纳时保存的标题。
	return m.todayWithProblems(now, nil)
}

// confirmedToday 接收已按规划时区换算的 now（time.Time），返回与今日页一致的计划或读取错误。
// 宿主摘要与日历只发布数量，不能把已采纳的私有任务标题和学习记录传递给外部调用方。
func (m *Module) confirmedToday(now time.Time) (TodayPlan, error) {
	accepted, err := m.Store.acceptedProblems(now)
	if err != nil {
		return TodayPlan{}, err
	}
	return m.todayWithProblems(now, accepted), nil
}

// todayWithProblems 接收规划时刻 now 和可选的采纳任务 accepted，返回当日题目及统计，无写入。
// 与旧版摘要共用进度计算，辅助统计读取失败时沿用旧接口空值。采纳记录读取失败由私有入口显式处理。
func (m *Module) todayWithProblems(now time.Time, accepted []domain.Task) TodayPlan {
	dateStr := now.Format(time.DateOnly)
	attempts, _ := m.Store.ListPracticeAttempts("")
	items := m.dailyProblems(now, attempts, accepted)
	dueProbs, dueCards := m.countDue(now)
	pendingCards, _ := m.Store.ListPracticeCards("", "pending")
	dailyDone := 0
	for _, it := range items {
		if it.DoneToday {
			dailyDone++
		}
	}
	return TodayPlan{
		Accepted:     accepted != nil,
		ReviewPaused: m.reviewWindow(now).Paused,
		Date:         dateStr,
		Streak:       m.computeStreak(now),
		Items:        items,
		DueProblems:  dueProbs,
		DueCards:     dueCards,
		PendingCards: len(pendingCards),
		DailyDone:    dailyDone,
	}
}

// recommendPool is what daily picks choose from: free problems that are on some list. The rest of a
// downloaded catalog is left out: it is mostly obscure, and it differs between devices (the catalog
// is not synced), which would give every device another plan.
func (m *Module) recommendPool(problems []PracticeProblem) []PracticeProblem {
	lists, _ := m.Store.ListPracticeLists(false)
	listed := map[string]bool{}
	for _, l := range lists {
		for _, slug := range l.Slugs {
			listed[slug] = true
		}
	}
	var pool, free []PracticeProblem
	for _, p := range problems {
		if p.PaidOnly {
			continue
		}
		free = append(free, p)
		if listed[p.Slug] {
			pool = append(pool, p)
		}
	}
	if len(pool) == 0 {
		pool = free
	}
	sort.Slice(pool, func(i, j int) bool { return pool[i].Slug < pool[j].Slug })
	return pool
}

// masteryScope limits tag coverage to problems worth solving: those on a list plus those already
// tried. Against the whole catalog every tag would look untouched.
func (m *Module) masteryScope(problems []PracticeProblem, attempts []PracticeAttempt) []PracticeProblem {
	scope := m.recommendPool(problems)
	in := map[string]bool{}
	for _, p := range scope {
		in[p.Slug] = true
	}
	tried := map[string]bool{}
	for _, a := range attempts {
		tried[a.Slug] = true
	}
	for _, p := range problems {
		if tried[p.Slug] && !in[p.Slug] {
			scope = append(scope, p)
		}
	}
	return scope
}

func deterministicHash(seed string) uint64 {
	sum := sha256.Sum256([]byte(seed))
	return binary.BigEndian.Uint64(sum[:8])
}

func deterministicIndex(seed string, n int) int {
	if n <= 0 {
		return 0
	}
	return int(deterministicHash(seed) % uint64(n))
}

func matchesDiffPref(diff, pref string) bool {
	switch strings.ToLower(pref) {
	case "easy":
		return strings.EqualFold(diff, "Easy")
	case "medium":
		return strings.EqualFold(diff, "Medium")
	case "hard":
		return strings.EqualFold(diff, "Hard")
	default:
		return true
	}
}

// interviewWeakTagSet collects the weak tags of interviews finished in the 30 days before asOf.
func (m *Module) interviewWeakTagSet(asOf time.Time) map[string]bool {
	ivs, _ := m.Store.ListPracticeInterviews()
	out := map[string]bool{}
	for _, iv := range ivs {
		if iv.FinishedAt == nil || iv.FinishedAt.After(asOf) || asOf.Sub(*iv.FinishedAt) > 30*24*time.Hour {
			continue
		}
		for _, t := range iv.WeakTags {
			if t = strings.TrimSpace(t); t != "" {
				out[t] = true
			}
		}
	}
	return out
}

func problemWeaknessScore(p PracticeProblem, tagScores map[string]float64, weakBoost map[string]bool) float64 {
	if len(p.Tags) == 0 {
		return 0.5
	}
	minScore := 1.0
	for _, t := range p.Tags {
		sc := tagScores[t]
		if weakBoost[t] {
			sc -= 0.35
		}
		if sc < minScore {
			minScore = sc
		}
	}
	return minScore
}

// activityByDay counts what was studied per local day: solved problems, reviewed cards and finished
// 源码 route steps.
func (m *Module) activityByDay(loc *time.Location) map[string]int {
	days := map[string]int{}
	add := func(t time.Time) { days[t.In(loc).Format("2006-01-02")]++ }
	attempts, _ := m.Store.ListPracticeAttempts("")
	for _, a := range attempts {
		add(a.FinishedAt)
	}
	reviews, _ := m.Store.ListPracticeCardReviews("")
	for _, r := range reviews {
		add(r.ReviewedAt)
	}
	for _, t := range m.codelabActivity() {
		add(t)
	}
	return days
}

// computeStreak 接收当前时刻，返回成长档案与源码公开活动合计的连续天数。关闭激励或无法读取可靠历史时不推测天数。
func (m *Module) computeStreak(now time.Time) int {
	cfg, err := m.Store.GetPracticeSettings()
	if err != nil || cfg.HideStreak {
		return 0
	}
	// 先释放本地快照，再通过公开能力获取源码活动，避免宿主单连接模式下等待自身。
	at, days, history, err := m.Store.growthDays(now)
	if err != nil {
		return 0
	}
	for _, v := range m.codelabActivity() {
		if !v.After(at) {
			days[v.In(at.Location()).Format(time.DateOnly)]++
		}
	}
	return domain.GrowthRhythm(days, at, history, cfg.WeeklyDays, cfg.RestDays).Current
}

// ---------------------------------------------------------------- Tag Mastery & Stats

type TagMastery struct {
	Tag       string  `json:"tag"`
	Total     int     `json:"total"`
	Solved    int     `json:"solved"`
	Coverage  float64 `json:"coverage"`
	IndepRate float64 `json:"indep_rate"`
	Score     float64 `json:"score"`
}

// computeTagMastery 接收题库、作答记录和计算时间，返回按标签的覆盖率与验证比例。仅本机验证无辅助通过计入分子。
// 保留旧统计所用的近因权重和全部作答分母。该指标用于推荐薄弱项，不能单独作为能力等级。
func (m *Module) computeTagMastery(problems []PracticeProblem, attempts []PracticeAttempt, now time.Time) []TagMastery {
	tagProblems := map[string]map[string]bool{}
	for _, p := range problems {
		for _, t := range p.Tags {
			if tagProblems[t] == nil {
				tagProblems[t] = map[string]bool{}
			}
			tagProblems[t][p.Slug] = true
		}
	}
	bySlug := map[string][]PracticeAttempt{}
	for _, a := range attempts {
		bySlug[a.Slug] = append(bySlug[a.Slug], a)
	}
	var out []TagMastery
	for tag, slugs := range tagProblems {
		if len(slugs) == 0 {
			continue
		}
		solved := 0
		var wSum, wIndep float64
		for slug := range slugs {
			atts := bySlug[slug]
			if len(atts) == 0 {
				continue
			}
			solved++
			for _, a := range atts {
				ageDays := math.Max(0, now.Sub(a.FinishedAt).Hours()/24)
				w := math.Exp(-ageDays / 30.0) // recency decay (30d half-life)
				wSum += w
				if a.fact().Independent() {
					wIndep += w
				}
			}
		}
		cov := float64(solved) / float64(len(slugs))
		indep := 0.0
		if wSum > 0 {
			indep = wIndep / wSum
		}
		out = append(out, TagMastery{
			Tag:       tag,
			Total:     len(slugs),
			Solved:    solved,
			Coverage:  math.Round(cov*100) / 100,
			IndepRate: math.Round(indep*100) / 100,
			Score:     math.Round(cov*indep*100) / 100,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}

// ---------------------------------------------------------------- HTTP Handlers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// handleToday 接收响应写入器和今日请求，无返回值。仅本模块的页面需要显示偏好，避免将它们加入公开的今日摘要。
// 偏好与统计互不依赖，分别读取，无需事务或写锁。读取偏好失败时保留练习入口并采用标准密度。
func (m *Module) handleToday(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	// 提供工作区身份的宿主必须检查当前用户，纯在线部署沿用路由认证。
	if (m.DraftOwner != nil || r.Header.Get("X-Practice-Scope") != "") && m.studyPrivateAccess(w, r) == "" {
		return
	}
	now := m.now()
	plan, err := m.confirmedToday(now)
	if err != nil {
		// 查询失败与没有采纳记录必须区分，否则暂时的读取故障会使用户误以为计划被新题覆盖。
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "无法核对已采纳的题目，请重新读取"})
		return
	}
	window := m.reviewWindow(now)
	if !plan.Accepted && !window.Paused {
		m.refreshDaily(now)
	}
	cfg, _ := m.Store.GetPracticeSettings()
	writeJSON(w, http.StatusOK, struct {
		TodayPlan
		Density      string `json:"density,omitempty"`
		HideStreak   bool   `json:"hide_streak,omitempty"`
		RefreshAfter int64  `json:"refresh_after"`
	}{plan, cfg.Density, cfg.HideStreak, reviewRefreshAfter(now, window)})
}

// handleRetrySync 接收响应写入器 w 与当前工作区的请求 r，无返回值。只重试已提交的本机意图，不修改设置或调用网络同步。
// flushPending 与自动重试共用串行锁，同键新写入有新的序号，旧回执不会误删后来修改。失败时保留未登记项。
func (m *Module) handleRetrySync(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.flushPending(); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "同步登记暂未完成，修改仍在本机，稍后会自动重试"})
		return
	}
	// 仅返回队列计数。重试期间其他标签可能继续修改，不假定刚才的成功意味着现在队列为空。
	var pending int
	if err := m.Store.db().QueryRow("SELECT count(*) FROM practice_pending").Scan(&pending); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法核对剩余的同步登记数，请刷新查看"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"pending_sync": pending})
}

// handleGetSettings 接收响应写入器 w 与 HTTP 请求 r，读取本机授权及同步登记状态。无返回值，输入及存储错误通过响应反馈。
func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := m.Store.GetPracticeSettings()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	local, err := m.Store.GetPracticeLocalSettings()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	var pending int
	if err = m.Store.db().QueryRow("SELECT count(*) FROM practice_pending").Scan(&pending); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// 协议声明是本机观察状态，不返回设备身份，也不允许旧表单通过保存设置解除版本限制。
	legacy, err := m.Store.incompatibleReviewPeer()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法核对学习同步兼容性"})
		return
	}
	goPath, goErr := ResolveGoBinary(local.GoBinaryPath)
	goErrStr := ""
	if goErr != nil {
		goErrStr = goErr.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":      cfg,
		"local":         local,
		"resolved_go":   goPath,
		"go_status_err": goErrStr,
		"pending_sync":  pending,
		"legacy_peer":   legacy,
	})
}

// handlePutSettings 接收响应写入器 w 和设置请求 r，无返回值。核对本机配置后保存偏好，版本不一致返回冲突，读写错误返回失败。
func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings *PracticeSettings      `json:"settings"`
		Local    *PracticeLocalSettings `json:"local"`
		Base     *PracticeLocalSettings `json:"local_base"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// 本机配置使用内核独立存储，不能与业务库共用事务。先检查再写入，避免发现并发撤权时已经保存其他表单字段。
	// 旧版客户端不传基线，保留原接口兼容性。新版页面只在编辑本机设置时提交完整基线。
	if body.Local != nil {
		m.settingsMu.Lock()
		defer m.settingsMu.Unlock()
		if body.Base != nil {
			actual, err := m.Store.GetPracticeLocalSettings()
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取本机授权失败"})
				return
			}
			if actual != *body.Base {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "本机权限或工具链已在其他页面修改，请刷新后重新确认"})
				return
			}
		}
	}
	if body.Settings != nil {
		if err := m.Store.SavePracticeSettings(*body.Settings); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if body.Local != nil {
		if err := m.Store.SavePracticeLocalSettings(*body.Local); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	m.emitChanged()
	m.handleGetSettings(w, r)
}

func (m *Module) handleListProblems(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	diff := strings.TrimSpace(r.URL.Query().Get("difficulty"))
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	showPaid := r.URL.Query().Get("show_paid") == "1"
	status := r.URL.Query().Get("status") // new | wrong | due | mastered

	problems, _ := m.Store.ListPracticeProblems()
	scheds := m.problemSchedules()
	flagsList, _ := m.Store.ListPracticeProblemFlags()
	flagsMap := map[string]PracticeProblemFlags{}
	for _, f := range flagsList {
		flagsMap[f.Slug] = f
	}

	failed := map[string]bool{}
	if status == "wrong" {
		attempts, _ := m.Store.ListPracticeAttempts("")
		for _, a := range attempts {
			if a.Grade == "again" {
				failed[a.Slug] = true
			}
		}
	}
	now := m.now()
	matchesStatus := func(slug string) bool {
		f, st := flagsMap[slug], scheds[slug]
		switch status {
		case "new":
			return st.TotalCount == 0 && !f.Mastered
		case "wrong": // failed at least once, until it is marked mastered
			return failed[slug] && !f.Mastered
		case "due":
			return st.IsDue(now) && !f.Mastered && !f.Suspended
		case "mastered":
			return f.Mastered
		}
		return true
	}
	tagCount := map[string]int{}

	type item struct {
		PracticeProblem
		Schedule ScheduleState        `json:"schedule"`
		Flags    PracticeProblemFlags `json:"flags"`
	}
	out := []item{}
	for _, p := range problems {
		if p.PaidOnly && !showPaid {
			continue
		}
		for _, t := range p.Tags {
			tagCount[t]++
		}
		if diff != "" && !strings.EqualFold(p.Difficulty, diff) || !matchesStatus(p.Slug) {
			continue
		}
		if tag != "" {
			has := false
			for _, t := range p.Tags {
				if t == tag {
					has = true
					break
				}
			}
			if !has {
				continue
			}
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(p.Title), q) &&
				!strings.Contains(strings.ToLower(p.TitleCN), q) &&
				!strings.Contains(strings.ToLower(p.Slug), q) &&
				!strings.Contains(strings.ToLower(p.FrontendID), q) {
				continue
			}
		}
		out = append(out, item{
			PracticeProblem: p,
			Schedule:        scheds[p.Slug],
			Flags:           flagsMap[p.Slug],
		})
	}
	tags := make([]string, 0, len(tagCount))
	for t := range tagCount {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool {
		if tagCount[tags[i]] != tagCount[tags[j]] {
			return tagCount[tags[i]] > tagCount[tags[j]]
		}
		return tags[i] < tags[j]
	})
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": len(out), "tags": tags})
}

// CatalogSyncStatus is the progress of the background catalog download. It only describes this
// process, and the catalog itself is a regenerable cache, so neither is synced between devices.
type CatalogSyncStatus struct {
	Running bool   `json:"running"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Error   string `json:"error,omitempty"`
}

const catalogPageSize = 100

// handleSyncCatalog fetches the matches of a search right away, or starts downloading the whole
// catalog in the background.
func (m *Module) handleSyncCatalog(w http.ResponseWriter, r *http.Request) {
	if search := strings.TrimSpace(r.URL.Query().Get("q")); search != "" {
		list, _, err := m.LC.FetchProblemList(r.Context(), catalogPageSize, 0, search)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "拉取力扣题库失败（已保留本地题库）: " + err.Error()})
			return
		}
		if err := m.Store.UpsertPracticeProblems(list); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		writeJSON(w, http.StatusOK, map[string]any{"synced": len(list)})
		return
	}
	m.catalogMu.Lock()
	if !m.catalog.Running {
		m.catalog = CatalogSyncStatus{Running: true}
		go m.syncCatalog()
	}
	st := m.catalog
	m.catalogMu.Unlock()
	writeJSON(w, http.StatusAccepted, st)
}

func (m *Module) handleCatalogStatus(w http.ResponseWriter, _ *http.Request) {
	m.catalogMu.Lock()
	defer m.catalogMu.Unlock()
	writeJSON(w, http.StatusOK, m.catalog)
}

func (m *Module) syncCatalog() {
	done, errText := 0, ""
	for {
		list, total, err := m.LC.FetchProblemList(m.ctx, catalogPageSize, done, "")
		if err == nil {
			err = m.Store.UpsertPracticeProblems(list)
		}
		if err != nil {
			errText = "拉取力扣题库失败（已保留拉到的题目）: " + err.Error()
			break
		}
		done += len(list)
		m.catalogMu.Lock()
		m.catalog.Done, m.catalog.Total = done, total
		m.catalogMu.Unlock()
		if len(list) == 0 || done >= total {
			break
		}
	}
	m.catalogMu.Lock()
	m.catalog.Running, m.catalog.Error = false, errText
	m.catalogMu.Unlock()
	m.emitChanged()
}

func (m *Module) loadProblemContent(ctx context.Context, slug string) (*PracticeProblem, *PracticeContentCache, []TestCase) {
	prob, _ := m.Store.GetPracticeProblem(slug)
	cached, _ := m.Store.GetPracticeContentCache(slug)

	if cached == nil {
		// Check builtin seed first or fetch from LeetCode CN
		if seed, ok := m.builtinSeedMap()[slug]; ok {
			if prob == nil {
				p := seed.Problem
				prob = &p
				_ = m.Store.UpsertPracticeProblems([]PracticeProblem{p})
			}
			samplesRaw, _ := json.Marshal(seed.Samples)
			cached = &PracticeContentCache{
				Slug:         slug,
				HTML:         seed.HTML,
				SamplesJSON:  string(samplesRaw),
				MetaJSON:     seed.Problem.Meta,
				CodeTemplate: seed.CodeTemplate,
				FetchedAt:    time.Now().UTC().Unix(),
			}
			_ = m.Store.SavePracticeContentCache(*cached)
		} else if p2, c2, err := m.LC.FetchProblemDetail(ctx, slug); err == nil {
			prob = p2
			cached = c2
			_ = m.Store.UpsertPracticeProblems([]PracticeProblem{*p2})
			_ = m.Store.SavePracticeContentCache(*c2)
		}
	}
	if prob == nil {
		prob = &PracticeProblem{Slug: slug, Title: slug, Difficulty: "Medium"}
	}
	var samples []TestCase
	if cached != nil && cached.SamplesJSON != "" {
		_ = json.Unmarshal([]byte(cached.SamplesJSON), &samples)
	}
	return prob, cached, samples
}

// handleGetProblem 接收响应写入器 w 与 HTTP 请求 r，加载题面以及当前身份可用的草稿和版本。无返回值，输入及存储错误通过响应反馈。
func (m *Module) handleGetProblem(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	prob, cached, samples := m.loadProblemContent(r.Context(), slug)
	w.Header().Set("Cache-Control", "private, no-store")
	// 复测独占一个便携草稿，隔离日常练习的解法；原稿只在普通入口加载。
	draftKey := slug
	retest := r.URL.Query().Get("retest") == "1"
	if retest {
		draftKey = "retest:" + slug
	}
	draft, err := m.Store.GetPracticeDraft(draftKey)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeJSON(w, 500, map[string]string{"error": "草稿读取失败，已停止加载编辑器"})
		return
	}
	access, err := m.accessFor(r)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取本机草稿密钥，请检查工作区"})
		return
	}
	answer, _ := m.Store.GetPracticeAnswer(slug)
	flags, _ := m.Store.GetPracticeProblemFlags(slug)
	attempts, _ := m.Store.ListPracticeAttempts(slug)

	evs := make([]ReviewEvent, 0, len(attempts))
	for _, a := range attempts {
		evs = append(evs, ReviewEvent{ID: a.ID, At: a.FinishedAt, Grade: a.Grade})
	}
	metaStr := prob.Meta
	if metaStr == "" && cached != nil {
		metaStr = cached.MetaJSON
	}
	meta, _ := ParseMetaData(metaStr)
	runSupported, unsupportedReason := SupportsLocalRun(meta)
	if runSupported {
		if _, reason := labEnvironment(r.Context(), "go"); reason != "" {
			runSupported = false
			unsupportedReason = reason
		}
	}

	htmlBody, template := "", ""
	if cached != nil {
		htmlBody = cached.HTML
		template = cached.CodeTemplate
	}
	draftCode := template
	if draft != nil {
		draftCode = draft.Code
		// 已提交的旧复测代码不自动填回新一轮。沿用原版本校验，避免覆盖另一设备尚未提交的内容。
		if retest && slices.ContainsFunc(attempts, func(a PracticeAttempt) bool { return a.Mode == "retest" && a.Code == draft.Code }) {
			draftCode = template
		}
	}

	// 复测日程已从成绩重放。首屏不下发历史代码、笔记和答案正文，避免在隐藏控件背后提前暴露解法。
	// 主动揭晓仍通过原答案接口完成，辅助标记沿用同一套规则。
	if retest {
		attempts = []PracticeAttempt{}
		answer = nil
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"problem":            prob,
		"html":               htmlBody,
		"code_template":      template,
		"draft_code":         draftCode,
		"draft_version":      draftVersion(draft),
		"draft_access":       access,
		"samples":            samples,
		"attempts":           attempts,
		"schedule":           replayUnit(m.reviewPolicy(), evs, m.now()),
		"flags":              flags,
		"has_answer":         answer != nil,
		"answer":             answer,
		"run_supported":      runSupported,
		"unsupported_reason": unsupportedReason,
	})
}

// handleSaveDraft 接收 HTTP 响应与已授权请求，返回当前版本或身份、冲突、存储错误。旧客户端仍可提交无版本的在线编辑。
func (m *Module) handleSaveDraft(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code    string `json:"code"`
		Version string `json:"version"`
		Scope   string `json:"scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if body.Scope != "" || body.Version != "" {
		access, err := m.accessFor(r)
		if err != nil || access != nil && body.Scope != access.Scope || access == nil && body.Scope != "" {
			writeJSON(w, 403, map[string]string{"error": "草稿身份已变化，请重新打开题目"})
			return
		}
	}
	slug := chi.URLParam(r, "slug")
	version, err := m.Store.saveVersion(r.Context(), slug, body.Code, body.Version)
	if errors.Is(err, errDraftChanged) {
		other, e := m.Store.GetPracticeDraft(slug)
		if e == nil || errors.Is(e, ErrNotFound) {
			code := ""
			if other != nil {
				code = other.Code
			}
			writeJSON(w, 200, map[string]any{"conflict": true, "code": code, "version": draftVersion(other)})
			return
		}
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "version": version})
}

func (m *Module) handleSaveFlags(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	var body PracticeProblemFlags
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.Slug = slug
	if err := m.Store.SavePracticeProblemFlags(body); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, body)
}

// handleRunProblem 接收响应写入器 w 与题目运行请求 r，无返回值。输入或隔离环境不可用返回错误，取消不签发成绩。
// 缓存只保存可再生的展示结果，不同步、不备份。单次覆盖不与进度共用事务，缓存失败不能使已完成的运行失效。
func (m *Module) handleRunProblem(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	var body struct {
		Code        string     `json:"code"`
		CustomCases []TestCase `json:"custom_cases"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prob, cached, samples := m.loadProblemContent(r.Context(), slug)
	metaStr := prob.Meta
	if metaStr == "" && cached != nil {
		metaStr = cached.MetaJSON
	}
	meta, err := ParseMetaData(metaStr)
	if err != nil {
		writeJSON(w, http.StatusOK, &RunResult{Supported: false, Unsupported: err.Error()})
		return
	}

	cfg, _ := m.Store.GetPracticeSettings()
	local, _ := m.Store.GetPracticeLocalSettings()
	flags, _ := m.Store.GetPracticeProblemFlags(slug)
	unordered := flags != nil && flags.UnorderedCmp

	workDir := filepath.Join(m.DataDir, "practice")
	opts := RunOptions{
		UnorderedCmp: unordered,
		CaseTimeout:  time.Duration(cfg.RunTimeoutSec) * time.Second,
	}

	cases := append([]TestCase{}, samples...)
	if len(body.CustomCases) > 0 {
		// 仅对缺少预期的自定义用例运行已验证参考答案，仍须经过同一隔离检查。
		var oracleNeed []int
		for i, cc := range body.CustomCases {
			if strings.TrimSpace(cc.Expected) == "" {
				oracleNeed = append(oracleNeed, i)
			}
		}
		customs := append([]TestCase{}, body.CustomCases...)
		if len(oracleNeed) > 0 {
			if ans, err := m.Store.GetPracticeAnswer(slug); err == nil && ans != nil && ans.Verified && strings.TrimSpace(ans.Code) != "" {
				if oracleRes, err := RunCases(r.Context(), local.GoBinaryPath, workDir, meta, ans.Code, customs, opts); err == nil && oracleRes.CompileOK {
					for _, idx := range oracleNeed {
						if idx < len(oracleRes.Cases) && oracleRes.Cases[idx].Error == "" {
							customs[idx].Expected = oracleRes.Cases[idx].Actual
						}
					}
				}
			}
		}
		for i, cc := range customs {
			if cc.Name == "" {
				cc.Name = fmt.Sprintf("自定义 %d", i+1)
			}
			cases = append(cases, cc)
		}
	}

	res, err := RunCases(r.Context(), local.GoBinaryPath, workDir, meta, body.Code, cases, opts)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// 容器清理时也可能收到停止请求。放弃本次回执，避免把半途退出写成答错并覆盖上一次的展示缓存。
	if r.Context().Err() != nil {
		return
	}
	// 失败和编译错误同样是可核对的证据。未运行、环境不可用和输入失效不能被当成失败。
	res.RunID = m.issueRun(runDigest(slug, body.Code, body.CustomCases, unordered), problemVersion(cached, metaStr), len(samples), res)
	// 缓存只用于结果展示，不持久化短期运行凭据。
	cachedResult := *res
	cachedResult.RunID = ""
	if raw, err := json.Marshal(cachedResult); err == nil {
		_ = m.Store.SavePracticeRunCache(slug, string(raw))
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleFormatGo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	formatted, err := FormatGo(body.Code)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "格式化失败（存在语法错误）: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"code": formatted})
}

func (m *Module) handleCheckGo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	diags := CheckGoSyntax(body.Code)
	writeJSON(w, http.StatusOK, map[string]any{"ok": len(diags) == 0, "diagnostics": diags})
}

// handleCreateAttempt 接收响应写入器 w 与 HTTP 请求 r，按本机验证结果保存作答，自评不能替代用例结果。无返回值，输入及存储错误通过响应反馈。
func (m *Module) handleCreateAttempt(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	var body struct {
		Mode        string     `json:"mode"`
		Grade       string     `json:"grade"`
		HintsUsed   int        `json:"hints_used"`
		UsedAnswer  bool       `json:"used_answer"`
		Operation   string     `json:"operation"`
		RunID       string     `json:"run_id"`
		CustomCases []TestCase `json:"custom_cases"`
		Code        string     `json:"code"`
		DurationS   int        `json:"duration_s"`
		Notes       string     `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.HintsUsed < 0 || NormalizeGrade(body.Grade) != body.Grade || body.Operation != "" && uuid.Validate(body.Operation) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请检查自评、提示级别和操作号"})
		return
	}
	grade := EnforceGradeCap(body.Grade, body.HintsUsed, body.UsedAnswer)
	run := m.verifiedRun(body.RunID, slug, body.Code, body.CustomCases)
	assessment := &domain.Assessment{Raw: body.Grade, Run: run}

	att, err := m.Store.CreatePracticeAttempt(PracticeAttempt{
		ID:         body.Operation,
		Slug:       slug,
		Mode:       body.Mode,
		Grade:      grade,
		HintsUsed:  body.HintsUsed,
		UsedAnswer: body.UsedAnswer,
		// 忽略旧版请求的 passed 自报字段，验证仅使用服务端短期记录。
		Passed:     run != nil && run.Result == "passed",
		Assessment: assessment,
		Code:       body.Code,
		DurationS:  body.DurationS,
		Notes:      body.Notes,
		FinishedAt: m.now().UTC(),
	})
	if errors.Is(err, errReuse) {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, att)
}

// handleReviewAttempt writes the AI review of an already saved attempt.
func (m *Module) handleReviewAttempt(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	att, err := m.Store.GetPracticeAttempt(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "记录不存在"})
		return
	}
	if strings.TrimSpace(att.Code) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "本次记录没有代码，无法点评"})
		return
	}
	prob, cached, _ := m.loadProblemContent(r.Context(), att.Slug)
	prompt := fmt.Sprintf("题目：%s (%s)\n难度：%s\n题面：%s\n用户 Go 代码：\n```go\n%s\n```\n自评：%s（提示级别：%d，看过答案：%v）\n\n请用中文简明点评：1. 时间与空间复杂度是否最优；2. 遗漏的边界情况；3. Go 写法改进建议；4. 面试官常见追问。",
		prob.TitleCN, prob.Slug, prob.Difficulty, statementText(cached, 2500), att.Code, att.Grade, att.HintsUsed, att.UsedAnswer)
	res, err := (legacyTutor{m, r, "code_review"}).Stream(r.Context(), ai.Request{
		System:   "你是资深 Go 算法面试官，点评客观精炼。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		legacyFailure(w, err)
		return
	}
	if err := m.Store.SetPracticeAttemptReview(att.ID, res.Text); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	att.AIReview = res.Text
	m.emitChanged()
	writeJSON(w, http.StatusOK, att)
}

func (m *Module) handleDeleteAttempt(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.Store.DeletePracticeAttempt(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleSaveAttemptNote(w http.ResponseWriter, r *http.Request) {
	if m.Broker == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "笔记模块未启用"})
		return
	}
	id := chi.URLParam(r, "id")
	att, err := m.Store.GetPracticeAttempt(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "记录不存在"})
		return
	}
	prob, _, _ := m.loadProblemContent(r.Context(), att.Slug)
	title := prob.TitleCN
	if title == "" {
		title = prob.Title
	}
	if prob.FrontendID != "" {
		title = prob.FrontendID + ". " + title
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# %s\n\n", title))
	sb.WriteString(fmt.Sprintf("- 难度：%s · 自评：%s · 用时：%ds\n\n", prob.Difficulty, att.Grade, att.DurationS))
	if att.Notes != "" {
		sb.WriteString("## 心得\n\n" + att.Notes + "\n\n")
	}
	if att.Code != "" {
		sb.WriteString("## Go 代码\n\n```go\n" + att.Code + "\n```\n\n")
	}
	if att.AIReview != "" {
		sb.WriteString("## AI 点评\n\n" + att.AIReview + "\n")
	}
	note, err := m.createNote(r.Context(), "刷题 · "+title, sb.String())
	if err != nil {
		status := http.StatusInternalServerError
		if capabilityUnavailable(err) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"note_id": note.ID})
}

func (m *Module) handleHint(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	slug := chi.URLParam(r, "slug")
	var body struct {
		Level int    `json:"level"` // 1, 2, 3
		Code  string `json:"code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Level < 1 || body.Level > 3 {
		body.Level = 1
	}
	prob, cached, _ := m.loadProblemContent(r.Context(), slug)
	levelDesc := map[int]string{
		1: "第 1 级（思路方向）：只给思考切入点，绝不透露具体算法名或代码。",
		2: "第 2 级（关键数据结构与算法）：指出核心数据结构/状态转移方向，但不要给出完整代码。",
		3: "第 3 级（伪代码）：给出清晰的分步伪代码与复杂度分析，不要直接贴完整可运行 Go 代码。",
	}[body.Level]
	stmt := statementText(cached, 2500)
	prompt := fmt.Sprintf("题目：%s (%s)\n题面：%s\n当前代码：\n```go\n%s\n```\n请给出%s", prob.TitleCN, slug, stmt, body.Code, levelDesc)
	res, err := (legacyTutor{m, r, "code_hint"}).Stream(r.Context(), ai.Request{
		System:   "你是算法教练，严格控制提示剧透程度。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		legacyFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"level": body.Level, "hint": res.Text})
}

func (m *Module) handleGetOrGenAnswer(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	force := r.URL.Query().Get("regenerate") == "1"
	if !force {
		if existing, err := m.Store.GetPracticeAnswer(slug); err == nil && existing != nil {
			writeJSON(w, http.StatusOK, existing)
			return
		}
	}
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	prob, cached, samples := m.loadProblemContent(r.Context(), slug)
	metaStr := prob.Meta
	tpl := ""
	stmt := ""
	if cached != nil {
		if metaStr == "" {
			metaStr = cached.MetaJSON
		}
		tpl = cached.CodeTemplate
		stmt = statementText(cached, 3000)
	}

	// 本次生成无参数，返回解法、代码、模型与授权或生成错误。
	genOnce := func() (approach, code, model string, err error) {
		p := fmt.Sprintf(`题目：%s (%s)
题面：%s
Go 代码模板（请严格保持函数/结构体签名一致，不要写 package main 或 import）：
%s

请输出中文解析和最优 Go 代码：
1. 先用 Markdown 写思路、时间复杂度、空间复杂度；
2. 然后在一个 `+"```go"+` 代码块中给出完整可运行的函数实现。`, prob.TitleCN, slug, stmt, tpl)
		res, e := (legacyTutor{m, r, "code_answer"}).Stream(r.Context(), ai.Request{
			System:   "你是资深 Go 算法专家，输出简洁准确的解法。",
			Messages: []ai.Message{{Role: "user", Content: p}},
		}, nil)
		if e != nil {
			return "", "", "", e
		}
		return res.Text, extractGoCodeBlock(res.Text), res.Model, nil
	}

	approach, code, model, err := genOnce()
	if err != nil {
		legacyFailure(w, err)
		return
	}

	// 本地验证不附加模型费用，环境不可用时保留未验证状态。
	verified := false
	verifyNote := ""
	meta, metaErr := ParseMetaData(metaStr)
	if metaErr != nil {
		verifyNote = "未验证（缺少题目元数据）"
	} else if ok, reason := SupportsLocalRun(meta); !ok {
		verifyNote = "未验证（" + reason + "）"
	} else if len(samples) == 0 || strings.TrimSpace(code) == "" {
		verifyNote = "未验证（无示例用例）"
	} else {
		local, _ := m.Store.GetPracticeLocalSettings()
		cfg, _ := m.Store.GetPracticeSettings()
		flags, _ := m.Store.GetPracticeProblemFlags(slug)
		opts := RunOptions{
			UnorderedCmp: flags != nil && flags.UnorderedCmp,
			CaseTimeout:  time.Duration(cfg.RunTimeoutSec) * time.Second,
		}
		workDir := filepath.Join(m.DataDir, "practice")
		// 样例失败只展示本地反馈。修正代码需要新的授权，不能悄悄发出第二次付费请求。
		rr, rerr := RunCases(r.Context(), local.GoBinaryPath, workDir, meta, code, samples, opts)
		if rerr != nil {
			verifyNote = "未验证（" + rerr.Error() + "）"
		} else if rr.PassedAll {
			verified = true
			verifyNote = fmt.Sprintf("✓ 已验证（%d/%d 示例通过）", rr.PassedCount, rr.TotalCount)
		} else {
			verifyNote = "⚠ 未验证：" + summarizeRunFailure(rr)
		}
	}

	ans := PracticeAnswer{
		Slug:       slug,
		ApproachMD: approach,
		Code:       code,
		Verified:   verified,
		VerifyNote: verifyNote,
		Model:      model,
		CreatedAt:  time.Now().UTC().Unix(),
	}
	_ = m.Store.SavePracticeAnswer(ans)
	m.emitChanged()
	writeJSON(w, http.StatusOK, ans)
}

func extractGoCodeBlock(md string) string {
	idx := strings.Index(md, "```go")
	if idx < 0 {
		idx = strings.Index(md, "```")
		if idx < 0 {
			return ""
		}
		idx += 3
	} else {
		idx += 5
	}
	rest := md[idx:]
	if nl := strings.Index(rest, "\n"); nl >= 0 {
		rest = rest[nl+1:]
	}
	if end := strings.Index(rest, "```"); end >= 0 {
		return strings.TrimSpace(rest[:end])
	}
	return strings.TrimSpace(rest)
}

func summarizeRunFailure(rr *RunResult) string {
	if !rr.CompileOK {
		return "编译失败: " + strings.TrimSpace(rr.CompileOutput)
	}
	for _, c := range rr.Cases {
		if !c.Passed {
			if c.Error != "" {
				return fmt.Sprintf("%s 运行出错: %s", c.Name, c.Error)
			}
			return fmt.Sprintf("%s 不通过: 期望 %s, 实际 %s", c.Name, c.Expected, c.Actual)
		}
	}
	return "未通过示例"
}

func (m *Module) handleCommunitySolutions(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if raw, at, err := m.Store.GetPracticeSolutionsCache(slug); err == nil && time.Now().Unix()-at < 86400 {
		var items []CommunitySolution
		if json.Unmarshal([]byte(raw), &items) == nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": items, "cached": true})
			return
		}
	}
	items, err := m.LC.FetchCommunitySolutions(r.Context(), slug)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []CommunitySolution{}, "error": err.Error()})
		return
	}
	if b, err := json.Marshal(items); err == nil {
		_ = m.Store.SavePracticeSolutionsCache(slug, string(b))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "cached": false})
}

func (m *Module) handleAskProblem(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	slug := chi.URLParam(r, "slug")
	var body struct {
		Question string `json:"question"`
		Code     string `json:"code"`
		History  []struct {
			Q string `json:"q"`
			A string `json:"a"`
		} `json:"history"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Question) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "问题不能为空"})
		return
	}
	prob, cached, _ := m.loadProblemContent(r.Context(), slug)
	if n := len(body.History); n > 6 {
		body.History = body.History[n-6:]
	}
	var msgs []ai.Message
	for _, h := range body.History {
		if strings.TrimSpace(h.Q) != "" && strings.TrimSpace(h.A) != "" {
			msgs = append(msgs, ai.Message{Role: "user", Content: h.Q}, ai.Message{Role: "assistant", Content: h.A})
		}
	}
	msgs = append(msgs, ai.Message{Role: "user", Content: fmt.Sprintf("我当前的代码：\n```go\n%s\n```\n提问：%s", body.Code, body.Question)})
	res, err := (legacyTutor{m, r, "code_question"}).Stream(r.Context(), ai.Request{
		System: fmt.Sprintf("你是耐心的 Go 算法导师，直接、清晰地回答用户对本题的疑问。\n\n题目：%s (%s)\n题面：%s",
			prob.TitleCN, slug, statementText(cached, 2500)),
		Messages: msgs,
	}, nil)
	if err != nil {
		legacyFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"answer": res.Text})
}

// handleReviewQueue 接收响应写入器与请求，按当前策略返回题目和卡片队列，无返回值。资料不可读时以题目标识展示。
func (m *Module) handleReviewQueue(w http.ResponseWriter, r *http.Request) {
	now := m.now()
	scheds := m.problemSchedules()
	skip := m.skippedSlugs()
	window := m.reviewWindow(now)
	batch, err := m.problemBatch(now, window, scheds, skip)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	cards, backlog, held, candidates := m.cardBatches(now, window)
	relearn, err := m.Store.relearnQueue(candidates)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取重练进度"})
		return
	}
	problems, _ := m.Store.ListPracticeProblems()
	probMap := map[string]PracticeProblem{}
	for _, p := range problems {
		probMap[p.Slug] = p
	}

	type dueProb struct {
		Slug        string        `json:"slug"`
		FrontendID  string        `json:"frontend_id"`
		Title       string        `json:"title"`
		TitleCN     string        `json:"title_cn"`
		Difficulty  string        `json:"difficulty"`
		OverdueDays int           `json:"overdue_days"`
		Schedule    ScheduleState `json:"schedule"`
	}
	var dueProbs []dueProb
	for slug, st := range scheds {
		if !batch.Allowed[slug] {
			continue
		}
		p := probMap[slug]
		if p.Slug == "" {
			p = PracticeProblem{Slug: slug, Title: slug, Difficulty: "Medium"}
		}
		dueProbs = append(dueProbs, dueProb{
			Slug:        p.Slug,
			FrontendID:  p.FrontendID,
			Title:       p.Title,
			TitleCN:     p.TitleCN,
			Difficulty:  p.Difficulty,
			OverdueDays: st.OverdueDays(now),
			Schedule:    st,
		})
	}
	sort.Slice(dueProbs, func(i, j int) bool {
		if dueProbs[i].OverdueDays != dueProbs[j].OverdueDays {
			return dueProbs[i].OverdueDays > dueProbs[j].OverdueDays
		}
		if diff := dueProbs[i].Schedule.RiskPriority() - dueProbs[j].Schedule.RiskPriority(); diff != 0 {
			return diff > 0
		}
		return dueProbs[i].Slug < dueProbs[j].Slug
	})

	// 身份密钥仅在已认证的复习页返回，禁止代理或浏览器缓存带密钥的响应。
	w.Header().Set("Cache-Control", "no-store")
	access, err := m.accessFor(r)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "无法确认当前复习身份"})
		return
	}
	doubts, err := m.Store.openDoubts()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取复习疑问"})
		return
	}
	for i := range cards {
		cards[i].Version = cardBaseline(cards[i].Card)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access": access, "server_time": now.Unix(),
		"problems": dueProbs,
		"cards":    cards,
		"relearn":  relearn,
		"doubts":   doubts,
		"progress": batchProgress{RefreshAfter: reviewRefreshAfter(now, window), Window: window, CardBacklog: backlog, CardHeld: held, ProblemBacklog: batch.Backlog, ProblemHeld: batch.Held},
	})
}

// ---------------------------------------------------------------- Stats

// handleStats 接收统计请求和响应器，无返回值。关闭激励时仍提供原始学习指标，既有读取失败按空数据处理。
func (m *Module) handleStats(w http.ResponseWriter, r *http.Request) {
	cfg, _ := m.Store.GetPracticeSettings()
	now := m.now()
	loc := now.Location()
	problems, _ := m.Store.ListPracticeProblems()
	probMap := map[string]PracticeProblem{}
	for _, p := range problems {
		probMap[p.Slug] = p
	}
	attempts, _ := m.Store.ListPracticeAttempts("")
	reviews, _ := m.Store.ListPracticeCardReviews("")
	decks, _ := m.Store.ListPracticeDecks()
	cards, _ := m.Store.ListPracticeCards("", "")

	solvedSlugs := map[string]bool{}
	diffCounts := map[string]int{"Easy": 0, "Medium": 0, "Hard": 0}
	for _, a := range attempts {
		if a.Grade != "again" && !solvedSlugs[a.Slug] {
			solvedSlugs[a.Slug] = true
			if p, ok := probMap[a.Slug]; ok {
				diffCounts[p.Difficulty]++
			}
		}
	}

	// Deck lapse rates + top 10 most forgotten cards
	cardMap := map[string]PracticeCard{}
	for _, c := range cards {
		cardMap[c.ID] = c
	}
	type deckStat struct {
		DeckID    string  `json:"deck_id"`
		Name      string  `json:"name"`
		CardCount int     `json:"card_count"`
		Reviews   int     `json:"reviews"`
		Lapses    int     `json:"lapses"`
		LapseRate float64 `json:"lapse_rate"`
	}
	dMap := map[string]*deckStat{}
	for _, d := range decks {
		dMap[d.ID] = &deckStat{DeckID: d.ID, Name: d.Name}
	}
	for _, c := range cards {
		if ds, ok := dMap[c.DeckID]; ok && c.Status != "pending" {
			ds.CardCount++
		}
	}
	cardLapses := map[string]int{}
	cardReviews := map[string]int{}
	for _, rv := range reviews {
		cardReviews[rv.CardID]++
		if rv.Grade == "again" {
			cardLapses[rv.CardID]++
		}
		if c, ok := cardMap[rv.CardID]; ok {
			if ds, ok := dMap[c.DeckID]; ok {
				ds.Reviews++
				if rv.Grade == "again" {
					ds.Lapses++
				}
			}
		}
	}
	deckStats := make([]deckStat, 0, len(dMap))
	for _, ds := range dMap {
		if ds.Reviews > 0 {
			ds.LapseRate = math.Round(float64(ds.Lapses)/float64(ds.Reviews)*1000) / 10
		}
		deckStats = append(deckStats, *ds)
	}
	sort.Slice(deckStats, func(i, j int) bool { return deckStats[i].Name < deckStats[j].Name })

	type hardCard struct {
		CardID  string `json:"card_id"`
		Front   string `json:"front"`
		DeckID  string `json:"deck_id"`
		Lapses  int    `json:"lapses"`
		Reviews int    `json:"reviews"`
	}
	var hardCards []hardCard
	for cid, laps := range cardLapses {
		if laps == 0 {
			continue
		}
		c, ok := cardMap[cid]
		if !ok {
			continue
		}
		hardCards = append(hardCards, hardCard{
			CardID:  cid,
			Front:   c.Front,
			DeckID:  c.DeckID,
			Lapses:  laps,
			Reviews: cardReviews[cid],
		})
	}
	sort.Slice(hardCards, func(i, j int) bool {
		if hardCards[i].Lapses != hardCards[j].Lapses {
			return hardCards[i].Lapses > hardCards[j].Lapses
		}
		return hardCards[i].Reviews > hardCards[j].Reviews
	})
	if len(hardCards) > 10 {
		hardCards = hardCards[:10]
	}

	dueProbs, dueCards := m.countDue(now)
	writeJSON(w, http.StatusOK, map[string]any{
		"streak":          m.computeStreak(now),
		"hide_streak":     cfg.HideStreak,
		"total_attempts":  len(attempts),
		"solved_problems": len(solvedSlugs),
		"difficulty":      diffCounts,
		"due_problems":    dueProbs,
		"due_cards":       dueCards,
		"heatmap":         m.activityByDay(loc),
		"tag_mastery":     m.computeTagMastery(m.masteryScope(problems, attempts), attempts, now),
		"deck_stats":      deckStats,
		"hardest_cards":   hardCards,
		"total_cards":     len(cards),
		"total_card_revs": len(reviews),
	})
}

// ---------------------------------------------------------------- Lists Handlers

func (m *Module) handleListLists(w http.ResponseWriter, r *http.Request) {
	lists, _ := m.Store.ListPracticeLists(false)
	scheds := m.problemSchedules()
	problems, _ := m.Store.ListPracticeProblems()
	probMap := map[string]PracticeProblem{}
	for _, p := range problems {
		probMap[p.Slug] = p
	}
	type listEntry struct {
		Slug       string `json:"slug"`
		FrontendID string `json:"frontend_id"`
		Title      string `json:"title"`
		TitleCN    string `json:"title_cn"`
		Difficulty string `json:"difficulty"`
		LastGrade  string `json:"last_grade"`
		Solved     bool   `json:"solved"`
	}
	type listView struct {
		PracticeList
		SolvedCount int         `json:"solved_count"`
		Entries     []listEntry `json:"entries"`
	}
	out := make([]listView, 0, len(lists))
	for _, l := range lists {
		lv := listView{PracticeList: l, Entries: make([]listEntry, 0, len(l.Slugs))}
		for _, slug := range l.Slugs {
			p := probMap[slug]
			if p.Slug == "" {
				p = PracticeProblem{Slug: slug, Title: slug, Difficulty: "Medium"}
			}
			st := scheds[slug]
			solved := st.TotalCount > 0 && st.LastGrade != "again"
			if solved {
				lv.SolvedCount++
			}
			lv.Entries = append(lv.Entries, listEntry{
				Slug:       slug,
				FrontendID: p.FrontendID,
				Title:      p.Title,
				TitleCN:    p.TitleCN,
				Difficulty: p.Difficulty,
				LastGrade:  st.LastGrade,
				Solved:     solved,
			})
		}
		out = append(out, lv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (m *Module) handleCreateList(w http.ResponseWriter, r *http.Request) {
	var body PracticeList
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.Kind = "custom"
	saved, err := m.Store.SavePracticeList(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleUpdateList(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.HasPrefix(id, "lc:") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "内置题单不可修改"})
		return
	}
	var body PracticeList
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.ID = id
	body.Kind = "custom"
	saved, err := m.Store.SavePracticeList(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteList(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.HasPrefix(id, "lc:") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "内置题单不可删除"})
		return
	}
	if err := m.Store.DeletePracticeList(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- Decks & Cards Handlers

// handleListDecks 接收响应流 w 和已鉴权请求 r，返回牌组与卡片计数的 JSON，无函数返回值。
// 牌组及计数只作展示，允许两次查询间有并发更新，无需加锁。实际制卡在事务内再次检查牌组，读取失败不得伪装为空列表。
func (m *Module) handleListDecks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !m.allowCardScope(w, r) {
		return
	}
	decks, err := m.Store.ListPracticeDecks()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法读取牌组"})
		return
	}
	cards, err := m.Store.ListPracticeCards("", "")
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法读取牌组计数"})
		return
	}
	counts := map[string]int{}
	pending := map[string]int{}
	for _, c := range cards {
		if c.Status == "pending" {
			pending[c.DeckID]++
		} else {
			counts[c.DeckID]++
		}
	}
	type deckView struct {
		PracticeDeck
		CardCount    int `json:"card_count"`
		PendingCount int `json:"pending_count"`
	}
	out := make([]deckView, 0, len(decks))
	for _, d := range decks {
		out = append(out, deckView{PracticeDeck: d, CardCount: counts[d.ID], PendingCount: pending[d.ID]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (m *Module) handleCreateDeck(w http.ResponseWriter, r *http.Request) {
	var body PracticeDeck
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	saved, err := m.Store.SavePracticeDeck(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleUpdateDeck(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body PracticeDeck
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.ID = id
	saved, err := m.Store.SavePracticeDeck(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteDeck(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.Store.DeletePracticeDeck(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleListCards(w http.ResponseWriter, r *http.Request) {
	deckID := r.URL.Query().Get("deck_id")
	status := r.URL.Query().Get("status")
	cards, _ := m.Store.ListPracticeCards(deckID, status)
	writeJSON(w, http.StatusOK, map[string]any{"items": cards})
}

func (m *Module) handleCreateCard(w http.ResponseWriter, r *http.Request) {
	var body PracticeCard
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// POST always creates: updates go through PUT /cards/{id}. This route is open to extension
	// tokens (practice:write), which must not be able to overwrite an existing card by its ID.
	body.ID, body.CreatedAt, body.FieldTS = "", 0, nil
	saved, err := m.Store.SavePracticeCard(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

// handleUpdateCard 接收 HTTP 响应和带卡号的更新请求，无返回值。填空核对使用独立请求体，旧接口仍需通过仓储的身份校验。
func (m *Module) handleUpdateCard(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if action := r.URL.Query().Get("cloze"); action != "" {
		m.handleClozeEdit(w, r, id, action)
		return
	}
	existing, err := m.Store.GetPracticeCard(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "卡片不存在"})
		return
	}
	var body PracticeCard
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.ID = id
	if body.CreatedAt == 0 {
		body.CreatedAt = existing.CreatedAt
	}
	if body.SourceKind == "" {
		body.SourceKind = existing.SourceKind
		body.SourceID = existing.SourceID
		body.SourceURL = existing.SourceURL
	}
	saved, err := m.Store.SavePracticeCard(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteCard(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.Store.DeletePracticeCard(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleReviewCard 接收响应和单次评分请求，无返回值。旧客户端省略操作号时仍由服务端生成，重试原操作返回同一评分。
func (m *Module) handleReviewCard(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Relearn   bool   `json:"relearn"`
		Operation string `json:"operation"`
		Version   string `json:"version"`
		Scope     string `json:"scope"`
		At        int64  `json:"at"`
		Cloze     int    `json:"cloze"`
		Grade     string `json:"grade"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.Operation != "" && uuid.Validate(body.Operation) != nil || body.Cloze < 0 || NormalizeGrade(body.Grade) != body.Grade {
		writeJSON(w, 400, map[string]string{"error": "请检查评分、挖空序号及操作号"})
		return
	}
	now := m.now().UTC()
	at := now
	if body.Scope != "" || body.Version != "" || body.At != 0 {
		access, err := m.accessFor(r)
		if err != nil || access == nil || body.Scope != access.Scope {
			writeJSON(w, 403, map[string]string{"error": "复习身份已变化，请在原账户下补交"})
			return
		}
		if body.Operation == "" || body.At <= 0 || body.Version == "" {
			writeJSON(w, 400, map[string]string{"error": "缺少离线评分的操作号、版本或时间"})
			return
		}
		at = time.Unix(body.At, 0).UTC()
	}
	rev, err := m.Store.commitCardReview(PracticeCardReview{
		ID:         body.Operation,
		CardID:     id,
		Cloze:      body.Cloze,
		Grade:      NormalizeGrade(body.Grade),
		ReviewedAt: at,
	}, body.Version, now, body.Relearn)
	if errors.Is(err, errReviewVoided) {
		writeJSON(w, 200, map[string]any{"voided": true, "review": map[string]string{"id": body.Operation}})
		return
	}
	if errors.Is(err, errReuse) || errors.Is(err, errReviewChanged) || errors.Is(err, errReviewClock) {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// 只重放该挖空，避免其他空的独立评分改变本次回执。
	revs, _ := m.Store.ListPracticeCardReviews(id)
	var evs []ReviewEvent
	for _, rv := range revs {
		if rv.Cloze == body.Cloze {
			evs = append(evs, ReviewEvent{ID: rv.ID, At: rv.ReviewedAt, Grade: rv.Grade})
		}
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]any{"review": rev, "schedule": replayUnit(m.reviewPolicy(), evs, m.now())})
}

// handleUndoCardReview 接收响应 w 和请求 r，撤销原操作。已撤销时返回成功，其他缺失返回 404，写入失败返回 500。
func (m *Module) handleUndoCardReview(w http.ResponseWriter, r *http.Request) {
	if scope := r.Header.Get("X-Practice-Scope"); scope != "" {
		access, err := m.accessFor(r)
		if err != nil || access == nil || scope != access.Scope {
			writeJSON(w, 403, map[string]string{"error": "请在原工作区撤销评分"})
			return
		}
	}
	err := m.Store.DeletePracticeCardReview(chi.URLParam(r, "id"))
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "这次评分已不存在"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleBatchCards moves, changes the status of, or deletes several cards.
func (m *Module) handleBatchCards(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs    []string `json:"ids"`
		Action string   `json:"action"` // move | status | delete
		DeckID string   `json:"deck_id"`
		Status string   `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	switch body.Action {
	case "move":
		if _, err := m.Store.GetPracticeDeck(body.DeckID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "卡组不存在"})
			return
		}
	case "status":
		if !slices.Contains([]string{"pending", "active", "suspended", "mastered"}, body.Status) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的卡片状态"})
			return
		}
	case "delete":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知操作"})
		return
	}
	done := 0
	for _, id := range body.IDs {
		c, err := m.Store.GetPracticeCard(id)
		if errors.Is(err, ErrNotFound) {
			continue // deleted meanwhile
		}
		if err == nil {
			switch body.Action {
			case "move":
				c.DeckID = body.DeckID
				_, err = m.Store.SavePracticeCard(*c)
			case "status":
				c.Status = body.Status
				_, err = m.Store.SavePracticeCard(*c)
			case "delete":
				err = m.Store.DeletePracticeCard(id)
			}
		}
		if err != nil {
			m.emitChanged()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("已处理 %d 张后出错：%v", done, err)})
			return
		}
		done++
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]int{"done": done})
}

func (m *Module) handleGenerateCards(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title       string `json:"title"`
		Text        string `json:"text"`
		DeckID      string `json:"deck_id"`
		SourceKind  string `json:"source_kind"`
		SourceID    string `json:"source_id"`
		SourceURL   string `json:"source_url"`
		MaxCards    int    `json:"max_cards"`
		SavePending bool   `json:"save_pending"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "内容不能为空"})
		return
	}
	candidates, err := GenerateCandidateCards(r.Context(), legacyTutor{m, r, "card_generation"}, body.Title, body.Text, body.MaxCards)
	if err != nil {
		legacyFailure(w, err)
		return
	}
	if body.SavePending {
		var saved []PracticeCard
		for _, c := range candidates {
			if sc, err := m.Store.SavePracticeCard(PracticeCard{
				DeckID:     body.DeckID,
				Kind:       c.Kind,
				Front:      c.Front,
				Back:       c.Back,
				Tags:       c.Tags,
				SourceKind: body.SourceKind,
				SourceID:   body.SourceID,
				SourceURL:  body.SourceURL,
				Status:     "pending",
			}); err == nil {
				saved = append(saved, *sc)
			}
		}
		m.emitChanged()
		writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates, "saved": saved})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
}

// handleExportCards 接收旧版文本下载请求和响应流，无返回值。读取失败明确返回错误，兼容入口同样排除面试及已收回卡。
func (m *Module) handleExportCards(w http.ResponseWriter, r *http.Request) {
	deckID := r.URL.Query().Get("deck_id")
	format := r.URL.Query().Get("format")
	w.Header().Set("Cache-Control", "no-store")
	rows, err := m.Store.ListPracticeCards(deckID, "")
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "读取卡片失败"})
		return
	}
	var cards []PracticeCard
	for _, c := range rows {
		if c.SourceKind != "interview" {
			cards = append(cards, c)
		}
	}
	if format == "tsv" {
		w.Header().Set("Content-Type", "text/tab-separated-values; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"cards.tsv\"")
		_, _ = w.Write([]byte(ExportCardsAnkiTSV(cards)))
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"cards.md\"")
	_, _ = w.Write([]byte(ExportCardsMarkdown(cards)))
}

// ---------------------------------------------------------------- Mock Interview Handlers

var designStages = []string{"需求澄清", "容量估算", "API与数据模型", "高层架构", "核心深挖", "总结复盘"}

func (m *Module) handleDesignTopics(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"topics": BuiltinDesignTopics(),
		"stages": designStages,
	})
}

// handleListInterviews 接收响应和请求，按当前用户读取面试列表，无返回值。禁止浏览器缓存个人内容，读取失败时不展示其他面试。
func (m *Module) handleListInterviews(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	items, err := m.Store.ListPracticeInterviews()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "无法读取面试历史"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) handleStartInterview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind  string `json:"kind"`  // algo | design
		Topic string `json:"topic"` // problem slug or design title (optional)
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.Kind != "design" {
		body.Kind = "algo"
	}
	topic := strings.TrimSpace(body.Topic)
	stage := "澄清题意"
	if body.Kind == "design" {
		stage = designStages[0]
		if topic == "" {
			topics := BuiltinDesignTopics()
			topic = topics[deterministicIndex(time.Now().String(), len(topics))].Title
		}
	} else if topic == "" {
		// Pick a medium problem from today/weak tags
		plan := m.buildTodayPlan(m.now())
		if len(plan.Items) > 0 {
			topic = plan.Items[0].Slug
		} else {
			topic = "lru-cache"
		}
	}

	iv, err := m.Store.SavePracticeInterview(PracticeInterview{
		ID:        uuid.NewString(),
		Kind:      body.Kind,
		Topic:     topic,
		Status:    "active",
		Stage:     stage,
		StartedAt: m.now().UTC(),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	// Opening interviewer prompt
	opening := ""
	if body.Kind == "algo" {
		prob, _, _ := m.loadProblemContent(r.Context(), topic)
		name := prob.TitleCN
		if name == "" {
			name = topic
		}
		opening = fmt.Sprintf("你好！今天我们进行一场 45 分钟的算法模拟面试。题目是 **%s** (`%s`)。\n\n在开始写代码前，请先复述你对题意的理解，提出需要澄清的边界假设，并说说你的初步思路。", name, topic)
	} else {
		opening = fmt.Sprintf("你好！今天我们进行一场系统设计模拟面试，题目是：**%s**。\n\n我们按 6 个阶段推进：%s。\n\n现在进入第 1 阶段【%s】：请先明确核心功能需求、非功能需求（吞吐/延迟/一致性）以及你打算聚焦的范围。", topic, strings.Join(designStages, " → "), stage)
	}
	_, _ = m.Store.AddInterviewMessage(InterviewMessage{
		InterviewID: iv.ID,
		Role:        "assistant",
		Content:     opening,
	})
	full, _ := m.Store.GetPracticeInterview(iv.ID)
	m.emitChanged()
	writeJSON(w, http.StatusOK, full)
}

// handleGetInterview 接收响应和请求，按面试号读取问答与个人复盘，无返回值。禁止浏览器缓存个人内容，读取失败时不展示其他面试。
func (m *Module) handleGetInterview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	iv, err := m.Store.GetPracticeInterview(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "面试记录不存在"})
		return
	}
	writeJSON(w, http.StatusOK, iv)
}

// handleInterviewMessage 接收响应和回答请求，无返回值。仅对传统面试推进追问，读取失败或岗位复盘只读时拒绝。
func (m *Module) handleInterviewMessage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	iv, err := m.Store.GetPracticeInterview(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "面试记录不存在"})
		return
	}
	// 自练复盘的确认范围只包含面试历史。不能经原有会话端口继续推送模型、改写评价或外发笔记。
	if iv.Kind == "job" || iv.Kind == "architecture" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "自练复盘仅供本人回看"})
		return
	}
	var body struct {
		Content string `json:"content"`
		Code    string `json:"code"`
		Stage   string `json:"stage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Content) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "消息不能为空"})
		return
	}
	stageChanged := body.Stage != "" && body.Stage != iv.Stage
	if stageChanged {
		iv.Stage = body.Stage
	}
	userText := strings.TrimSpace(body.Content)
	if strings.TrimSpace(body.Code) != "" {
		userText += "\n\n```go\n" + body.Code + "\n```"
	}
	sentAt := time.Now().UTC()

	reply := "（未配置 AI 服务，已记录你的回答）"
	if m.aiReady() {
		aiMsgs := make([]ai.Message, 0, len(iv.Messages)+1)
		for _, mm := range iv.Messages {
			if mm.Role == "user" || mm.Role == "assistant" {
				aiMsgs = append(aiMsgs, ai.Message{Role: mm.Role, Content: mm.Content})
			}
		}
		aiMsgs = append(aiMsgs, ai.Message{Role: "user", Content: userText})
		sysPrompt := fmt.Sprintf("你是严谨友好的 Go 资深算法面试官。当前题目：%s。请结合候选人的回答和代码进行专业追问（复杂度、边界条件、并发/内存优化或变体），不要直接给出完整答案。", iv.Topic)
		if iv.Kind == "design" {
			sysPrompt = fmt.Sprintf("你是资深架构师系统设计面试官。题目：%s。当前阶段：%s（全部阶段：%s）。请根据候选人回答追问关键权衡（瓶颈、数据一致性、容错、扩展性），并在合适时引导进入下一阶段；鼓励候选人用 Mermaid 画架构图。", iv.Topic, iv.Stage, strings.Join(designStages, "→"))
		}
		res, err := (legacyTutor{m, r, "interview_turn"}).Stream(r.Context(), ai.Request{System: sysPrompt, Messages: aiMsgs}, nil)
		if err != nil {
			// Nothing is stored, so the candidate can simply send the same answer again.
			legacyFailure(w, err)
			return
		}
		reply = res.Text
	}
	// 预览不能推进面试阶段，只有确认后或纯手动记录时才提交更改。
	if stageChanged {
		if _, err := m.Store.SavePracticeInterview(*iv); err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法保存面试阶段"})
			return
		}
	}
	userMsg, err := m.Store.AddInterviewMessage(InterviewMessage{InterviewID: iv.ID, Role: "user", Content: userText, CreatedAt: sentAt})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	aiMsg, err := m.Store.AddInterviewMessage(InterviewMessage{InterviewID: iv.ID, Role: "assistant", Content: reply})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]any{"user_message": userMsg, "assistant_message": aiMsg})
}

// handleFinishInterview 接收响应和结束请求，无返回值。仅传统面试允许发起模型评估，失败后保留原会话。
func (m *Module) handleFinishInterview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	iv, err := m.Store.GetPracticeInterview(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "面试记录不存在"})
		return
	}
	// 自练复盘的确认范围只包含面试历史。不能经原有会话端口继续推送模型、改写评价或外发笔记。
	if iv.Kind == "job" || iv.Kind == "architecture" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "自练复盘仅供本人回看"})
		return
	}
	now := m.now().UTC()
	iv.Status = "finished"
	iv.FinishedAt = &now

	// Generate evaluation report + weak tags + pending flashcards
	var createdCards []PracticeCard
	if m.aiReady() && len(iv.Messages) > 0 {
		var transcript strings.Builder
		for _, mm := range iv.Messages {
			transcript.WriteString(mm.Role + ": " + mm.Content + "\n\n")
		}
		dims := "沟通、思路、编码、测试、复杂度分析"
		if iv.Kind == "design" {
			dims = "需求澄清、容量估算、数据模型、架构权衡、高可用与深挖"
		}
		tagRule := ""
		catalogTags := m.catalogTags()
		if iv.Kind == "algo" {
			names := make([]string, 0, len(catalogTags))
			for t := range catalogTags {
				names = append(names, t)
			}
			sort.Strings(names)
			tagRule = "weak_tags 只能从以下标签中选：" + strings.Join(names, "、") + "\n"
		}
		prompt := fmt.Sprintf(`请根据以下模拟面试对话生成一份复盘报告。
类型：%s，题目：%s
评分维度（1-5分）：%s

请严格返回 JSON 对象：
{
  "scores": {"维度1": 4, ...},
  "weak_tags": ["薄弱知识点/算法标签"],
  "report_md": "详细的中文复盘报告（包含表现亮点、遗漏点、改进建议、参考架构或解法要点）",
  "cards": [{"kind":"qa","front":"针对本次遗漏点的复习问题","back":"答案要点","tags":["面试复盘"]}]
}

%s对话记录：
%s`, iv.Kind, iv.Topic, dims, tagRule, transcript.String())
		res, err := (legacyTutor{m, r, "interview_report"}).Stream(r.Context(), ai.Request{
			System:   "你是面试评估专家，严格输出合法 JSON。",
			Messages: []ai.Message{{Role: "user", Content: prompt}},
		}, nil)
		if err != nil {
			legacyFailure(w, err)
			return
		}
		s := strings.TrimSpace(res.Text)
		if i := strings.Index(s, "{"); i >= 0 {
			if j := strings.LastIndex(s, "}"); j > i {
				s = s[i : j+1]
			}
		}
		var parsed struct {
			Scores   map[string]float64 `json:"scores"` // models do answer 3.5
			WeakTags []string           `json:"weak_tags"`
			ReportMD string             `json:"report_md"`
			Cards    []ParsedCard       `json:"cards"`
		}
		if json.Unmarshal([]byte(s), &parsed) == nil {
			if b, err := json.Marshal(parsed.Scores); err == nil {
				iv.ScoresJSON = string(b)
			}
			iv.WeakTags = parsed.WeakTags
			if iv.Kind == "algo" { // these steer the daily picks, so they must be real catalog tags
				iv.WeakTags = nil
				for _, t := range parsed.WeakTags {
					if t = strings.TrimSpace(t); catalogTags[t] {
						iv.WeakTags = append(iv.WeakTags, t)
					}
				}
			}
			iv.Report = parsed.ReportMD
			// Save missed points as pending candidate cards
			for _, c := range parsed.Cards {
				if sc, err := m.Store.SavePracticeCard(PracticeCard{
					DeckID:     DefaultPracticeDeckID,
					Kind:       c.Kind,
					Front:      c.Front,
					Back:       c.Back,
					Tags:       c.Tags,
					SourceKind: "interview",
					SourceID:   iv.ID,
					Status:     "pending",
				}); err == nil {
					createdCards = append(createdCards, *sc)
				}
			}
		} else {
			iv.Report = res.Text
		}
	}
	if iv.Report == "" {
		iv.Report = fmt.Sprintf("## 模拟面试结束\n\n题目：%s（共 %d 条对话）", iv.Topic, len(iv.Messages))
	}
	saved, _ := m.Store.SavePracticeInterview(*iv)
	saved.Messages = iv.Messages
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]any{"interview": saved, "pending_cards": createdCards})
}

func (m *Module) catalogTags() map[string]bool {
	problems, _ := m.Store.ListPracticeProblems()
	out := map[string]bool{}
	for _, p := range problems {
		for _, t := range p.Tags {
			out[t] = true
		}
	}
	return out
}

// handleSaveInterviewNote 接收响应与保存请求，无返回值。用户手动操作的旧面试才允许转存，岗位复盘禁止经原端口披露。
func (m *Module) handleSaveInterviewNote(w http.ResponseWriter, r *http.Request) {
	if m.Broker == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "笔记模块未启用"})
		return
	}
	iv, err := m.Store.GetPracticeInterview(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "面试记录不存在"})
		return
	}
	// 自练复盘的确认范围只包含面试历史。不能经原有会话端口继续推送模型、改写评价或外发笔记。
	if iv.Kind == "job" || iv.Kind == "architecture" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "自练复盘仅供本人回看"})
		return
	}
	var sb strings.Builder
	kindLabel := "算法面"
	if iv.Kind == "design" {
		kindLabel = "系统设计面"
	}
	sb.WriteString(fmt.Sprintf("# 模拟面试（%s）· %s\n\n", kindLabel, iv.Topic))
	if iv.Report != "" {
		sb.WriteString("## 复盘报告\n\n" + iv.Report + "\n\n")
	}
	sb.WriteString("## 对话记录\n\n")
	for _, mm := range iv.Messages {
		role := "面试官"
		if mm.Role == "user" {
			role = "我"
		}
		sb.WriteString(fmt.Sprintf("### %s\n\n%s\n\n", role, mm.Content))
	}
	note, err := m.createNote(r.Context(), "面试 · "+iv.Topic, sb.String())
	if err != nil {
		status := http.StatusInternalServerError
		if capabilityUnavailable(err) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"note_id": note.ID})
}

func (m *Module) handleDeleteInterview(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeletePracticeInterview(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// PlannerSummary 接收当前时刻，返回对今日规划公开的待办，最多五题。休假或队列不可读时不额外派题。
func (m *Module) PlannerSummary(now time.Time) PlannerSummary {
	now, _ = m.Store.reviewTime(now)
	window := m.reviewWindow(now)
	if window.Paused {
		return PlannerSummary{}
	}
	out := PlannerSummary{CardsDue: len(m.dailyCardQueue(now))}
	seen := map[string]bool{}
	// add 接收一道题，按稳定键去重并追加到摘要，无返回值或外部错误。
	add := func(p PracticeProblem) {
		if seen[p.Slug] || len(out.Problems) >= 5 {
			return
		}
		seen[p.Slug] = true
		title := p.TitleCN
		if title == "" {
			title = p.Title
		}
		out.Problems = append(out.Problems, PlannerProblemRef{Slug: p.Slug, Title: title, Difficulty: p.Difficulty})
	}
	for _, it := range m.buildTodayPlan(now).Items {
		if !it.DoneToday {
			add(PracticeProblem{Slug: it.Slug, Title: it.Title, TitleCN: it.TitleCN, Difficulty: it.Difficulty})
		}
	}
	scheds, skip := m.problemSchedules(), m.skippedSlugs()
	batch, err := m.problemBatch(now, window, scheds, skip)
	if err != nil {
		return out
	}
	problems, _ := m.Store.ListPracticeProblems()
	for _, p := range problems {
		if batch.Allowed[p.Slug] {
			add(p)
		}
	}
	return out
}
