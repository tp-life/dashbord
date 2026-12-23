package books

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/books/contract"
)

// The wire shape of every typed books capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	golden(contract.HighlightsV1.ID+".req", contract.HighlightsReq{Color: "yellow", Query: "q", Limit: 10})
	golden(contract.HighlightsV1.ID+".res", contract.Highlights{Highlights: []contract.Highlight{{
		ID: "h1", BookID: "b1", BookTitle: "书", Chapter: "第一章", Locator: "epubcfi(/6/2)", Exact: "原文", Note: "批注", Color: "yellow", CreatedAt: at,
	}}})
}
