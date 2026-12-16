package collect

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	xhtml "golang.org/x/net/html"
)

// Bookmark files (the "Netscape bookmark" HTML every browser imports and exports) and JSON export.

const (
	maxImportBytes = 32 << 20
	maxImportItems = 50_000
)

type bookmark struct {
	title, url, note string
	folders, tags    []string
	added            time.Time
}

// parseBookmarks reads a bookmark file. The format is unclosed tag soup (<DT><H3>folder</H3><DL>…</DL>),
// so it is read as a token stream with a folder stack instead of as a DOM.
func parseBookmarks(r io.Reader) ([]bookmark, error) {
	z := xhtml.NewTokenizer(r)
	var out []bookmark
	var stack []string // one entry per open <DL>; "" for the root and the browser's own folders
	var text strings.Builder
	pending, builtin := "", false
	inFolder, inLink, inNote := false, false, false
	endNote := func() {
		if inNote && len(out) > 0 {
			out[len(out)-1].note = strings.TrimSpace(text.String())
		}
		inNote = false
	}
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			endNote()
			if err := z.Err(); err != io.EOF {
				return nil, err
			}
			return out, nil
		case xhtml.TextToken:
			if inFolder || inLink || inNote {
				text.Write(z.Text()) // already entity-decoded
			}
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			t := z.Token()
			switch t.Data {
			case "h3":
				endNote()
				inFolder, builtin = true, false
				text.Reset()
				for _, a := range t.Attr {
					if a.Key == "personal_toolbar_folder" || a.Key == "unfiled_bookmarks_folder" {
						builtin = true
					}
				}
			case "dl":
				endNote()
				stack = append(stack, pending)
				pending = ""
			case "a":
				endNote()
				if len(out) >= maxImportItems {
					return nil, fmt.Errorf("%w: 书签超过 %d 条", errBadRequest, maxImportItems)
				}
				b := bookmark{}
				for _, a := range t.Attr {
					switch a.Key {
					case "href":
						b.url = strings.TrimSpace(a.Val)
					case "add_date":
						b.added = bookmarkDate(a.Val)
					case "tags":
						for _, n := range strings.Split(a.Val, ",") {
							if n = strings.TrimSpace(n); n != "" {
								b.tags = append(b.tags, n)
							}
						}
					}
				}
				for _, f := range stack {
					if f != "" {
						b.folders = append(b.folders, f)
					}
				}
				out = append(out, b)
				inLink = true
				text.Reset()
			case "dd":
				// A description belongs to the link right before it; after a folder it is the folder's.
				endNote()
				if pending == "" && len(out) > 0 {
					inNote = true
					text.Reset()
				}
			case "dt":
				endNote()
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "h3":
				if inFolder {
					pending = strings.Join(strings.Fields(text.String()), " ")
					if builtin {
						pending = ""
					}
				}
				inFolder = false
			case "a":
				if inLink {
					out[len(out)-1].title = strings.Join(strings.Fields(text.String()), " ")
				}
				inLink = false
			case "dl":
				endNote()
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				pending = ""
			}
		}
	}
}

// bookmarkDate reads ADD_DATE: Unix seconds, though some tools write milli- or microseconds.
func bookmarkDate(v string) time.Time {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	for n > 1e11 {
		n /= 1000
	}
	t := time.Unix(n, 0).UTC()
	if t.Year() < 1990 || t.After(time.Now().Add(24*time.Hour)) {
		return time.Time{}
	}
	return t
}

// handleImport reads a bookmark file from the request body. ?preview=1 only reports what would happen;
// ?folders=1 turns the folder names into tags.
func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	marks, err := parseBookmarks(http.MaxBytesReader(w, r.Body, maxImportBytes))
	if err != nil {
		writeErr(w, fmt.Errorf("%w: 无法读取书签文件: %v", errBadRequest, err))
		return
	}
	if len(marks) == 0 {
		writeErr(w, fmt.Errorf("%w: 文件里没有书签，请选择浏览器导出的书签 HTML 文件", errBadRequest))
		return
	}
	q := r.URL.Query()
	preview, useFolders := q.Get("preview") == "1", q.Get("folders") == "1"
	type folder struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	folders, at := []folder{}, map[string]int{}
	items := make([]store.CollectImportItem, 0, len(marks))
	for _, b := range marks {
		it := store.CollectImportItem{Title: b.title, URL: b.url, Note: b.note, Tags: b.tags, CreatedAt: b.added, Kind: DetectKind(b.url)}
		for _, f := range b.folders {
			i, ok := at[f]
			if !ok {
				i = len(folders)
				at[f] = i
				folders = append(folders, folder{Name: f})
			}
			folders[i].Count++
		}
		if useFolders {
			it.Tags = append(append([]string{}, b.tags...), b.folders...)
		}
		items = append(items, it)
	}
	res, err := m.st.ImportCollectItems(items, preview)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !preview && res.Imported > 0 {
		m.changed(fmt.Sprintf("导入 %d 条书签", res.Imported))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"result": res, "folders": folders})
}

// exportedItem is one entry of the JSON export: portable fields only, tags by name.
type exportedItem struct {
	ID          string                 `json:"id"`
	Kind        string                 `json:"kind"`
	Title       string                 `json:"title"`
	URL         string                 `json:"url,omitempty"`
	Content     string                 `json:"content,omitempty"`
	Note        string                 `json:"note,omitempty"`
	Source      string                 `json:"source,omitempty"`
	SourceLabel string                 `json:"source_label,omitempty"`
	Tags        []string               `json:"tags"`
	Meta        map[string]any         `json:"meta,omitempty"`
	File        *store.CollectFileMeta `json:"file,omitempty"`
	Pinned      bool                   `json:"pinned,omitempty"`
	Archived    bool                   `json:"archived,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
}

func (m *Module) exportItems() ([]exportedItem, error) {
	tags, err := m.st.ListCollectTags()
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(tags))
	for _, t := range tags {
		names[t.ID] = t.Name
	}
	out := []exportedItem{}
	for cursor := ""; ; {
		items, next, err := m.st.ListCollectItems(store.CollectFilter{Archived: "all", Sort: "created_plain", Limit: 500, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			e := exportedItem{
				ID: it.ID, Kind: it.Kind, Title: it.Title, URL: it.URL, Content: it.Content, Note: it.Note, Source: it.Source,
				SourceLabel: it.SourceLabel, Tags: []string{}, Meta: it.Meta, Pinned: it.Pinned, Archived: it.Archived,
				CreatedAt: it.CreatedAt.UTC(), UpdatedAt: it.UpdatedAt.UTC(),
			}
			for _, id := range it.TagIDs {
				if n := names[id]; n != "" {
					e.Tags = append(e.Tags, n)
				}
			}
			if it.FileSHA256 != "" {
				e.File = &store.CollectFileMeta{SHA256: it.FileSHA256}
				if it.File != nil {
					e.File.Name, e.File.MIME, e.File.Size = it.File.Name, it.File.MIME, it.File.Size
				}
			}
			out = append(out, e)
		}
		if next == "" {
			return out, nil
		}
		cursor = next
	}
}

// handleExport downloads every item outside the recycle bin: ?format=html is a bookmark file of the
// items with a link (excerpts have no place in that format), ?format=json has all fields. Snapshots
// and file content are not included; full recovery is the job of the device backup.
func (m *Module) handleExport(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "html" && format != "json" {
		writeErr(w, fmt.Errorf("%w: 未知导出格式", errBadRequest))
		return
	}
	items, err := m.exportItems()
	if err != nil {
		writeErr(w, err)
		return
	}
	name := "dashbord-收藏-" + time.Now().Format("20060102") + "." + format
	w.Header().Set("Content-Disposition", `attachment; filename="dashbord-collect.`+format+`"; filename*=UTF-8''`+url.PathEscape(name))
	w.Header().Set("Cache-Control", "no-store")
	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"format": "dashbord-collect", "version": 1, "exported_at": time.Now().UTC(), "items": items}); err != nil {
			log.Printf("收藏：导出中断: %v", err)
		}
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, bookmarksHTML(items))
}

func bookmarksHTML(items []exportedItem) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE NETSCAPE-Bookmark-file-1>\n<META HTTP-EQUIV=\"Content-Type\" CONTENT=\"text/html; charset=UTF-8\">\n<TITLE>Bookmarks</TITLE>\n<H1>Bookmarks</H1>\n<DL><p>\n")
	for _, it := range items {
		if it.URL == "" || it.Kind == store.CollectKindText {
			continue
		}
		fmt.Fprintf(&b, "    <DT><A HREF=\"%s\" ADD_DATE=\"%d\"", html.EscapeString(it.URL), it.CreatedAt.Unix())
		if len(it.Tags) > 0 {
			fmt.Fprintf(&b, " TAGS=\"%s\"", html.EscapeString(strings.Join(it.Tags, ",")))
		}
		fmt.Fprintf(&b, ">%s</A>\n", html.EscapeString(it.Title))
		if it.Note != "" {
			fmt.Fprintf(&b, "    <DD>%s\n", html.EscapeString(it.Note))
		}
	}
	b.WriteString("</DL><p>\n")
	return b.String()
}
