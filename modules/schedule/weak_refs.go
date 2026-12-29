// 日程拥有日历与待办，收到资源所有者的删除通知后只解除自己的关联。
package schedule

import (
	"context"

	"github.com/tp-life/workbench/events"

	"dashbord/modules/hostkit/eventx"
)

const eventNotesPurged = "notes.purged"

type notePurgedEvent struct {
	NoteID   string `json:"note_id"`
	FromSync bool   `json:"from_sync,omitempty"`
}

// Events and todos reference notes and projects weakly (no foreign keys across modules). When one
// of those is permanently deleted, its owner publishes an event and schedule unlinks its own rows.

// subscribeWeakRefs 在 bus（*events.Bus）上注册弱引用监听，无返回值，缺少总线时跳过。
func (m *Module) subscribeWeakRefs(bus *events.Bus) {
	eventx.Subscribe(bus, eventNotesPurged, m.ID(), func(_ context.Context, p notePurgedEvent) (string, error) {
		return "", m.st.DetachNote(p.NoteID, !p.FromSync)
	})
	eventx.Subscribe(bus, eventNotesDigestsChanged, m.ID(), func(_ context.Context, _ notesDigestsChangedEvent) (string, error) {
		return "", m.st.MarkAIUserProfileNeedsRebuild()
	})
	// 接收上下文与 p（projectDeletedEvent），返回解绑错误。同步墓碑不再为日程生成重复出站。
	eventx.SubscribeFrom(bus, eventProjectsDeleted, m.ID(), "projects", func(_ context.Context, p projectDeletedEvent) (string, error) {
		return "", m.st.DetachProject(p.ProjectID, !p.FromSync)
	})
}

// DetachNote clears noteID from events and todos. record is false when a remote tombstone purged
// the note: the other device unlinks its own copies, so nothing is recorded for sync.
func (s *scheduleStore) DetachNote(noteID string, record bool) error {
	return s.detachRef("note_id", noteID, record)
}

// DetachProject clears projectID from events and todos (see DetachNote for record).
func (s *scheduleStore) DetachProject(projectID string, record bool) error {
	return s.detachRef("project_id", projectID, record)
}

// detachRef nulls column (note_id / project_id, fixed by the callers) on events and todos equal to
// id, recording the changed rows for sync when record is set.
func (s *scheduleStore) detachRef(column, id string, record bool) error {
	if id == "" {
		return nil
	}
	for _, t := range []struct{ table, entity string }{{"schedule_events", "event"}, {"schedule_todos", "todo"}} {
		var ids []string
		if record {
			rows, err := s.db().Query(`SELECT id FROM `+t.table+` WHERE `+column+`=?`, id)
			if err != nil {
				return err
			}
			for rows.Next() {
				var rid string
				if rows.Scan(&rid) == nil {
					ids = append(ids, rid)
				}
			}
			_ = rows.Close()
		}
		if _, err := s.db().Exec(`UPDATE `+t.table+` SET `+column+`=NULL WHERE `+column+`=?`, id); err != nil {
			return err
		}
		for _, rid := range ids {
			s.recordSync(SyncModSchedule, t.entity, rid, false)
		}
	}
	return nil
}
