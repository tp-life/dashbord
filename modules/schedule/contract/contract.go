// Package contract is the schedule (日程) module's public protocol: capability IDs with their
// request and response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

// ModuleID is the schedule module's ID.
const ModuleID = "schedule"

// Capabilities provided by schedule.
var (
	// CreateTodoV1 creates a GTD todo (default: all-day, no reminder, no repeat).
	CreateTodoV1 = broker.Cap[CreateTodoReq, Todo]("schedule.create_todo.v1")
)

// CreateTodoReq is CreateTodoV1's request. Only Title is required; nil AllDay means all-day and nil
// RemindMinutes means no reminder.
type CreateTodoReq struct {
	ListID         string         `json:"list_id,omitempty"`
	Title          string         `json:"title"`
	Description    string         `json:"description,omitempty"`
	Done           bool           `json:"done,omitempty"`
	Priority       int            `json:"priority,omitempty"` // 0 none | 1 low | 2 medium | 3 high
	Tags           []string       `json:"tags,omitempty"`
	DueAt          *time.Time     `json:"due_at,omitempty"`
	AllDay         *bool          `json:"all_day,omitempty"`
	RemindMinutes  *int           `json:"remind_minutes,omitempty"`
	Repeat         string         `json:"repeat,omitempty"` // none|daily|weekdays|workdays|weekly|monthly|yearly
	RepeatUntil    *time.Time     `json:"repeat_until,omitempty"`
	RepeatInterval int            `json:"repeat_interval,omitempty"`
	RepeatDays     []int          `json:"repeat_days,omitempty"`
	NoteID         string         `json:"note_id,omitempty"`
	ProjectID      string         `json:"project_id,omitempty"`
	GoalID         string         `json:"goal_id,omitempty"`
	SortOrder      int            `json:"sort_order,omitempty"`
	Subtasks       []SubtaskInput `json:"subtasks,omitempty"`
}

// SubtaskInput is a subtask created together with its todo.
type SubtaskInput struct {
	Title string `json:"title"`
	Done  bool   `json:"done,omitempty"`
}

// Todo is a todo as CreateTodoV1 returns it (the schedule module's todo item JSON).
type Todo struct {
	ID             string     `json:"id"`
	ListID         string     `json:"list_id"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Done           bool       `json:"done"`
	DoneAt         *time.Time `json:"done_at,omitempty"`
	Priority       int        `json:"priority"`
	Tags           []string   `json:"tags"`
	DueAt          *time.Time `json:"due_at,omitempty"`
	AllDay         bool       `json:"all_day"`
	RemindMinutes  int        `json:"remind_minutes"`
	Repeat         string     `json:"repeat"`
	RepeatUntil    *time.Time `json:"repeat_until,omitempty"`
	RepeatInterval int        `json:"repeat_interval"`
	RepeatDays     []int      `json:"repeat_days"`
	NoteID         string     `json:"note_id"`
	ProjectID      string     `json:"project_id"`
	GoalID         string     `json:"goal_id"`
	SortOrder      int        `json:"sort_order"`
	Subtasks       []Subtask  `json:"subtasks"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	ProjectName    string     `json:"project_name,omitempty"`
	Overdue        bool       `json:"overdue,omitempty"`
}

// Subtask is one checklist entry of a Todo.
type Subtask struct {
	ID        string    `json:"id"`
	TodoID    string    `json:"todo_id"`
	Title     string    `json:"title"`
	Done      bool      `json:"done"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

// Extension points owned by schedule.
var (
	// CalendarItemsV1 gathers the dated items other modules put on the calendar (project tasks and
	// milestones, market events, the daily practice plan, plugin items). Each enabled contributor
	// answers with its items overlapping [From, To).
	CalendarItemsV1 = broker.Ext[CalendarRange, CalendarItems]("schedule.calendar_items.v1")
	// CalendarRemindedV1 tells the contributor that owns an item (Owner, its module ID) that the
	// item's reminder for Occurrence went out. Every contributor receives it and ignores items it
	// does not own; contributors whose items never remind need not contribute.
	CalendarRemindedV1 = broker.Ext[CalendarReminded, CalendarRemindedRes]("schedule.calendar_reminded.v1")
)

// NoReminder is CalendarItem.RemindMinutes for an item that never reminds.
const NoReminder = -1

// CalendarRange is CalendarItemsV1's request.
type CalendarRange struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// CalendarItems is one contributor's answer to CalendarItemsV1.
type CalendarItems struct {
	Items []CalendarItem `json:"items"`
}

// CalendarItem is one dated item on the calendar. RemindMinutes is minutes before StartAt (0 = at
// the start, NoReminder = never); Source names the kind of item (task, milestone, market,
// practice, plugin) and Ref identifies it within its owner.
type CalendarItem struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Description   string     `json:"description,omitempty"`
	StartAt       time.Time  `json:"start_at"`
	EndAt         time.Time  `json:"end_at"`
	AllDay        bool       `json:"all_day"`
	RemindMinutes int        `json:"remind_minutes"`
	RemindedAt    *time.Time `json:"reminded_at,omitempty"`
	ProjectID     string     `json:"project_id,omitempty"`
	ProjectName   string     `json:"project_name,omitempty"`
	Source        string     `json:"source"`
	Ref           string     `json:"ref,omitempty"`
	Done          bool       `json:"done,omitempty"`
	Link          *Link      `json:"link,omitempty"`
	CreatedAt     time.Time  `json:"created_at,omitzero"`
	UpdatedAt     time.Time  `json:"updated_at,omitzero"`
}

// Link opens an item in its module (same JSON as the kernel's events.Link).
type Link struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// CalendarReminded is CalendarRemindedV1's request: the item as CalendarItemsV1 returned it.
type CalendarReminded struct {
	Owner      string    `json:"owner"`
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	Ref        string    `json:"ref,omitempty"`
	Occurrence time.Time `json:"occurrence"`
}

// CalendarRemindedRes is CalendarRemindedV1's (empty) response.
type CalendarRemindedRes struct{}

// EventReminder is published on the bus when a schedule or calendar reminder is due (Web Push
// and the desktop notifier deliver it). Summary is the title, Detail the time, Link the item.
const EventReminder = "schedule.reminder"

// OccurrencesV1 expands the schedule (events, repeats, dated todos and contributed calendar items)
// between From and To; the response is a bare JSON array.
var OccurrencesV1 = broker.Cap[OccurrencesReq, []Occurrence]("schedule.occurrences.v1")

// OccurrencesReq is an RFC 3339 time window; To must be after From.
type OccurrencesReq struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Occurrence is one expanded calendar entry.
type Occurrence struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	AllDay bool      `json:"all_day"`
	Source string    `json:"source,omitempty"`
}

// NextOccurrenceV1 returns the next (or current) occurrence of a schedule event.
var NextOccurrenceV1 = broker.Cap[NextOccurrenceReq, NextOccurrence]("schedule.next_occurrence.v1")

// NextOccurrenceReq names a schedule event.
type NextOccurrenceReq struct {
	ID string `json:"id"`
}

// NextOccurrence is the lookup result; Found is false for an unknown or blank ID.
type NextOccurrence struct {
	Found bool       `json:"found"`
	Item  Occurrence `json:"item"`
}
