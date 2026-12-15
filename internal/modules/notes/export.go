package notes

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"go.yaml.in/yaml/v3"
)

// Export: a zip of Markdown files laid out like the page tree. "标题.md" holds a page and the folder
// "标题/" next to it its sub-pages; attachments go to assets/. Importing the zip gives the same tree.

const exportReadme = "导出说明.txt"

// noteFrontMatter is written at the top of exported pages and read back by the import.
type noteFrontMatter struct {
	Title   string   `yaml:"title"`
	Icon    string   `yaml:"icon,omitempty"`
	Tags    []string `yaml:"tags,omitempty,flow"`
	Created string   `yaml:"created,omitempty"`
	Order   int      `yaml:"order,omitempty"`
}

// exportFileName makes a title usable as a file name on every system.
func exportFileName(title string) string {
	s := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|#%[]`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(title))
	if rs := []rune(s); len(rs) > 60 {
		s = string(rs[:60])
	}
	s = strings.Trim(s, " .")
	if s == "" {
		s = "无标题"
	}
	// Device names Windows refuses.
	switch u := strings.ToUpper(s); {
	case u == "CON" || u == "PRN" || u == "AUX" || u == "NUL",
		len(u) == 4 && (strings.HasPrefix(u, "COM") || strings.HasPrefix(u, "LPT")) && u[3] >= '0' && u[3] <= '9':
		s = "_" + s
	}
	return s
}

// relLink is the address of file to as seen from a page in directory dir, escaped for Markdown.
func relLink(dir, to string) string {
	from, dst := strings.Split(dir, "/"), strings.Split(to, "/")
	if dir == "" {
		from = nil
	}
	for len(from) > 0 && len(dst) > 1 && from[0] == dst[0] {
		from, dst = from[1:], dst[1:]
	}
	parts := make([]string, 0, len(from)+len(dst))
	for range from {
		parts = append(parts, "..")
	}
	for _, p := range dst {
		parts = append(parts, strings.NewReplacer("(", "%28", ")", "%29").Replace(url.PathEscape(p)))
	}
	return strings.Join(parts, "/")
}

type exportPage struct {
	note  store.Note
	dir   string // folder holding the file, "" for the top
	file  string
	order int
}

// exportPages lays out root (or every page when root is "") and returns the pages to write and the
// encrypted ones left out.
func exportPages(all []store.Note, root string) (pages []exportPage, locked []string) {
	byID := map[string]store.Note{}
	for _, n := range all {
		byID[n.ID] = n
	}
	kids := map[string][]store.Note{}
	for _, n := range all {
		parent := n.ParentID
		if _, ok := byID[parent]; !ok {
			parent = ""
		}
		kids[parent] = append(kids[parent], n)
	}
	for _, l := range kids {
		sort.Slice(l, func(i, j int) bool {
			if l[i].SortOrder != l[j].SortOrder {
				return l[i].SortOrder < l[j].SortOrder
			}
			return l[i].CreatedAt.Before(l[j].CreatedAt)
		})
	}
	seen := map[string]bool{}
	var walk func(list []store.Note, dir string)
	walk = func(list []store.Note, dir string) {
		taken := map[string]bool{}
		if dir == "" {
			taken["assets"], taken[strings.TrimSuffix(exportReadme, ".txt")] = true, true
		}
		for i, n := range list {
			if seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			base := exportFileName(n.Title)
			name := base
			for k := 2; taken[strings.ToLower(name)]; k++ {
				name = fmt.Sprintf("%s (%d)", base, k)
			}
			taken[strings.ToLower(name)] = true
			if n.Locked {
				locked = append(locked, path.Join(dir, titleOr(n.Title)))
			} else {
				pages = append(pages, exportPage{note: n, dir: dir, file: path.Join(dir, name+".md"), order: i + 1})
			}
			walk(kids[n.ID], path.Join(dir, name))
		}
	}
	if root != "" {
		walk([]store.Note{byID[root]}, "")
		return pages, locked
	}
	walk(kids[""], "")
	// Pages moved under each other on two devices hang from nothing: still export them.
	for _, n := range all {
		if !seen[n.ID] {
			walk([]store.Note{n}, "")
		}
	}
	return pages, locked
}

// GET /notes/export?root=<id>: all pages, or one with its sub-pages.
func (m *Module) handleExport(w http.ResponseWriter, r *http.Request) {
	all, err := m.st.ListNotesForExport()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	root := r.URL.Query().Get("root")
	name := "笔记"
	if root != "" {
		found := false
		for _, n := range all {
			if n.ID == root {
				found, name = true, exportFileName(n.Title)
			}
		}
		if !found {
			httpx.WriteErr(w, http.StatusNotFound, store.ErrNotFound)
			return
		}
	}
	pages, locked := exportPages(all, root)
	if len(pages) == 0 {
		msg := "没有可以导出的笔记"
		if len(locked) > 0 {
			msg = "加密笔记不会导出，请先移除密码"
		}
		httpx.WriteErr(w, http.StatusBadRequest, errors.New(msg))
		return
	}
	now := time.Now()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + "-" + now.Format("20060102") + ".zip"}))
	w.Header().Set("Cache-Control", "no-store")
	// Once the body has started an error can only cut the download short, which makes the zip invalid.
	if err := m.writeExport(w, pages, locked, now); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (m *Module) writeExport(out io.Writer, pages []exportPage, locked []string, now time.Time) error {
	zw := zip.NewWriter(out)
	files := map[string]string{}
	for _, p := range pages {
		files[p.note.ID] = p.file
	}
	assets, missing := map[string]bool{}, []string{}
	diagramIDs := map[string]bool{}
	for _, p := range pages {
		body := store.MapNoteLinks(p.note.Content, func(id string) string {
			if f := files[id]; f != "" {
				return relLink(p.dir, f)
			}
			return ""
		})
		for _, a := range localAssets(body) {
			assets[a] = true
		}
		for _, did := range extractDiagramIDs(body) {
			diagramIDs[did] = true
		}
		body = localAssetRe.ReplaceAllStringFunc(body, func(u string) string {
			return relLink(p.dir, "assets/"+strings.TrimPrefix(u, localAssetPrefix))
		})
		fm, err := yaml.Marshal(noteFrontMatter{
			Title: p.note.Title, Icon: p.note.Icon, Tags: p.note.Tags,
			Created: p.note.CreatedAt.UTC().Format(time.RFC3339), Order: p.order,
		})
		if err != nil {
			return err
		}
		f, err := zw.CreateHeader(&zip.FileHeader{Name: p.file, Method: zip.Deflate, Modified: p.note.UpdatedAt})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(f, "---\n"+string(fm)+"---\n\n"+strings.TrimRight(body, "\n")+"\n"); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(assets))
	for a := range assets {
		names = append(names, a)
	}
	sort.Strings(names)
	written := 0
	for _, a := range names {
		src, err := m.openAsset(a)
		if err != nil {
			missing = append(missing, a)
			continue
		}
		f, err := zw.CreateHeader(&zip.FileHeader{Name: "assets/" + a, Method: zip.Store, Modified: now})
		if err == nil {
			_, err = io.Copy(f, src)
		}
		src.Close()
		if err != nil {
			return err
		}
		written++
	}
	diagramsWritten := 0
	if len(diagramIDs) > 0 {
		ids := make([]string, 0, len(diagramIDs))
		for id := range diagramIDs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if rows, err := m.st.ListNoteDiagramsByIDs(ids); err == nil {
			for _, id := range ids {
				d, ok := rows[id]
				if !ok || d.Locked {
					continue
				}
				name, body := "diagrams/"+d.ID+".x6.json", []byte(nil)
				if d.Kind == store.DiagramKindExcalidraw {
					// A regular .excalidraw file, so it also opens in any other Excalidraw.
					name = "diagrams/" + d.ID + excalidrawExt
					body, err = excalidrawFile(d)
				} else {
					body, err = json.Marshal(struct {
						ID     string `json:"id"`
						Title  string `json:"title"`
						Kind   string `json:"kind"`
						Scene  string `json:"scene"`
						Width  int    `json:"width"`
						Height int    `json:"height"`
					}{ID: d.ID, Title: d.Title, Kind: d.Kind, Scene: d.SceneJSON, Width: d.Width, Height: d.Height})
				}
				if err != nil {
					return err
				}
				jf, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: d.UpdatedAt})
				if err != nil {
					return err
				}
				if _, err := jf.Write(body); err != nil {
					return err
				}
				if svg := SanitizeSVG(d.PreviewSVG); svg != "" {
					sf, err := zw.CreateHeader(&zip.FileHeader{Name: "diagrams/" + d.ID + ".svg", Method: zip.Deflate, Modified: d.UpdatedAt})
					if err != nil {
						return err
					}
					if _, err := io.WriteString(sf, svg); err != nil {
						return err
					}
				}
				diagramsWritten++
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "导出时间：%s\n页面：%d 篇\n附件：%d 个\n画板：%d 张\n", now.Format("2006-01-02 15:04"), len(pages), written, diagramsWritten)
	b.WriteString("\n每个页面是一个 .md 文件，子页面在同名文件夹中，附件在 assets 文件夹中，绘图画板在 diagrams 文件夹中。\n图床上的图片保留原来的网址，没有打包。\n")
	if len(locked) > 0 {
		fmt.Fprintf(&b, "\n以下 %d 篇加密笔记没有导出：\n", len(locked))
		for _, t := range locked {
			b.WriteString("- " + t + "\n")
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(&b, "\n以下附件在本机找不到：\n- %s\n", strings.Join(missing, "\n- "))
	}
	f, err := zw.Create(exportReadme)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, b.String()); err != nil {
		return err
	}
	return zw.Close()
}
