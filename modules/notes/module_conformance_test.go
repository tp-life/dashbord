package notes

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduletest"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/synctest"
)

func openTestNotesStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "notes.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("notes", Migrations()); err != nil {
		t.Fatalf("migrate notes: %v", err)
	}
	return wb, NewStore(wb)
}

func TestNotesModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, filepath.Join(t.TempDir(), "notes-assets"))
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID: "notes",
		SampleGETRoute:   "/api/notes/settings",
		ExpectedCapabilities: []string{
			"notes.create.v1",
			"notes.append.v1",
			"notes.append_daily.v1",
			"notes.search.v1",
			"notes.list.v1",
			"notes.subtree.v1",
			"notes.knowledge_create.v1",
			"notes.knowledge_selection.v1",
			"notes.knowledge_query.v2",
			"notes.get_markdown.v1",
		},
	})
}

func TestNotesSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("note_field_merge_and_lifecycle", func(t *testing.T) {
		_, stA := openTestNotesStore(t)
		wbB, stB := openTestNotesStore(t)
		var noteID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewNotesAdapter(stA),
			DeviceB:       NewNotesAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				n, err := stA.CreateNote(Note{
					Title:   "项目架构设计",
					Icon:    "📘",
					Content: "# 架构概览\n\n初始正文",
					Tags:    []string{"arch", "go"},
				})
				if err != nil {
					t.Fatalf("CreateNote: %v", err)
				}
				noteID = n.ID
				return "note", n.ID
			},
			MutateDeviceA: func(t *testing.T) {
				title := "项目架构设计 v2"
				if _, err := stA.UpdateNote(noteID, NotePatch{Title: &title}); err != nil {
					t.Fatalf("MutateDeviceA: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				content := "# 架构概览\n\n设备 B 更新的正文内容"
				tags := []string{"arch", "go", "sync"}
				if _, err := stB.UpdateNote(noteID, NotePatch{Content: &content, Tags: &tags}); err != nil {
					t.Fatalf("MutateDeviceB: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if _, err := stA.DeleteNote(noteID); err != nil {
					t.Fatalf("DeleteDeviceA: %v", err)
				}
			},
		})
	})

	t.Run("note_diagram", func(t *testing.T) {
		_, stA := openTestNotesStore(t)
		wbB, stB := openTestNotesStore(t)
		var diagID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewNotesAdapter(stA),
			DeviceB:       NewNotesAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				d, err := stA.CreateNoteDiagram(NoteDiagram{
					Title:      "系统架构图",
					Kind:       "excalidraw",
					SceneJSON:  `{"elements":[{"id":"1"}],"appState":{}}`,
					PreviewSVG: `<svg></svg>`,
					Width:      640,
					Height:     360,
				})
				if err != nil {
					t.Fatalf("CreateNoteDiagram: %v", err)
				}
				diagID = d.ID
				return "note_diagram", d.ID
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.UpdateNoteDiagram(NoteDiagram{
					ID: diagID, Title: "系统架构图 v2", Kind: "excalidraw",
					SceneJSON: `{"elements":[{"id":"2"}],"appState":{}}`, PreviewSVG: `<svg><rect/></svg>`,
					Width: 800, Height: 480,
				}, nil); err != nil {
					t.Fatalf("UpdateNoteDiagram A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if _, err := stB.UpdateNoteDiagram(NoteDiagram{
					ID: diagID, Title: "系统架构图 B", Kind: "excalidraw",
					SceneJSON: `{"elements":[{"id":"3"}],"appState":{}}`, PreviewSVG: `<svg><circle/></svg>`,
					Width: 900, Height: 500,
				}, nil); err != nil {
					t.Fatalf("UpdateNoteDiagram B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.PurgeNoteDiagram(diagID); err != nil {
					t.Fatalf("PurgeNoteDiagram: %v", err)
				}
			},
		})
	})
}

func TestNotesBrokerListAndMarkdownAndWeeklyStats(t *testing.T) {
	wb, _ := openTestNotesStore(t)
	bus := events.New()
	brk := broker.New(func(string) bool { return true }, func() bool { return false })
	m := New(wb, filepath.Join(t.TempDir(), "notes-assets"))
	m.Events = bus
	m.RegisterCapabilities(brk)

	n1, err := m.st.CreateNote(Note{Title: "公开笔记", Content: "hello world"})
	if err != nil {
		t.Fatalf("create n1: %v", err)
	}
	n2, err := m.st.CreateNote(Note{Title: "隐私笔记", Content: "top secret"})
	if err != nil {
		t.Fatalf("create n2: %v", err)
	}
	if _, _, err := m.st.SetNoteAIExclude(n2.ID, true); err != nil {
		t.Fatalf("SetNoteAIExclude: %v", err)
	}

	caller := broker.Caller{ID: "schedule", Kind: module.KindBuiltin, Internal: true}
	rawList, err := brk.Call(context.Background(), caller, "notes.list.v1", nil)
	if err != nil {
		t.Fatalf("notes.list.v1: %v", err)
	}
	b, _ := json.Marshal(rawList)
	var listResp struct {
		Notes []NoteListItem `json:"notes"`
	}
	_ = json.Unmarshal(b, &listResp)
	if len(listResp.Notes) != 2 {
		t.Fatalf("expected 2 notes, got %d", len(listResp.Notes))
	}

	// Public note returns markdown; ai_exclude note redacts content.
	arg1, _ := json.Marshal(map[string]string{"id": n1.ID})
	res1, err := brk.Call(context.Background(), caller, "notes.get_markdown.v1", arg1)
	if err != nil {
		t.Fatalf("notes.get_markdown.v1 n1: %v", err)
	}
	if md, ok := res1.(NoteMarkdownResponse); !ok || md.Content != "hello world" {
		t.Fatalf("unexpected n1 markdown response: %#v", res1)
	}

	arg2, _ := json.Marshal(map[string]string{"id": n2.ID})
	res2, err := brk.Call(context.Background(), caller, "notes.get_markdown.v1", arg2)
	if err != nil {
		t.Fatalf("notes.get_markdown.v1 n2: %v", err)
	}
	if md, ok := res2.(NoteMarkdownResponse); !ok || md.Content != "" || !md.AIExclude {
		t.Fatalf("expected excluded note content redacted, got: %#v", res2)
	}

	now := time.Now().UTC()
	sec, err := m.WeeklyStats(context.Background(), now.Add(-24*time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("WeeklyStats: %v", err)
	}
	if sec.Module != "notes" || len(sec.Metrics) != 2 || sec.Metrics[0].Current != 2 {
		t.Fatalf("unexpected WeeklyStats: %+v", sec)
	}
}
