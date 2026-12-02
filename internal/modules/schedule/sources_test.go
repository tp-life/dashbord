package schedule

import (
	"errors"
	"testing"
	"time"

	"dashbord/internal/store"
)

type fakeSource struct {
	items    []ExternalItem
	err      error
	reminded []string
	project  string
}

func (f *fakeSource) CalendarItems(from, to time.Time) ([]ExternalItem, error) { return f.items, f.err }
func (f *fakeSource) SetItemReminded(it ExternalItem, occ time.Time) error {
	f.reminded = append(f.reminded, it.ID)
	return nil
}
func (f *fakeSource) ProjectName(id string) string { return f.project }

func TestSources(t *testing.T) {
	a := &fakeSource{items: []ExternalItem{{ScheduleEvent: store.ScheduleEvent{ID: "a1"}}}, project: ""}
	b := &fakeSource{items: []ExternalItem{{ScheduleEvent: store.ScheduleEvent{ID: "b1"}}}, project: "P"}
	bad := &fakeSource{err: errors.New("down")}
	s := Sources{a, bad, b}
	items, err := s.CalendarItems(time.Now(), time.Now())
	if err != nil || len(items) != 2 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	for _, it := range items {
		_ = s.SetItemReminded(it, time.Now())
	}
	if len(a.reminded) != 1 || a.reminded[0] != "a1" || len(b.reminded) != 1 || b.reminded[0] != "b1" {
		t.Fatalf("routing: a=%v b=%v", a.reminded, b.reminded)
	}
	if s.ProjectName("x") != "P" {
		t.Error("project name")
	}
	if _, err := (Sources{bad}).CalendarItems(time.Now(), time.Now()); err == nil {
		t.Error("all failing should error")
	}
}
