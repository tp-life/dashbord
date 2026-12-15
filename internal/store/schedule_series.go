package store

import (
	"errors"
	"time"
)

// Editing part of a repeating event. New rows get deterministic IDs and inherit the series'
// created_at, so two devices doing the same edit offline end up with one copy.

// OccurrenceEventID is the event that replaces the occurrence of a series on date.
func OccurrenceEventID(seriesID, date string) string {
	return SyncDeterministicUUID5("event-occurrence", seriesID, date)
}

// SplitSeriesID is the series that continues seriesID from date on.
func SplitSeriesID(seriesID, date string) string {
	return SyncDeterministicUUID5("event-split", seriesID, date)
}

var errNotRepeating = errors.New("该日程不是重复日程")

func (s *Store) repeatingEvent(id string) (*ScheduleEvent, error) {
	e, err := s.GetScheduleEvent(id)
	if err != nil {
		return nil, err
	}
	if e.Repeat == RepeatNone {
		return nil, errNotRepeating
	}
	return e, nil
}

// ListSeriesEvents returns the events split off single occurrences of a series.
func (s *Store) ListSeriesEvents(seriesID string) ([]ScheduleEvent, error) {
	rows, err := s.db.Query(`SELECT `+eventCols+` FROM schedule_events WHERE series_id=? ORDER BY start_at`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScheduleEvent{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SkipOccurrence removes the occurrence on date (local "2006-01-02") from a repeating event. With
// repl set, that event takes its place.
func (s *Store) SkipOccurrence(id, date string, repl *ScheduleEvent) (*ScheduleEvent, error) {
	cur, err := s.repeatingEvent(id)
	if err != nil {
		return nil, err
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, errors.New("日期无效")
	}
	now := time.Now().UTC()
	if repl != nil {
		repl.Repeat, repl.RepeatUntil, repl.ExDates = RepeatNone, nil, nil
		if err := s.validateEvent(repl, cur); err != nil {
			return nil, err
		}
		repl.ID, repl.SeriesID, repl.OccurrenceDate = OccurrenceEventID(id, date), id, date
		repl.CreatedAt, repl.UpdatedAt, repl.RemindedAt = cur.CreatedAt, now, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE schedule_events SET exdates_json=?, updated_at=? WHERE id=?`, marshalExDates(append(cur.ExDates, date)), now, id); err != nil {
		return nil, err
	}
	if repl != nil {
		if _, err := tx.Exec(upsertEventSQL, upsertEventArgs(*repl)...); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "event", id, false)
	if repl == nil {
		return s.GetScheduleEvent(id)
	}
	s.RecordSyncChange(SyncModSchedule, "event", repl.ID, false)
	return s.GetScheduleEvent(repl.ID)
}

// SplitSeries ends a repeating event before date, whose local midnight is dayStart. With next set,
// it continues the series from there and takes over the later skipped dates and replaced
// occurrences; otherwise those are deleted too.
func (s *Store) SplitSeries(id, date string, dayStart time.Time, next *ScheduleEvent) (*ScheduleEvent, error) {
	cur, err := s.repeatingEvent(id)
	if err != nil {
		return nil, err
	}
	var before, after []string
	for _, d := range cur.ExDates {
		if d < date {
			before = append(before, d)
		} else {
			after = append(after, d)
		}
	}
	now := time.Now().UTC()
	if next != nil {
		next.ExDates = after
		if err := s.validateEvent(next, cur); err != nil {
			return nil, err
		}
		next.ID, next.SeriesID, next.OccurrenceDate = SplitSeriesID(id, date), "", ""
		next.CreatedAt, next.UpdatedAt, next.RemindedAt = cur.CreatedAt, now, nil
	}
	replaced, err := s.ListSeriesEvents(id)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE schedule_events SET repeat_until=?, exdates_json=?, updated_at=? WHERE id=?`,
		dayStart.Add(-time.Second).UTC(), marshalExDates(before), now, id); err != nil {
		return nil, err
	}
	var later []string
	for _, r := range replaced {
		if r.OccurrenceDate < date {
			continue
		}
		later = append(later, r.ID)
		if next == nil {
			_, err = tx.Exec(`DELETE FROM schedule_events WHERE id=?`, r.ID)
		} else {
			_, err = tx.Exec(`UPDATE schedule_events SET series_id=?, updated_at=? WHERE id=?`, next.ID, now, r.ID)
		}
		if err != nil {
			return nil, err
		}
	}
	if next != nil {
		if _, err := tx.Exec(upsertEventSQL, upsertEventArgs(*next)...); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModSchedule, "event", id, false)
	for _, rid := range later {
		s.RecordSyncChange(SyncModSchedule, "event", rid, next == nil)
	}
	if next == nil {
		return s.GetScheduleEvent(id)
	}
	s.RecordSyncChange(SyncModSchedule, "event", next.ID, false)
	return s.GetScheduleEvent(next.ID)
}
