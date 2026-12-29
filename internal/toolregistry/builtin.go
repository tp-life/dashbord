// 宿主按照已登记的公开能力装配工具；外部项目调用受最终调用者的权限限制。
package toolregistry

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/workbench/broker"

	"dashbord/internal/refs"
	"dashbord/internal/search"
	"dashbord/internal/store"
	notescontract "dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
	schedulecontract "dashbord/modules/schedule/contract"
)

// RegisterFlagshipTools 接收工具注册表、宿主存储与能力总线，登记对外开放的操作，无返回值。
// 调用失败通过工具响应传播。公开工具只获得当前操作所需的权限，不能继承宿主内部身份。
func RegisterFlagshipTools(r *Registry, st *store.Store, b *broker.Broker) {
	if r == nil || b == nil {
		return
	}

	// brokerInvoke 按 capID（string）生成调用函数，无异常。返回的函数接收上下文、工具身份和原始参数，
	// 返回能力结果或授权、执行错误。保留旧工具的调用身份，项目和聚合工具仅携带单项授权。
	brokerInvoke := func(capID string) func(context.Context, CallContext, json.RawMessage) (any, error) {
		return func(ctx context.Context, call CallContext, raw json.RawMessage) (any, error) {
			if capID == search.SearchV1.ID || capID == refs.BacklinksV1.ID {
				return r.aggregate(ctx, b, call, capID, raw)
			}
			if strings.HasPrefix(capID, "projects.") {
				return b.Call(ctx, publicCaller(capID), capID, raw)
			}
			caller := broker.Caller{ID: "toolregistry", Kind: "system", Internal: true}
			return b.Call(ctx, caller, capID, raw)
		}
	}

	// --- A. Global F2 foundations ---
	_ = r.Register(ToolSpec{
		Name:         "workbench_search",
		CapabilityID: search.SearchV1.ID,
		Module:       "workbench",
		Title:        "全域跨模块聚合检索",
		Description:  "Search across all enabled Dashbord modules (notes, projects, schedule, books, collect, rss, codelab, practice, github, market, warnings, etc.). Supports @module prefixes (e.g. @note, @proj, @book, @gh, @warn) and #tag filters. Never searches locked or AI-excluded note bodies.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[search.CapabilityReq](),
		Invoke:       brokerInvoke(search.SearchV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "workbench_related",
		CapabilityID: refs.BacklinksV1.ID,
		Module:       "workbench",
		Title:        "查询跨模块双向关联实体",
		Description:  "Return bidirectional cross-module references (inbound backlinks and outbound links) for any entity identified by (module, type, id).",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[refs.CapabilityReq](),
		Invoke:       brokerInvoke(refs.BacklinksV1.ID),
	})

	// --- B. Notes (notes_read is a controlled host bridge keeping notes.get_markdown.v1 compiled_only) ---
	_ = r.Register(ToolSpec{
		Name:         "notes_search",
		CapabilityID: notescontract.SearchV1.ID,
		Module:       "notes",
		Title:        "按标题或标签检索笔记目录",
		Description:  "Search active notes metadata by title, parent_id or tag. Excludes locked and AI-excluded notes (including inherited exclusion) so hidden metadata never leaks to AI/MCP.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[notescontract.SearchReq](),
		Invoke: func(ctx context.Context, _ CallContext, raw json.RawMessage) (any, error) {
			var req notescontract.SearchReq
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			res, err := notescontract.SearchV1.Invoke(ctx, b, "toolregistry", req)
			if err != nil {
				return nil, err
			}
			// 过滤所有加锁与 AI 排除（含祖先继承）的笔记，避免向 AI/MCP 泄露隐藏标题或标签。
			hidden := map[string]bool{}
			if list, lErr := notescontract.ListV1.Invoke(ctx, b, "toolregistry", notescontract.ListReq{}); lErr == nil {
				for _, it := range list.Notes {
					if it.Locked || it.AIExclude {
						hidden[it.ID] = true
					}
				}
			}
			filtered := make([]notescontract.SearchItem, 0, len(res.Notes))
			for _, it := range res.Notes {
				if it.Locked || hidden[it.ID] {
					continue
				}
				filtered = append(filtered, it)
			}
			return notescontract.SearchRes{Notes: filtered}, nil
		},
	})

	_ = r.Register(ToolSpec{
		Name:         "notes_read",
		CapabilityID: notescontract.GetMarkdownV1.ID,
		Module:       "notes",
		Title:        "读取单篇未加锁笔记正文",
		Description:  "Read the Markdown content of a single unlocked, non-AI-excluded note by ID. Refuses locked (ERR_NOTE_LOCKED) and AI-excluded (ERR_NOTE_AI_EXCLUDED) notes.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[notescontract.GetMarkdownReq](),
		Invoke: func(ctx context.Context, _ CallContext, raw json.RawMessage) (any, error) {
			var req notescontract.GetMarkdownReq
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			res, err := notescontract.GetMarkdownV1.Invoke(ctx, b, "toolregistry", req)
			if err != nil {
				return nil, err
			}
			if res.Locked {
				return nil, &CodedError{Code: ErrCodeNoteLocked, Message: "note is encrypted/locked and cannot be read via AI/MCP"}
			}
			if res.AIExclude {
				return nil, &CodedError{Code: ErrCodeNoteAIExcluded, Message: "note is marked ai_exclude and cannot be read via AI/MCP"}
			}
			return res, nil
		},
	})

	_ = r.Register(ToolSpec{
		Name:         "notes_create",
		CapabilityID: notescontract.CreateV1.ID,
		Module:       "notes",
		Title:        "新建笔记",
		Description:  "Create a new Markdown note (refuses locked parent folders).",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[notescontract.CreateReq](),
		Invoke:       brokerInvoke(notescontract.CreateV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "notes_append",
		CapabilityID: notescontract.AppendV1.ID,
		Module:       "notes",
		Title:        "向既有未加锁笔记追加内容",
		Description:  "Append Markdown to the end of an existing unlocked note without returning its prior content.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[notescontract.AppendReq](),
		Invoke:       brokerInvoke(notescontract.AppendV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "notes_append_daily",
		CapabilityID: notescontract.AppendDailyV1.ID,
		Module:       "notes",
		Title:        "向每日笔记追加闪记或摘录",
		Description:  "Append a timestamped flash note or excerpt to today's (or a specified date's) daily note.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[notescontract.DailyAppendReq](),
		Invoke:       brokerInvoke(notescontract.AppendDailyV1.ID),
	})

	// --- C. Schedule & Todos ---
	type upcomingReq struct {
		Days int `json:"days,omitempty" jsonschema:"description=Number of days ahead (1-30, default 7)"`
	}
	type listTodosReq struct {
		View      string `json:"view,omitempty" jsonschema:"description=Smart view: inbox, today, upcoming, overdue, all"`
		ProjectID string `json:"project_id,omitempty"`
		Tag       string `json:"tag,omitempty"`
		Query     string `json:"query,omitempty"`
	}
	type createEventReq struct {
		Title         string `json:"title" jsonschema:"required"`
		StartAt       string `json:"start_at" jsonschema:"required,description=RFC3339 timestamp"`
		EndAt         string `json:"end_at,omitempty"`
		AllDay        bool   `json:"all_day,omitempty"`
		Location      string `json:"location,omitempty"`
		Description   string `json:"description,omitempty"`
		ProjectID     string `json:"project_id,omitempty"`
		NoteID        string `json:"note_id,omitempty"`
		RemindMinutes int    `json:"remind_minutes,omitempty"`
	}
	type toggleTodoReq struct {
		ID   string `json:"id" jsonschema:"required"`
		Done *bool  `json:"done,omitempty"`
	}

	_ = r.Register(ToolSpec{
		Name:         "schedule_upcoming",
		CapabilityID: "schedule.upcoming.v1",
		Module:       "schedule",
		Title:        "获取近期日程摘要",
		Description:  "Get upcoming calendar events for the next 1-30 days (default 7).",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[upcomingReq](),
		Invoke:       brokerInvoke("schedule.upcoming.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "schedule_occurrences",
		CapabilityID: schedulecontract.OccurrencesV1.ID,
		Module:       "schedule",
		Title:        "查询时间区间日程展开项",
		Description:  "List expanded calendar occurrences and todos within a [from, to] RFC3339 range.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[schedulecontract.OccurrencesReq](),
		Invoke:       brokerInvoke(schedulecontract.OccurrencesV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "schedule_list_todos",
		CapabilityID: "schedule.list_todos.v1",
		Module:       "schedule",
		Title:        "查询 GTD 待办列表",
		Description:  "List GTD todos filtered by smart view (inbox/today/upcoming/overdue/all), project_id, tag or query.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[listTodosReq](),
		Invoke:       brokerInvoke("schedule.list_todos.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "schedule_create_event",
		CapabilityID: "schedule.create_event.v1",
		Module:       "schedule",
		Title:        "创建日程事件",
		Description:  "Create a calendar event.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[createEventReq](),
		Invoke:       brokerInvoke("schedule.create_event.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "schedule_create_todo",
		CapabilityID: schedulecontract.CreateTodoV1.ID,
		Module:       "schedule",
		Title:        "创建 GTD 待办事项",
		Description:  "Create a new GTD todo item with optional due date, priority, tags and project_id.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[schedulecontract.CreateTodoReq](),
		Invoke:       brokerInvoke(schedulecontract.CreateTodoV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "schedule_toggle_todo",
		CapabilityID: "schedule.toggle_todo.v1",
		Module:       "schedule",
		Title:        "切换待办完成状态",
		Description:  "Toggle or set completion state of a GTD todo item.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		InputSchema:  SchemaFor[toggleTodoReq](),
		Invoke:       brokerInvoke("schedule.toggle_todo.v1"),
	})

	// --- D. Projects ---
	type projListReq struct {
		IncludeArchived bool   `json:"include_archived,omitempty"`
		Query           string `json:"query,omitempty"`
	}
	type projIDReq struct {
		ID string `json:"id" jsonschema:"required"`
	}
	type projListTasksReq struct {
		ProjectID string `json:"project_id,omitempty"`
		Status    string `json:"status,omitempty"`
		Limit     int    `json:"limit,omitempty"`
	}
	type projCreateTaskReq struct {
		ProjectID   string `json:"project_id" jsonschema:"required"`
		Title       string `json:"title" jsonschema:"required"`
		Description string `json:"description,omitempty"`
		Status      string `json:"status,omitempty"`
		Priority    string `json:"priority,omitempty"`
		DueAt       string `json:"due_at,omitempty"`
	}
	type projUpdateTaskReq struct {
		ID          string `json:"id" jsonschema:"required"`
		Title       string `json:"title,omitempty"`
		Description string `json:"description,omitempty"`
		Status      string `json:"status,omitempty"`
		Priority    string `json:"priority,omitempty"`
	}

	_ = r.Register(ToolSpec{
		Name:         "projects_list",
		CapabilityID: "projects.list.v1",
		Module:       "projects",
		Title:        "列出项目列表",
		Description:  "List workspace projects with status and descriptions.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[projListReq](),
		Invoke:       brokerInvoke("projects.list.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "projects_get",
		CapabilityID: "projects.get.v1",
		Module:       "projects",
		Title:        "读取项目详情",
		Description:  "Get project overview, milestones and task counts by ID.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[projIDReq](),
		Invoke:       brokerInvoke("projects.get.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "projects_list_tasks",
		CapabilityID: "projects.list_tasks.v1",
		Module:       "projects",
		Title:        "查询项目看板任务",
		Description:  "List tasks across a project or all projects.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[projListTasksReq](),
		Invoke:       brokerInvoke("projects.list_tasks.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "projects_create_task",
		CapabilityID: "projects.create_task.v1",
		Module:       "projects",
		Title:        "新建项目任务",
		Description:  "Create a new task in a project board.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[projCreateTaskReq](),
		Invoke:       brokerInvoke("projects.create_task.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "projects_update_task",
		CapabilityID: "projects.update_task.v1",
		Module:       "projects",
		Title:        "更新项目任务",
		Description:  "Update title, description, status or priority of a project task.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		InputSchema:  SchemaFor[projUpdateTaskReq](),
		Invoke:       brokerInvoke("projects.update_task.v1"),
	})

	// --- E. Knowledge & Dev Read/Write Tools ---
	type collectSearchReq struct {
		Query string `json:"query,omitempty" jsonschema:"description=Supports tag:, kind:, site:, source: filters"`
		Limit int    `json:"limit,omitempty"`
	}
	type collectSaveReq struct {
		Kind    string   `json:"kind,omitempty" jsonschema:"description=link or text"`
		Title   string   `json:"title,omitempty"`
		URL     string   `json:"url,omitempty"`
		Content string   `json:"content,omitempty"`
		Note    string   `json:"note,omitempty"`
		Tags    []string `json:"tags,omitempty"`
	}
	type booksListReq struct {
		Status string `json:"status,omitempty"`
		Query  string `json:"query,omitempty"`
		Tag    string `json:"tag,omitempty"`
	}
	type booksExportReq struct {
		BookID string `json:"book_id" jsonschema:"required"`
		Color  string `json:"color,omitempty"`
	}
	type booksHighlightsReq struct {
		Query string `json:"query,omitempty"`
		Color string `json:"color,omitempty"`
		Limit int    `json:"limit,omitempty"`
	}
	type practiceCreateCardReq struct {
		DeckID     string   `json:"deck_id,omitempty"`
		Front      string   `json:"front" jsonschema:"required"`
		Back       string   `json:"back" jsonschema:"required"`
		Tags       []string `json:"tags,omitempty"`
		SourceKind string   `json:"source_kind,omitempty"`
		SourceID   string   `json:"source_id,omitempty"`
		SourceURL  string   `json:"source_url,omitempty"`
	}
	type githubStarsReq struct {
		Query    string `json:"query,omitempty"`
		Language string `json:"language,omitempty"`
		Tag      string `json:"tag,omitempty"`
		Limit    int    `json:"limit,omitempty"`
	}
	type emptyReq struct{}

	_ = r.Register(ToolSpec{
		Name:         "rss_list_articles",
		CapabilityID: rsscontract.ListArticlesV1.ID,
		Module:       "rss",
		Title:        "查询订阅文章列表",
		Description:  "List RSS/reading articles by view (unread/starred/later/all), feed or search query.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[rsscontract.ListArticlesReq](),
		Invoke:       brokerInvoke(rsscontract.ListArticlesV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "rss_article_markdown",
		CapabilityID: rsscontract.ArticleMarkdownV1.ID,
		Module:       "rss",
		Title:        "导出阅读文章 Markdown",
		Description:  "Export an RSS article or video AI summary as Markdown by article_id.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[rsscontract.ArticleMarkdownReq](),
		Invoke:       brokerInvoke(rsscontract.ArticleMarkdownV1.ID),
	})

	_ = r.Register(ToolSpec{
		Name:         "books_list",
		CapabilityID: "books.list.v1",
		Module:       "books",
		Title:        "查询书架书籍",
		Description:  "List books on the shelf with reading status and duration (local paths omitted).",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[booksListReq](),
		Invoke:       brokerInvoke("books.list.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "books_highlights",
		CapabilityID: "books.highlights.v1",
		Module:       "books",
		Title:        "检索书架划线批注",
		Description:  "Search highlights and notes across all books.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[booksHighlightsReq](),
		Invoke:       brokerInvoke("books.highlights.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "books_export_annotations",
		CapabilityID: "books.export_annotations.v1",
		Module:       "books",
		Title:        "导出书籍划线 Markdown",
		Description:  "Export chapter-grouped highlights and annotations for a book_id as Markdown.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[booksExportReq](),
		Invoke:       brokerInvoke("books.export_annotations.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "collect_search",
		CapabilityID: "collect.search.v1",
		Module:       "collect",
		Title:        "检索收藏夹条目",
		Description:  "Search saved links, excerpts and notes in Collect.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[collectSearchReq](),
		Invoke:       brokerInvoke("collect.search.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "collect_quick_save",
		CapabilityID: "collect.quick_save.v1",
		Module:       "collect",
		Title:        "快速写入收藏",
		Description:  "Save a link or text excerpt into Collect.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[collectSaveReq](),
		Invoke:       brokerInvoke("collect.quick_save.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "practice_due_summary",
		CapabilityID: "practice.due_summary.v1",
		Module:       "practice",
		Title:        "查询待复习题目与闪卡统计",
		Description:  "Get summary counts of due SM-2 flashcards and practice problems.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[emptyReq](),
		Invoke:       brokerInvoke("practice.due_summary.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "practice_create_card",
		CapabilityID: "practice.create_card.v1",
		Module:       "practice",
		Title:        "创建 SM-2 记忆卡片",
		Description:  "Create a spaced-repetition flashcard with optional source link.",
		Risk:         RiskWrite,
		MCPExposed:   true,
		AutoAction:   true,
		InputSchema:  SchemaFor[practiceCreateCardReq](),
		Invoke:       brokerInvoke("practice.create_card.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "codelab_repos",
		CapabilityID: "codelab.repos.v1",
		Module:       "codelab",
		Title:        "查询源码导读仓库与路线进度",
		Description:  "List repositories in Codelab with guided-reading route progress (local paths omitted).",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[emptyReq](),
		Invoke:       brokerInvoke("codelab.repos.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "github_inbox_summary",
		CapabilityID: "github.inbox_summary.v1",
		Module:       "github",
		Title:        "读取 GitHub 动态收件箱快照",
		Description:  "Get cached GitHub notifications, review-requested PRs and release updates.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[emptyReq](),
		Invoke:       brokerInvoke("github.inbox_summary.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "github_stars_search",
		CapabilityID: "github.stars_search.v1",
		Module:       "github",
		Title:        "检索 GitHub Star 仓库与备注",
		Description:  "Search cached GitHub starred repositories with personal tags and notes.",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[githubStarsReq](),
		Invoke:       brokerInvoke("github.stars_search.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:             "market_watchlist",
		RequiresProvider: true,
		CapabilityID:     "market-v2.watchlist.v1",
		Module:           "market",
		Title:            "读取自选行情列表",
		Description:      "Get watched market symbols and groups.",
		Risk:             RiskRead,
		MCPExposed:       true,
		CopilotRead:      true,
		InputSchema:      SchemaFor[emptyReq](),
		Invoke:           brokerInvoke("market-v2.watchlist.v1"),
	})

	_ = r.Register(ToolSpec{
		Name:         "devtools_collections",
		CapabilityID: "devtools.collections.v1",
		Module:       "devtools",
		Title:        "查询脱敏接口调试集合",
		Description:  "List sanitized HTTP/SSE/WS debug collections and request metadata (secrets stripped).",
		Risk:         RiskRead,
		MCPExposed:   true,
		CopilotRead:  true,
		InputSchema:  SchemaFor[emptyReq](),
		Invoke:       brokerInvoke("devtools.collections.v1"),
	})

	_ = st
	_ = strings.TrimSpace
}
