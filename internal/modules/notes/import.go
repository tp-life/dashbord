package notes

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// Import: Markdown files, a folder or a zip become new pages. Existing notes are never changed.
// Folders turn into parent pages (merging with the page of the same name next to them), relative
// images and files are stored like uploads, links between the files become note links.

const (
	maxImportBody    = 512 << 20
	maxImportFiles   = 5000
	maxImportUnpack  = 1 << 30
	maxImportMD      = 4 << 20
	maxImportSkipped = 200
)

type importFile struct {
	path string
	open func() (io.ReadCloser, error)
}

type importSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type importResult struct {
	Created      int          `json:"created"`
	Attachments  int          `json:"attachments"`
	RootIDs      []string     `json:"root_ids"`
	Skipped      []importSkip `json:"skipped"`
	SkippedTotal int          `json:"skipped_total"`
}

func (r *importResult) skip(p, reason string) {
	r.SkippedTotal++
	if len(r.Skipped) < maxImportSkipped {
		r.Skipped = append(r.Skipped, importSkip{p, reason})
	}
}

// importPath cleans a path from an upload or archive; ok is false when it points outside the import.
func importPath(p string) (string, bool) {
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" || strings.HasPrefix(p, "/") || (len(p) > 1 && p[1] == ':') || strings.ContainsRune(p, 0) {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", false
		}
	}
	p = path.Clean(p)
	return p, p != "."
}

// ignoredImportPath: editor settings and system files (.obsidian, .git, __MACOSX, .DS_Store …).
func ignoredImportPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") || seg == "__MACOSX" || seg == "Thumbs.db" || seg == "desktop.ini" {
			return true
		}
	}
	return false
}

func isMarkdownPath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

func zipImportFiles(r io.ReaderAt, size int64) ([]importFile, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("不是有效的 zip 文件: %w", err)
	}
	if len(zr.File) > maxImportFiles {
		return nil, fmt.Errorf("压缩包内的文件超过 %d 个", maxImportFiles)
	}
	var out []importFile
	var total uint64
	for _, f := range zr.File {
		name := f.Name
		if f.NonUTF8 && !utf8.ValidString(name) {
			// Archives made on Chinese Windows.
			if s, err := simplifiedchinese.GB18030.NewDecoder().String(name); err == nil {
				name = s
			}
		}
		p, ok := importPath(name)
		if !ok {
			return nil, fmt.Errorf("压缩包包含非法路径 %q", name)
		}
		mode := f.Mode()
		if mode.IsDir() || strings.HasSuffix(name, "/") {
			continue
		}
		if mode&fs.ModeType != 0 {
			return nil, fmt.Errorf("压缩包包含不允许的链接或特殊文件 %q", name)
		}
		if total += f.UncompressedSize64; total > maxImportUnpack || f.UncompressedSize64 > maxImportUnpack {
			return nil, fmt.Errorf("压缩包解压后超过 %d MB", maxImportUnpack>>20)
		}
		out = append(out, importFile{path: p, open: f.Open})
	}
	return out, nil
}

// POST /notes/import (multipart): "files" with a matching "paths" value each (folder uploads), or
// zip files; optional parent_id.
func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBody)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			err = fmt.Errorf("一次最多导入 %d MB", maxImportBody>>20)
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	defer r.MultipartForm.RemoveAll()
	uploads, paths := r.MultipartForm.File["files"], r.MultipartForm.Value["paths"]
	if len(uploads) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("没有选择文件"))
		return
	}
	parent := r.FormValue("parent_id")
	if parent != "" {
		p, err := m.st.GetNote(parent)
		if err != nil || p.DeletedAt != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("上级页面不存在"))
			return
		}
		if anc, err := m.st.FindLockedAncestor(parent); err != nil || anc != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("不能导入到加密页面下，请先导入到其他位置再移动"))
			return
		}
	}
	var files []importFile
	for i, h := range uploads {
		if strings.EqualFold(path.Ext(h.Filename), ".zip") && len(uploads) == 1 {
			f, err := h.Open()
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			defer f.Close()
			if files, err = zipImportFiles(f, h.Size); err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			break
		}
		name := h.Filename
		if i < len(paths) && paths[i] != "" {
			name = paths[i]
		}
		p, ok := importPath(name)
		if !ok {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("非法路径 %q", name))
			return
		}
		files = append(files, importFile{path: p, open: openPart(h)})
	}
	if len(files) > maxImportFiles {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("一次最多导入 %d 个文件", maxImportFiles))
		return
	}
	res, err := m.importFiles(r.Context(), files, parent)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if res.Created > 0 {
		m.changed("")
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func openPart(h *multipart.FileHeader) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return h.Open() }
}

type importPage struct {
	id      string
	key     string // path without extension; also the folder of its sub-pages
	file    string // "" for a folder without a page of its own
	fm      noteFrontMatter
	body    string
	created time.Time
}

type importer struct {
	m     *Module
	ctx   context.Context
	res   *importResult
	files map[string]importFile
	names map[string]string // lower-case base name → path, "" when ambiguous (for [[wiki links]])
	pages map[string]*importPage
	byMD  map[string]*importPage
	urls  map[string]string // stored attachments
	read  int64
}

func (im *importer) load(p string, limit int64) ([]byte, error) {
	rc, err := im.files[p].open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if left := maxImportUnpack - im.read; left < limit {
		limit = left
	}
	// Sizes declared in an archive are not trusted: count what is really read.
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	im.read += int64(len(b))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("文件过大")
	}
	return b, nil
}

func (m *Module) importFiles(ctx context.Context, files []importFile, parent string) (*importResult, error) {
	im := &importer{m: m, ctx: ctx, res: &importResult{RootIDs: []string{}, Skipped: []importSkip{}},
		files: map[string]importFile{}, names: map[string]string{}, pages: map[string]*importPage{}, byMD: map[string]*importPage{}, urls: map[string]string{}}
	var order []string
	for _, f := range files {
		if ignoredImportPath(f.path) || f.path == exportReadme {
			continue
		}
		if _, dup := im.files[f.path]; dup {
			im.res.skip(f.path, "路径重复")
			continue
		}
		im.files[f.path] = f
		order = append(order, f.path)
		base := strings.ToLower(path.Base(f.path))
		if _, dup := im.names[base]; dup {
			im.names[base] = ""
		} else {
			im.names[base] = f.path
		}
	}
	sort.Strings(order)
	for _, p := range order {
		if isMarkdownPath(p) {
			im.addPage(p)
		}
	}
	if len(im.pages) == 0 {
		if len(im.res.Skipped) > 0 {
			return im.res, nil
		}
		return nil, errors.New("没有找到 .md 文件")
	}
	if err := im.create(parent); err != nil {
		return nil, err
	}
	for _, p := range order {
		if im.urls[p] == "" && !isMarkdownPath(p) && !isDiagramArchivePath(p) {
			im.res.skip(p, "没有页面引用这个文件")
		}
	}
	return im.res, nil
}

// addPage parses one Markdown file and makes sure its folders have pages.
func (im *importer) addPage(p string) {
	b, err := im.load(p, maxImportMD)
	if err != nil {
		im.res.skip(p, err.Error())
		return
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(b) {
		s, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b)
		if err != nil || bytes.ContainsRune(s, utf8.RuneError) {
			im.res.skip(p, "不是 UTF-8 文本")
			return
		}
		b = s
	}
	key := strings.TrimSuffix(p, path.Ext(p))
	if pg := im.pages[key]; pg != nil && pg.file != "" {
		key = p // a.md next to a.markdown
	}
	pg := im.page(key)
	pg.file = p
	var extra string
	pg.fm, extra, pg.body = splitFrontMatter(strings.ReplaceAll(string(b), "\r\n", "\n"))
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, pg.fm.Created); err == nil && t.Year() > 1970 {
			pg.created = t.UTC()
			break
		}
	}
	if pg.fm.Title == "" {
		pg.fm.Title = path.Base(strings.TrimSuffix(p, path.Ext(p)))
	}
	// "# 标题" repeated as the first line.
	first, rest, _ := strings.Cut(strings.TrimLeft(pg.body, "\n"), "\n")
	if h, ok := strings.CutPrefix(first, "# "); ok && strings.TrimSpace(h) == strings.TrimSpace(pg.fm.Title) {
		pg.body = strings.TrimLeft(rest, "\n")
	}
	pg.body = extra + pg.body
	im.byMD[p] = pg
}

func (im *importer) page(key string) *importPage {
	if pg := im.pages[key]; pg != nil {
		return pg
	}
	pg := &importPage{id: uuid.NewString(), key: key, fm: noteFrontMatter{Title: path.Base(key)}}
	im.pages[key] = pg
	if dir := path.Dir(key); dir != "." {
		im.page(dir)
	}
	return pg
}

// splitFrontMatter reads a YAML header. Fields Dashbord does not know stay in the page as a code
// block so nothing is lost; a header that is not valid YAML is left as it is.
func splitFrontMatter(s string) (fm noteFrontMatter, extra, text string) {
	body, ok := strings.CutPrefix(s, "---\n")
	if !ok {
		return fm, "", s
	}
	head, rest, ok := strings.Cut("\n"+body, "\n---\n")
	if !ok {
		if head, ok = strings.CutSuffix("\n"+body, "\n---"); !ok {
			return fm, "", s
		}
		rest = ""
	}
	var doc yaml.Node
	if yaml.Unmarshal([]byte(head), &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fm, "", s
	}
	root := doc.Content[0]
	other := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		scalar := v.Kind == yaml.ScalarNode
		switch name := strings.ToLower(k.Value); {
		case name == "title" && scalar:
			fm.Title = strings.TrimSpace(v.Value)
		case name == "icon" && scalar && utf8.RuneCountInString(v.Value) <= 8:
			fm.Icon = v.Value
		case name == "order" && scalar && v.Decode(&fm.Order) == nil:
		case (name == "created" || name == "date") && scalar && fm.Created == "":
			fm.Created = strings.TrimSpace(v.Value)
		case name == "tags" || name == "tag":
			if scalar {
				fm.Tags = append(fm.Tags, strings.FieldsFunc(v.Value, func(r rune) bool { return r == ',' || r == '，' || r == ' ' })...)
			} else {
				for _, t := range v.Content {
					fm.Tags = append(fm.Tags, t.Value)
				}
			}
		default:
			other.Content = append(other.Content, k, v)
		}
	}
	if len(other.Content) > 0 {
		if b, err := yaml.Marshal(other); err == nil {
			extra = "```yaml\n" + string(b) + "```\n\n"
		}
	}
	return fm, extra, strings.TrimLeft(rest, "\n")
}

func (im *importer) create(parent string) error {
	kids := map[string][]*importPage{}
	for _, pg := range im.pages {
		kids[path.Dir(pg.key)] = append(kids[path.Dir(pg.key)], pg)
	}
	base := im.m.st.LastNoteSort(parent)
	var walk func(dir, parentID string, base int) error
	walk = func(dir, parentID string, base int) error {
		list := kids[dir]
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.fm.Order != b.fm.Order && a.fm.Order > 0 && b.fm.Order > 0 {
				return a.fm.Order < b.fm.Order
			}
			return a.key < b.key
		})
		for i, pg := range list {
			if err := im.ctx.Err(); err != nil {
				return err
			}
			n := store.Note{
				ID: pg.id, ParentID: parentID, Title: truncateTitle(pg.fm.Title), Icon: pg.fm.Icon, Tags: pg.fm.Tags,
				Content: im.rewrite(pg), SortOrder: base + (i+1)*store.NoteSortStep, CreatedAt: pg.created,
			}
			if _, err := im.m.st.CreateNoteWithID(n); err != nil {
				im.res.skip(pg.key, err.Error())
				continue // its sub-pages have no place to go
			}
			im.res.Created++
			if dir == "." {
				im.res.RootIDs = append(im.res.RootIDs, pg.id)
			}
			if err := walk(pg.key, pg.id, 0); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(".", parent, base)
}

func truncateTitle(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
}

var (
	mdTargetRe   = regexp.MustCompile(`\]\(\s*(<[^>\n]+>|[^\s()<>]+(?:\([^\s()]*\)[^\s()]*)*)(\s+"[^"\n]*"|\s+'[^'\n]*')?\s*\)`)
	importAttrRe = regexp.MustCompile(`\b([a-z][a-z-]*)="([^"\n]+)"`)
	wikiRe       = regexp.MustCompile(`(!?)\[\[([^\[\]|#\n]*)(#[^\[\]|\n]*)?(?:\|([^\[\]\n]*))?\]\]`)
	fenceRe      = regexp.MustCompile("^ {0,3}(```+|~~~+)")
)

// rewrite points the links of a page at what was imported, outside fenced code.
func (im *importer) rewrite(pg *importPage) string {
	if pg.body == "" {
		return ""
	}
	var out, text strings.Builder
	fence := ""
	flush := func() {
		out.WriteString(im.rewriteText(pg, text.String()))
		text.Reset()
	}
	for _, line := range strings.SplitAfter(pg.body, "\n") {
		mark := ""
		if m := fenceRe.FindStringSubmatch(line); m != nil {
			mark = m[1]
		}
		switch {
		case fence == "" && mark != "":
			flush()
			fence = mark
			out.WriteString(line)
		case fence != "":
			out.WriteString(line)
			if mark != "" && mark[0] == fence[0] && len(mark) >= len(fence) && strings.TrimSpace(line) == mark {
				fence = ""
			}
		default:
			text.WriteString(line)
		}
	}
	flush()
	return out.String()
}

func (im *importer) rewriteText(pg *importPage, s string) string {
	dir := path.Dir(pg.file)
	s = wikiRe.ReplaceAllStringFunc(s, func(link string) string {
		g := wikiRe.FindStringSubmatch(link)
		name := strings.TrimSpace(g[2])
		p := im.findWiki(dir, name)
		if p == "" {
			return link
		}
		label := strings.TrimSpace(g[4])
		to := im.target(pg, p)
		if to == "" {
			return link
		}
		if g[1] == "!" && !isMarkdownPath(p) {
			// ![[image.png|300]]: the part after | is a width.
			if strings.Trim(label, "0123456789x") == "" {
				label = path.Base(p)
			}
			if _, isImg := imageExt[mimeForExt(path.Ext(p))]; isImg {
				return "![" + label + "](" + to + ")"
			}
		}
		if label == "" {
			label = path.Base(name)
		}
		return "[" + label + "](" + to + ")"
	})
	s = mdTargetRe.ReplaceAllStringFunc(s, func(link string) string {
		g := mdTargetRe.FindStringSubmatch(link)
		raw := strings.TrimSuffix(strings.TrimPrefix(g[1], "<"), ">")
		if to := im.resolve(pg, dir, raw, true); to != "" {
			return "](" + to + g[2] + ")"
		}
		return link
	})
	return importAttrRe.ReplaceAllStringFunc(s, func(attr string) string {
		g := importAttrRe.FindStringSubmatch(attr)
		if g[1] == "data-diagram" {
			if newID := im.importDiagram(pg, html.UnescapeString(g[2])); newID != "" {
				return `data-diagram="` + html.EscapeString(newID) + `"`
			}
			return attr
		}
		if to := im.resolve(pg, dir, html.UnescapeString(g[2]), g[1] == "src"); to != "" {
			return g[1] + `="` + html.EscapeString(to) + `"`
		}
		return attr
	})
}

func isDiagramArchivePath(p string) bool {
	return strings.HasPrefix(p, "diagrams/") && (strings.HasSuffix(p, ".x6.json") || strings.HasSuffix(p, excalidrawExt) || strings.HasSuffix(p, ".svg"))
}

// importDiagram restores a diagram exported in diagrams/<oldID>.excalidraw (or .x6.json for older
// scenes, + optional .svg) under a
// fresh UUID so re-importing never overwrites existing diagrams.
func (im *importer) importDiagram(pg *importPage, oldID string) string {
	oldID = strings.TrimSpace(oldID)
	if !diagramIDValRe.MatchString(oldID) {
		return ""
	}
	jsonPath := "diagrams/" + oldID + excalidrawExt
	if _, ok := im.files[jsonPath]; !ok {
		jsonPath = "diagrams/" + oldID + ".x6.json"
	}
	if mapped, done := im.urls[jsonPath]; done {
		return mapped
	}
	if _, ok := im.files[jsonPath]; !ok {
		return ""
	}
	im.urls[jsonPath] = ""
	raw, err := im.load(jsonPath, maxDiagramHTTPBody)
	if err != nil {
		im.res.skip(jsonPath, err.Error())
		return ""
	}
	var payload diagramFileMeta
	if strings.HasSuffix(jsonPath, excalidrawExt) {
		payload, err = parseExcalidrawFile(raw)
	} else {
		err = json.Unmarshal(raw, &payload)
	}
	if err != nil {
		im.res.skip(jsonPath, "画板 JSON 格式无效")
		return ""
	}
	svgPath := "diagrams/" + oldID + ".svg"
	var svg string
	if _, ok := im.files[svgPath]; ok {
		if sb, err := im.load(svgPath, 2<<20); err == nil {
			svg = SanitizeSVG(string(sb))
		}
		im.urls[svgPath] = "imported"
	}
	created, err := im.m.st.CreateNoteDiagram(store.NoteDiagram{
		NoteID:     pg.id,
		Title:      payload.Title,
		Kind:       payload.Kind,
		SceneJSON:  payload.Scene,
		PreviewSVG: svg,
		Width:      payload.Width,
		Height:     payload.Height,
	})
	if err != nil {
		im.res.skip(jsonPath, err.Error())
		return ""
	}
	im.urls[jsonPath] = created.ID
	im.res.Attachments++
	return created.ID
}

// resolve maps a relative address to the imported page or file it names; "" leaves the link alone.
func (im *importer) resolve(pg *importPage, dir, raw string, report bool) string {
	if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, localAssetPrefix) {
		return ""
	}
	if i := strings.IndexAny(raw, ":/?#"); i > 0 && raw[i] == ':' {
		return "" // https:, mailto:, data: …
	}
	addr, _, _ := strings.Cut(raw, "#")
	query := ""
	if i := strings.IndexByte(addr, '?'); i >= 0 {
		addr, query = addr[:i], addr[i:]
	}
	if un, err := url.PathUnescape(addr); err == nil {
		addr = un
	}
	p := path.Join(dir, addr)
	if strings.HasPrefix(addr, "/") {
		p = strings.TrimPrefix(path.Clean(addr), "/")
	}
	if _, ok := im.files[p]; !ok {
		if report && path.Ext(addr) != "" {
			im.res.skip(pg.file, "链接的文件不存在："+raw)
		}
		return ""
	}
	to := im.target(pg, p)
	if to != "" && strings.HasPrefix(to, localAssetPrefix) {
		to += query
	}
	return to
}

func (im *importer) findWiki(dir, name string) string {
	if name == "" {
		return ""
	}
	for _, c := range []string{path.Join(dir, name), path.Clean(name)} {
		for _, ext := range []string{"", ".md", ".markdown"} {
			if _, ok := im.files[c+ext]; ok {
				return c + ext
			}
		}
	}
	base := strings.ToLower(path.Base(name))
	if p := im.names[base]; p != "" {
		return p
	}
	return im.names[base+".md"]
}

func (im *importer) target(pg *importPage, p string) string {
	if isMarkdownPath(p) {
		if to := im.byMD[p]; to != nil {
			return "#notes/" + to.id
		}
		return ""
	}
	if u, done := im.urls[p]; done {
		return u
	}
	im.urls[p] = ""
	b, err := im.load(p, maxAttachmentBytes)
	if err == nil {
		var att UploadedAttachment
		if att, err = im.m.storeAttachment(im.ctx, b, path.Base(p), "", ""); err == nil {
			im.urls[p] = att.URL
			im.res.Attachments++
			return att.URL
		}
	}
	im.res.skip(p, err.Error())
	return ""
}
