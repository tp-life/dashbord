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
