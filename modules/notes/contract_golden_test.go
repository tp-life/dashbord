package notes

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/notes/contract"
)

// The wire shape of every notes capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	deleted := at.Add(time.Hour)
	note := contract.Note{
		ID: "n1", ParentID: "p1", Title: "标题", Icon: "📝", Content: "正文", Pinned: true, SortOrder: 3,
		AIExclude: true, Tags: []string{"a", "b"}, Locked: true, Unlocked: true, Excerpt: "摘要",
		DeletedAt: &deleted, TrashBatch: "tb", TrashDevice: "mac", RevisionCount: 2, CreatedAt: at, UpdatedAt: at,
	}
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	golden(contract.CreateV1.ID+".req", contract.CreateReq{ID: "n1", ParentID: "p1", Title: "标题", Markdown: "# x", HTML: "<p>x</p>", SourceURL: "https://e.com", Overwrite: true, Source: "rss"})
	golden(contract.CreateV1.ID+".res", note)
	golden(contract.AppendV1.ID+".req", contract.AppendReq{NoteID: "n1", Markdown: "追加", HTML: "<p>x</p>", SourceURL: "https://e.com"})
	golden(contract.AppendV1.ID+".res", contract.AppendRes{ID: "n1", Title: "标题", ParentID: "p1", Locked: false, UpdatedAt: at})
	golden(contract.AppendDailyV1.ID+".req", contract.DailyAppendReq{Date: "2026-12-23", Time: "08:30", Title: "t", URL: "https://e.com", Site: "e", Quote: "q", QuoteHTML: "<p>q</p>", Note: "n", Markdown: "m"})
	golden(contract.AppendDailyV1.ID+".res", contract.DailyAppendRes{Date: "2026-12-23", Exists: true, NoteID: "n1", Title: "2026-12-23", FolderTitle: "每日"})
	golden(contract.SearchV1.ID+".req", contract.SearchReq{Query: "q", ParentID: "p1", Tag: "a"})
	golden(contract.SearchV1.ID+".res", contract.SearchRes{Notes: []contract.SearchItem{{ID: "n1", Title: "标题", ParentID: "p1", Pinned: true, Tags: []string{"a"}, UpdatedAt: at}}})
	golden(contract.ListV1.ID+".res", contract.ListRes{Notes: []contract.ListItem{{ID: "n1", Title: "标题", ParentID: "p1", Locked: true, AIExclude: true, UpdatedAt: at}}})
	golden(contract.GetMarkdownV1.ID+".req", contract.GetMarkdownReq{ID: "n1"})
	golden(contract.GetMarkdownV1.ID+".res", contract.MarkdownRes{ID: "n1", Title: "标题", Content: "正文", UpdatedAt: at})
	golden(contract.EventPurged+".event", contract.PurgedEvent{NoteID: "n1", FromSync: true})
	golden(contract.ListV1.ID+".req", contract.ListReq{IncludeContent: true})
	golden(contract.ListV1.ID+".full.res", contract.ListRes{Notes: []contract.ListItem{{
		ID: "n1", Title: "标题", ParentID: "p1", UpdatedAt: at, Icon: "📝", Pinned: true, SortOrder: 3, Excerpt: "摘要", Content: "正文",
	}}})
	golden(contract.MetaV1.ID+".req", contract.MetaReq{IDs: []string{"n1", "n2"}, IncludeTrashed: true})
	golden(contract.MetaV1.ID+".res", contract.MetaRes{Notes: []contract.Note{note}})
	golden(contract.ScanContentV1.ID+".req", contract.ScanContentReq{Contains: "data-collect=", IncludeTrashed: true})
	golden(contract.ScanContentV1.ID+".res", contract.ScanContentRes{Notes: []contract.NoteBody{{ID: "n1", Content: "正文"}}})
	golden(contract.EventRefsChanged+".event", contract.RefsChangedEvent{NoteID: "n1", Refs: map[string][]string{"collect": {"c1234567"}, "warning": {"w1234567"}}, FromSync: true})
	golden(contract.DecryptLockV1.ID+".req", contract.DecryptLockReq{ID: "n1", Password: "pw"})
	golden(contract.DecryptLockV1.ID+".res", contract.DecryptLockRes{ID: "n1", Content: "正文"})
}

// notes.create.v1 answers with exactly the JSON a Note had before the contract existed.
func TestContractNoteMatchesNoteJSON(t *testing.T) {
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	deleted := at.Add(time.Hour)
	for _, n := range []*Note{
		{ID: "n1", ParentID: "p1", Title: "标题", Icon: "📝", Content: "正文", Pinned: true, SortOrder: 3,
			AIExclude: true, Tags: []string{"a"}, Locked: true, Unlocked: true, Excerpt: "摘要", DeletedAt: &deleted,
			TrashBatch: "tb", TrashDevice: "mac", RevisionCount: 2, CreatedAt: at, UpdatedAt: at},
		{ID: "n2", Title: "空", CreatedAt: at, UpdatedAt: at},
	} {
		want, _ := json.Marshal(n)
		got, _ := json.Marshal(contractNote(n))
		if string(got) != string(want) {
			t.Fatalf("contract note JSON differs:\nwant %s\ngot  %s", want, got)
		}
	}
}
