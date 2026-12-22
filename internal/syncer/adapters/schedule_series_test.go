package adapters_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
	"github.com/tp-life/workbench/syncer"
	"dashbord/internal/syncer/adapters"
)

func runSync(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for _, d := range devs {
		if _, err := d.eng.RunSync(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// New recurrence fields must not change the payload (and hash) of events and todos not using them,
// or every device would re-upload everything after the upgrade.
func TestScheduleDefaultsKeepOldPayload(t *testing.T) {
	dev := newTestDevice(t, syncer.NewMemoryBackend(), "A", map[string]bool{store.SyncModSchedule: true})
	at := time.Date(2030, 6, 3, 9, 0, 0, 0, time.UTC)
	if _, err := dev.st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{Title: "e", StartAt: at, EndAt: at, Repeat: modschedule.RepeatWeekly}); err != nil {
		t.Fatal(err)
	}
	if _, err := dev.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "t", DueAt: &at, Repeat: modschedule.RepeatMonthly}); err != nil {
		t.Fatal(err)
	}
	recs, err := newTestScheduleAdapter(t, dev.st).ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil || len(recs) != 2 {
		t.Fatal(err, len(recs))
	}
	for _, r := range recs {
		for _, k := range []string{"repeat_interval", "repeat_days", "repeat_day\"", "repeat_from", "exdates", "series_id", "occurrence_date"} {
			if strings.Contains(string(r.Payload), k) {
				t.Errorf("%s payload contains %s: %s", r.EntityType, k, r.Payload)
			}
		}
	}
}

func TestSeriesEditsSyncAndMerge(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true}
	a, b := newTestDevice(t, be, "A", mods), newTestDevice(t, be, "B", mods)
	at := time.Date(2030, 6, 3, 9, 0, 0, 0, time.UTC)
	e, err := a.st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{Title: "站会", StartAt: at, EndAt: at.Add(time.Hour), Repeat: modschedule.RepeatWeekly, RepeatInterval: 2, RepeatDays: []int{1, 3}, RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}
	runSync(t, a, b)
	if got, _ := b.st.ScheduleStore().GetScheduleEvent(e.ID); got == nil || got.RepeatInterval != 2 || len(got.RepeatDays) != 2 {
		t.Fatalf("rule not synced: %+v", got)
	}

	// Offline: A skips one date and renames nothing; B skips another and both replace the same third.
	if _, err := a.st.ScheduleStore().SkipOccurrence(e.ID, "2030-06-05", nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if _, err := b.st.ScheduleStore().SkipOccurrence(e.ID, "2030-06-17", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{a, b} {
		r := *e
		r.Title, r.StartAt, r.EndAt = "改期", at.AddDate(0, 0, 17), at.AddDate(0, 0, 17)
		if _, err := d.st.ScheduleStore().SkipOccurrence(e.ID, "2030-06-19", &r); err != nil {
			t.Fatal(err)
		}
	}
	runSync(t, a, b, a, b)
	for _, d := range []*testDevice{a, b} {
		got, err := d.st.ScheduleStore().GetScheduleEvent(e.ID)
		if err != nil || strings.Join(got.ExDates, " ") != "2030-06-05 2030-06-17 2030-06-19" {
			t.Fatalf("skipped dates not merged: %v %+v", err, got)
		}
		if l, _ := d.st.ScheduleStore().ListScheduleEvents(); len(l) != 2 {
			t.Fatalf("want series + one replacement, got %d", len(l))
		}
		if c, _ := d.st.ListSyncConflicts(true); len(c) != 0 {
			t.Fatalf("unexpected conflicts: %+v", c)
		}
	}
	be.ResetStats()
	runSync(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("ping-pong: %d bytes", be.UploadedBytes)
	}

	// Splitting moves the replacement to the new series, on both devices.
	next := *e
	next.Title, next.StartAt, next.EndAt = "新站会", at.AddDate(0, 0, 14), at.AddDate(0, 0, 14)
	ns, err := a.st.ScheduleStore().SplitSeries(e.ID, "2030-06-17", time.Date(2030, 6, 17, 0, 0, 0, 0, time.UTC), &next)
	if err != nil {
		t.Fatal(err)
	}
	runSync(t, a, b)
	if l, _ := b.st.ScheduleStore().ListSeriesEvents(ns.ID); len(l) != 1 || l[0].OccurrenceDate != "2030-06-19" {
		t.Fatalf("replacement not moved: %+v", l)
	}
	if got, _ := b.st.ScheduleStore().GetScheduleEvent(e.ID); got.RepeatUntil == nil || len(got.ExDates) != 1 {
		t.Fatalf("old series not ended: %+v", got)
	}

	// Snapshot round trip restores rule, skips and links.
	ad := newTestScheduleAdapter(t, a.st)
	recs, _ := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err := a.st.ScheduleStore().DeleteScheduleEvent(ns.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ad.RestoreSnapshot(ctx, recs, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	again, _ := ad.ExportAll(ctx, syncer.ExportOpts{})
	if len(again) != len(recs) {
		t.Fatalf("restored %d of %d", len(again), len(recs))
	}
	want := map[string]string{}
	for _, r := range recs {
		want[r.EntityID] = r.Hash
	}
	for _, r := range again {
		if want[r.EntityID] != r.Hash {
			t.Fatalf("%s differs after restore: %s", r.EntityID, r.Payload)
		}
	}
}

func TestScheduleSettingsSyncAsPreference(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true, store.SyncModPreferences: true}
	a, b := newTestDevice(t, be, "A", mods), newTestDevice(t, be, "B", mods)
	a.eng.Register(adapters.NewPreferencesAdapter(a.st))
	b.eng.Register(adapters.NewPreferencesAdapter(b.st))
	cfg := modschedule.ScheduleSettings{AllDayRemindMinute: 600, ShowLunar: false, ShowHolidays: true}
	if err := a.st.ScheduleStore().SaveScheduleSettings(cfg); err != nil {
		t.Fatal(err)
	}
	runSync(t, a, b)
	if got, _ := b.st.ScheduleStore().GetScheduleSettings(); got != cfg {
		t.Fatalf("not synced: %+v", got)
	}
	// Snoozes and the last reminder check stay on the device.
	now := time.Now()
	if err := a.st.ScheduleStore().SaveSnooze(modschedule.Snooze{Module: "schedule", Ref: "x", Title: "t", OccAt: now, FireAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.ScheduleStore().SaveScheduleLastCheck(now); err != nil {
		t.Fatal(err)
	}
	be.ResetStats()
	runSync(t, b, a)
	if be.UploadedBytes != 0 {
		t.Fatalf("uploaded %d bytes", be.UploadedBytes)
	}
}

// Completing a "31st" todo on one device and undoing it on the other, plus a batch edit.
func TestTodoCyclesSyncAcrossDevices(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true}
	a, b := newTestDevice(t, be, "A", mods), newTestDevice(t, be, "B", mods)
	now := time.Date(2031, 1, 31, 12, 0, 0, 0, time.UTC)
	due := time.Date(2031, 1, 31, 0, 0, 0, 0, time.UTC)
	td, err := a.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{Title: "月报", DueAt: &due, AllDay: true, Repeat: modschedule.RepeatMonthly, RemindMinutes: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, next, err := a.st.ScheduleStore().CompleteScheduleTodos([]string{td.ID}, now, time.UTC); err != nil || next != 1 {
		t.Fatal(err, next)
	}
	runSync(t, a, b)
	next, err := b.st.ScheduleStore().NextTodoOf(td.ID)
	if err != nil || next == nil || next.RepeatDay != 31 || next.DueAt.Day() != 28 {
		t.Fatalf("next cycle on B: %+v %v", next, err)
	}
	if _, _, err := b.st.ScheduleStore().ToggleScheduleTodo(td.ID, false, now, time.UTC); err != nil {
		t.Fatal(err)
	}
	high := 3
	if n, err := b.st.ScheduleStore().PatchScheduleTodos([]modschedule.TodoPatch{{ID: td.ID, Priority: &high}}, time.UTC); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	runSync(t, b, a)
	all, _ := a.st.ScheduleStore().ListAllScheduleTodos()
	if len(all) != 1 || all[0].Done || all[0].Repeat != modschedule.RepeatMonthly || all[0].Priority != 3 || !all[0].DueAt.Equal(due) {
		t.Fatalf("undo on B not applied on A: %+v", all)
	}
	for _, d := range []*testDevice{a, b} {
		rep, err := d.eng.RunSync(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rep.Modules {
			if m.Pushed != 0 || m.Pulled != 0 {
				t.Fatalf("second sync not idle: %+v", m)
			}
		}
	}
}
