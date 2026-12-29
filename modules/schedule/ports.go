package schedule

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

// 本文件定义 schedule 模块对外消费其他模块能力与事件时的本地端口消息类型（B1 整改）。
// 日程模块仅依赖版本化能力/事件 ID 与自有结构体，禁止直接导入其他业务模块的 contract 包。

const (
	eventProjectsDeleted      = "projects.deleted"
	eventNotesDigestsChanged  = "notes.digests_changed"
	capNotesListDigestsV1     = "notes.list_digests.v1"
	capNotesUpsertDigestV1    = "notes.upsert_digest.v1"
	capNotesDeleteDigestsV1   = "notes.delete_digests.v1"
	capWeeklyLatest           = "weekly.latest.v1"
	capWorkspaceWeeklyLatest  = "workspace.weekly_latest.v1"
	capPracticeDueSummaryV1   = "practice.due_summary.v1"
	capPracticeResolveProbsV1 = "practice.resolve_problems.v1"
)

type notesDigestsChangedEvent struct {
	NoteIDs  []string `json:"note_ids,omitempty"`
	FromSync bool     `json:"from_sync,omitempty"`
}

type notesDigestsListReq struct {
	Limit         int  `json:"limit,omitempty"`
	IncludeLocked bool `json:"include_locked,omitempty"`
}

type notesDigestsListRes struct {
	Digests []NoteDigest `json:"digests"`
}

type notesDigestUpsertReq struct {
	Digest NoteDigest `json:"digest"`
}

type notesDigestUpsertRes struct {
	OK bool `json:"ok"`
}

type notesDigestsDeleteReq struct {
	NoteIDs []string `json:"note_ids"`
}

type notesDigestsDeleteRes struct {
	Deleted int `json:"deleted"`
}

type projectDeletedEvent struct {
	ProjectID string `json:"project_id"`
	FromSync  bool   `json:"from_sync,omitempty"`
}

type practiceDueSummaryReq struct {
	At time.Time `json:"at"`
}

type practiceProblemRef struct {
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty,omitempty"`
}

type practiceDueSummaryRes struct {
	CardsDue int                  `json:"cards_due"`
	Problems []practiceProblemRef `json:"problems"`
}

type practiceProblemLookupItem struct {
	Text   string `json:"text"`
	Strict bool   `json:"strict,omitempty"`
}

type practiceProblemMatch struct {
	Slug       string `json:"slug"`
	FrontendID string `json:"frontend_id,omitempty"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty,omitempty"`
	DoneToday  bool   `json:"done_today,omitempty"`
}

type practiceResolveProblemsReq struct {
	At    time.Time                   `json:"at"`
	Slugs []string                    `json:"slugs,omitempty"`
	Items []practiceProblemLookupItem `json:"items,omitempty"`
}

type practiceResolveProblemsRes struct {
	BySlug  map[string]practiceProblemMatch `json:"by_slug,omitempty"`
	Matched [][]practiceProblemMatch        `json:"matched,omitempty"`
}

var (
	capPracticeDueSummary      = broker.Cap[practiceDueSummaryReq, practiceDueSummaryRes](capPracticeDueSummaryV1)
	capPracticeResolveProblems = broker.Cap[practiceResolveProblemsReq, practiceResolveProblemsRes](capPracticeResolveProbsV1)
)
