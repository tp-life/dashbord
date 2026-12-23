package rss

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/rss/contract"
)

// The wire shape of every typed rss capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	page := contract.PageReq{URL: "https://e.com/a", HTML: "<p>x</p>"}
	golden(contract.ExtractPageV1.ID+".req", contract.PageReq{URL: "https://e.com/a"})
	golden(contract.ExtractPageV1.ID+".res", contract.HTMLRes{HTML: "<p>x</p>"})
	golden(contract.ExtractHTMLV1.ID+".req", page)
	golden(contract.ExtractHTMLV1.ID+".res", contract.HTMLRes{HTML: "<p>x</p>"})
	golden(contract.HTMLToMarkdownV1.ID+".req", page)
	golden(contract.HTMLToMarkdownV1.ID+".res", contract.MarkdownRes{Markdown: "x"})
	golden(contract.SanitizeHTMLV1.ID+".req", page)
	golden(contract.SanitizeHTMLV1.ID+".res", contract.HTMLRes{HTML: "<p>x</p>"})
	golden(contract.ArticleMarkdownV1.ID+".req", contract.ArticleMarkdownReq{ArticleID: "a1", Version: "zh"})
	golden(contract.ArticleMarkdownV1.ID+".res", contract.ArticleMarkdown{ID: "a1", Title: "标题", URL: "https://e.com/a", FeedTitle: "Example", Version: "original", Markdown: "> 来源\n\nx"})
}
