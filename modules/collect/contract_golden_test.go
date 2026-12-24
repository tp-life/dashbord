package collect

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/collect/contract"
)

// The wire shape of every typed collect capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	item := contractItem(&CollectItem{
		ID: "c1", Kind: CollectKindAudio, Title: "播客", URL: "https://e.com/a", Note: "n", Source: "audio:https://e.com/a.mp3",
		SourceLabel: "Ex", Meta: map[string]any{"author": "A"}, FileSHA256: "ab",
		File: &CollectBlob{SHA256: "ab", Name: "a.mp3", MIME: "audio/mpeg"},
	})
	golden(contract.GetItemV1.ID+".req", contract.GetItemReq{ID: "c1"})
	golden(contract.GetItemV1.ID+".res", contract.GetItemRes{Found: true, Item: item})
	golden(contract.LocalFileV1.ID+".req", contract.LocalFileReq{SHA: "ab"})
	golden(contract.LocalFileV1.ID+".res", contract.LocalFileRes{Path: "/data/collect/blobs/ab/ab", Found: true})
	golden(contract.GetCardV1.ID+".req", contract.GetCardReq{ID: "c1"})
	golden(contract.RSSSourcesV1.ID+".req", contract.RSSSourcesReq{})
	golden(contract.RSSSourcesV1.ID+".res", contract.RSSSourcesRes{Sources: []string{"rss:a1", "rss:b2"}})
	golden(contract.GetCardV1.ID+".res", contract.Card{Title: "标题", URL: "https://e.com", Kind: "link", Note: "备注", Content: "正文", Source: "rss:a1", Found: true})
}
