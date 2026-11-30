package rss

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/internal/store"

	"golang.org/x/net/html/charset"
)

type opmlDoc struct {
	XMLName xml.Name    `xml:"opml"`
	Version string      `xml:"version,attr"`
	Title   string      `xml:"head>title"`
	Created string      `xml:"head>dateCreated,omitempty"`
	Body    []opmlEntry `xml:"body>outline"`
}

type opmlEntry struct {
	Text     string      `xml:"text,attr"`
	Title    string      `xml:"title,attr,omitempty"`
	Type     string      `xml:"type,attr,omitempty"`
	XMLURL   string      `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string      `xml:"htmlUrl,attr,omitempty"`
	Children []opmlEntry `xml:"outline"`
}

// opmlFeed is one subscription read from an OPML file.
type opmlFeed struct {
	Title, URL, Site, Folder string
}

// parseOPML returns the feeds of an OPML document; nested outlines become folders (the innermost
// named outline wins).
func parseOPML(data []byte) ([]opmlFeed, error) {
	var doc opmlDoc
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.CharsetReader = charset.NewReaderLabel
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("不是有效的 OPML 文件: %w", err)
	}
	var out []opmlFeed
	var walk func(list []opmlEntry, folder string)
	walk = func(list []opmlEntry, folder string) {
		for _, e := range list {
			name := strings.TrimSpace(e.Title)
			if name == "" {
				name = strings.TrimSpace(e.Text)
			}
			if u := strings.TrimSpace(e.XMLURL); u != "" {
				out = append(out, opmlFeed{Title: name, URL: u, Site: strings.TrimSpace(e.HTMLURL), Folder: folder})
			}
			if len(e.Children) > 0 {
				walk(e.Children, name)
			}
		}
	}
	walk(doc.Body, "")
	if len(out) == 0 {
		return nil, errors.New("OPML 文件里没有订阅")
	}
	return out, nil
}

// buildOPML exports the RSS subscriptions grouped by folder. Qiaomu channels have no feed URL
// other readers could use, so they are left out.
func buildOPML(feeds []store.RSSFeed) ([]byte, error) {
	doc := opmlDoc{Version: "2.0", Title: "Dashbord 订阅", Created: time.Now().UTC().Format(time.RFC1123Z)}
	folders := map[string]int{}
	for _, f := range feeds {
		if f.Kind != store.FeedKindRSS {
			continue
		}
		e := opmlEntry{Text: f.Title, Title: f.Title, Type: "rss", XMLURL: f.URL, HTMLURL: f.SiteURL}
		if e.Text == "" {
			e.Text = f.URL
		}
		if f.Folder == "" {
			doc.Body = append(doc.Body, e)
			continue
		}
		i, ok := folders[f.Folder]
		if !ok {
			doc.Body = append(doc.Body, opmlEntry{Text: f.Folder, Title: f.Folder})
			i = len(doc.Body) - 1
			folders[f.Folder] = i
		}
		doc.Body[i].Children = append(doc.Body[i].Children, e)
	}
	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}
