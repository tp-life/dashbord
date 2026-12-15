package store

import (
	"database/sql"
	"errors"
	"time"
)

// MaxTodoBatch bounds one batch request.
const MaxTodoBatch = 500

// TodoPatch changes some fields of one todo in a batch; nil keeps a field. DueAt is applied when
// SetDue is true (nil = no date).
type TodoPatch struct {
	ID            string
	SetDue        bool
	DueAt         *time.Time
	AllDay        *bool
	RemindMinutes *int
	Priority      *int
	ListID        *string
	RepeatDays    *[]int
}

// keepRepeatAnchor makes a rescheduled cycle of a repeating todo leave the rule itself alone: a
// "every Monday" todo put off to Tuesday is due on Monday again next time.
func keepRepeatAnchor(old, t *ScheduleTodo, loc *time.Location) (repeatDay int) {
	if old.DueAt == nil || t.DueAt == nil {
		return 0
	}
	was, due := old.DueAt.In(loc), t.DueAt.In(loc)
	switch t.Repeat {
	case RepeatWeekly:
		if len(t.RepeatDays) == 0 && ISOWeekday(was) != ISOWeekday(due) {
			t.RepeatDays = []int{ISOWeekday(was)}
		}
	case RepeatMonthly, RepeatYearly:
		if was.Year() == due.Year() && was.Month() == due.Month() {
			return clampedRepeatDay(t.Repeat, repeatAnchorDay(old.RepeatDay, was), due)
		}
	}
	return 0
}

// PatchScheduleTodos applies all patches or none. Todos that no longer exist are skipped; the
// returned count is the number changed.
func (s *Store) PatchScheduleTodos(patches []TodoPatch, loc *time.Location) (int, error) {
	type change struct {
		old, next ScheduleTodo
		repeatDay int
	}
	var changes []change
	for _, p := range patches {
		old, err := s.GetScheduleTodo(p.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		t := *old
		if p.AllDay != nil {
			t.AllDay = *p.AllDay
		}
		if p.RemindMinutes != nil {
			t.RemindMinutes = *p.RemindMinutes
		}
		if p.Priority != nil {
			t.Priority = *p.Priority
		}
		if p.ListID != nil {
			t.ListID = *p.ListID
		}
		repeatDay := old.RepeatDay
		if p.SetDue {
			t.DueAt = p.DueAt
			repeatDay = keepRepeatAnchor(old, &t, loc)
		}
		if p.RepeatDays != nil {
			t.RepeatDays = *p.RepeatDays
		}
		if err := s.validateTodo(&t, old); err != nil {
			return 0, err
		}
		changes = append(changes, change{*old, t, repeatDay})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	for i := range changes {
		c := &changes[i]
		if err := updateTodoRow(tx, &c.old, &c.next, c.repeatDay, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, c := range changes {
		s.RecordSyncChange(SyncModSchedule, "todo", c.old.ID, false)
	}
	return len(changes), nil
}

// CompleteScheduleTodos completes the open todos among ids in one transaction, starting the next
// cycle of repeating ones. It returns the completed IDs and how many cycles were started.
func (s *Store) CompleteScheduleTodos(ids []string, now time.Time, loc *time.Location) ([]string, int, error) {
	var open []*ScheduleTodo
	for _, id := range ids {
		t, err := s.GetScheduleTodo(id)
		if errors.Is(err, ErrNotFound) || (err == nil && t.Done) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		open = append(open, t)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	done, next := []string{}, []string{}
	for _, t := range open {
		nextID, ok, err := completeTodoTx(tx, t, now, loc)
		if err != nil {
			return nil, 0, err
		}
		if !ok {
			continue
		}
		done = append(done, t.ID)
		if nextID != "" {
			next = append(next, nextID)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	for _, id := range append(append([]string{}, done...), next...) {
		s.RecordSyncChange(SyncModSchedule, "todo", id, false)
	}
	return done, len(next), nil
}

// DeleteScheduleTodos deletes the given todos in one transaction and returns how many existed.
func (s *Store) DeleteScheduleTodos(ids []string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var deleted []string
	for _, id := range ids {
		res, err := tx.Exec(`DELETE FROM schedule_todos WHERE id=?`, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted = append(deleted, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, id := range deleted {
		s.RecordSyncChange(SyncModSchedule, "todo", id, true)
	}
	return len(deleted), nil
}

// rowExecer is a *sql.DB or *sql.Tx.
type rowExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}
