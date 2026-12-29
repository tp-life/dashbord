package schedule

import (
	"context"
	"time"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/schedule/contract"
)

// ExternalItem is a dated item another module contributes to the calendar through the
// schedule.calendar_items.v1 extension point.
type ExternalItem struct {
	ScheduleEvent
	Source      string // task | milestone | market | practice | plugin
	Ref         string
	ProjectName string
	Done        bool
	Link        *events.Link
	owner       string // contributing module (receives schedule.calendar_reminded.v1)
}

const (
	maxLead = 31 * 24 * time.Hour
	// externalTimeout bounds one round of calendar contributions (each contributor also runs under
	// the broker's own per-call timeout).
	externalTimeout = 5 * time.Second
)

// calendarPointSpecs describes the calendar extension points schedule owns (declared through the
// Manifest by the App and by RegisterCapabilities for hosts that build the module with a broker).
func calendarPointSpecs() []module.ExtensionPointSpec {
	return []module.ExtensionPointSpec{
		{ID: contract.CalendarItemsV1.ID, Title: "日历外部条目", Description: "其他模块向日历提供带日期的条目（项目任务与里程碑、行情事件、今日学习、插件条目）"},
		{ID: contract.CalendarRemindedV1.ID, Title: "日历条目已提醒", Description: "日程发出外部条目的提醒后通知其所属模块记录提醒时间"},
	}
}

// externalItems collects every enabled contributor's calendar items in [from, to). It fails only
// when the extension point is unavailable or every contributor failed.
func (m *Module) externalItems(from, to time.Time) ([]ExternalItem, error) {
	if m.Broker == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), externalTimeout)
	defer cancel()
	results, err := contract.CalendarItemsV1.Collect(ctx, m.Broker, m.ID(), contract.CalendarRange{From: from, To: to})
	if err != nil {
		return nil, err
	}
	var out []ExternalItem
	var firstErr error
	failed := 0
	for _, r := range results {
		if r.Err != nil {
			failed++
			if firstErr == nil {
				firstErr = r.Err
			}
			continue
		}
		for _, it := range r.Value.Items {
			out = append(out, externalFromContract(r.ContributorID, it))
		}
	}
	if failed > 0 && failed == len(results) {
		return nil, firstErr
	}
	return out, nil
}

// setExternalReminded tells the item's owner that its reminder for occ went out.
func (m *Module) setExternalReminded(it ExternalItem, occ time.Time) error {
	if m.Broker == nil || it.owner == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), externalTimeout)
	defer cancel()
	results, err := contract.CalendarRemindedV1.Collect(ctx, m.Broker, m.ID(), contract.CalendarReminded{
		Owner: it.owner, ID: it.ID, Source: it.Source, Ref: it.Ref, Occurrence: occ,
	})
	if err != nil {
		return err
	}
	for _, r := range results {
		if r.ContributorID == it.owner {
			return r.Err
		}
	}
	return nil
}

func externalFromContract(owner string, it contract.CalendarItem) ExternalItem {
	out := ExternalItem{
		ScheduleEvent: ScheduleEvent{
			ID: it.ID, Title: it.Title, Description: it.Description,
			StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
			RemindMinutes: it.RemindMinutes, RemindedAt: it.RemindedAt, Repeat: RepeatNone,
			ProjectID: it.ProjectID, CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt,
		},
		Source:      it.Source,
		Ref:         it.Ref,
		ProjectName: it.ProjectName,
		Done:        it.Done,
		owner:       owner,
	}
	if it.Link != nil {
		out.Link = &events.Link{Module: it.Link.Module, Tab: it.Link.Tab, Ref: it.Link.Ref}
	}
	return out
}

func (m *Module) externalOccurrences(from, to time.Time) []Occurrence {
	items, err := m.externalItems(from, to)
	if err != nil {
		return nil
	}
	out := make([]Occurrence, 0, len(items))
	for _, it := range items {
		o := Occurrence{
			ScheduleEvent: it.ScheduleEvent,
			Start:         it.StartAt,
			End:           it.EndAt,
			Source:        it.Source,
			Ref:           it.Ref,
			ProjectName:   it.ProjectName,
			Done:          it.Done,
		}
		if it.Source == "plugin" {
			o.Link = it.Link
		}
		out = append(out, o)
	}
	return out
}

const extReminderCursorsKey = "schedule_ext_reminder_cursors"

type externalContributorBatch struct {
	ContributorID string
	Items         []ExternalItem
	Err           error
}

// externalItemsByContributor 按外部来源分组采集日历条目，保留单来源错误以便独立推进扫描水位（A4 修复）。
func (m *Module) externalItemsByContributor(from, to time.Time) ([]externalContributorBatch, error) {
	if m.Broker == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), externalTimeout)
	defer cancel()
	results, err := contract.CalendarItemsV1.Collect(ctx, m.Broker, m.ID(), contract.CalendarRange{From: from, To: to})
	if err != nil {
		return nil, err
	}
	batches := make([]externalContributorBatch, 0, len(results))
	for _, r := range results {
		b := externalContributorBatch{ContributorID: r.ContributorID, Err: r.Err}
		if r.Err == nil {
			for _, it := range r.Value.Items {
				b.Items = append(b.Items, externalFromContract(r.ContributorID, it))
			}
		}
		batches = append(batches, b)
	}
	return batches, nil
}

func (m *Module) loadExtReminderCursors() map[string]time.Time {
	out := map[string]time.Time{}
	if m.st == nil {
		return out
	}
	_, _ = m.st.getKVJSON(extReminderCursorsKey, &out)
	return out
}

func (m *Module) saveExtReminderCursors(cursors map[string]time.Time) {
	if m.st == nil {
		return
	}
	_ = m.st.putKVJSON(extReminderCursorsKey, cursors, true)
}

func (m *Module) checkExternalReminders(since, now time.Time, allDayAt time.Duration) []dueReminder {
	cursors := m.loadExtReminderCursors()
	// 取所有已记录来源中最早的未推进水位，确保单来源超时恢复后能补查漏掉区间（上限 maxCatchUp）。
	earliest := since
	for _, ts := range cursors {
		if !ts.IsZero() && ts.Before(earliest) {
			earliest = ts
		}
	}
	if now.Sub(earliest) > maxCatchUp {
		earliest = now.Add(-maxCatchUp)
	}

	batches, err := m.externalItemsByContributor(earliest.Add(-24*time.Hour), now.Add(maxLead))
	if err != nil {
		return nil
	}

	var out []dueReminder
	cursorsChanged := false
	for _, b := range batches {
		if b.Err != nil {
			// A4: 来源失败时冻结该来源水位（不前进），下次恢复后自动补查，且不阻塞其他正常来源。
			if _, ok := cursors[b.ContributorID]; !ok {
				cursors[b.ContributorID] = since.UTC()
				cursorsChanged = true
			}
			continue
		}
		srcSince := since
		if prev, ok := cursors[b.ContributorID]; ok && !prev.IsZero() && !prev.After(now) {
			srcSince = prev
			if now.Sub(srcSince) > maxCatchUp {
				srcSince = now.Add(-maxCatchUp)
			}
		}
		allConfirmed := true
		for i := range b.Items {
			it := &b.Items[i]
			if it.Done {
				continue
			}
			occ, ok := DueReminder(&it.ScheduleEvent, srcSince, now, m.Loc, allDayAt)
			if !ok || createdAfterReminder(&it.ScheduleEvent, occ, now, allDayAt) {
				continue
			}
			if err := m.setExternalReminded(*it, occ); err != nil {
				allConfirmed = false
				continue
			}
			summary := "日程提醒：" + it.Title
			if it.ProjectName != "" {
				summary = it.ProjectName + " · " + it.Title
			}
			out = append(out, dueReminder{
				at: reminderTime(&it.ScheduleEvent, occ, allDayAt),
				ev: events.Event{
					Type:     EventTypeScheduleReminder,
					Source:   m.ID(),
					Severity: events.SeverityInfo,
					Summary:  summary,
					Detail:   m.describe(&it.ScheduleEvent, occ, now),
					Link:     it.Link,
					Persist:  true,
				},
			})
		}
		if allConfirmed {
			cursors[b.ContributorID] = now.UTC()
			cursorsChanged = true
		}
	}
	if cursorsChanged {
		m.saveExtReminderCursors(cursors)
	}
	return out
}
