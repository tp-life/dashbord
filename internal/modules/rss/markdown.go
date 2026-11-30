package rss

import (
	"regexp"
	"strings"
	"sync"

	"dashbord/internal/store"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
)

var (
	convOnce sync.Once
	conv     *converter.Converter
	blankRe  = regexp.MustCompile(`\n{3,}`)
)

// htmlToMarkdown converts sanitized article HTML to GitHub-flavoured Markdown (the notes format).
func htmlToMarkdown(h string) string {
	convOnce.Do(func() {
		conv = converter.NewConverter(converter.WithPlugins(
			base.NewBasePlugin(),
			commonmark.NewCommonmarkPlugin(),
			table.NewTablePlugin(),
			strikethrough.NewStrikethroughPlugin(),
		))
	})
	md, err := conv.ConvertString(h)
	if err != nil {
		return plainText(h)
	}
	return strings.TrimSpace(blankRe.ReplaceAllString(md, "\n\n"))
}

// articleMarkdown is the article as a Markdown document with a source line (for notes).
func articleMarkdown(a *store.RSSArticle, body string) string {
	var b strings.Builder
	b.WriteString("> 来源：")
	if a.URL != "" {
		b.WriteString("[" + escapeMDLink(a.FeedTitle) + "](" + a.URL + ")")
	} else {
		b.WriteString(a.FeedTitle)
	}
	if a.Author != "" {
		b.WriteString(" · " + a.Author)
	}
	if a.PublishedAt != nil {
		b.WriteString(" · " + a.PublishedAt.Local().Format("2006-01-02"))
	}
	b.WriteString("\n\n")
	b.WriteString(htmlToMarkdown(body))
	return b.String()
}

func escapeMDLink(s string) string {
	return strings.NewReplacer("[", "\\[", "]", "\\]").Replace(s)
}
