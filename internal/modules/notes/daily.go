package notes

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

// Daily notes and flash notes (docs/plans/clipper.md §3.5). The folder page and each day's note
// have deterministic IDs (store.DailyNotesRootID / DailyNoteID), so appends from two offline devices
// on the same day land in one note after sync. Appending reuses Append (appendMu + revision
// snapshot "外部追加").

// FlashNote is one flash note to append; every field is optional except that something must be
// said (quote, note or markdown).
type FlashNote struct {
	Date     string `json:"date"`     // YYYY-MM-DD in the client's time zone; default: server today
	Time     string `json:"time"`     // HH:MM in the client's time zone; default: server now
	Title    string `json:"title"`    // source page / video title
	URL      string `json:"url"`      // source URL (may carry a video time)
	Site     string `json:"site"`     // site name or host
	Quote    string `json:"quote"`    // selected text / frame image as Markdown, rendered as a quote
	Note     string `json:"note"`     // the user's own thought
	Markdown string `json:"markdown"` // raw Markdown appended as is (instead of the template)
}

var hhmmRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func (f *FlashNote) normalize(now time.Time) error {
	f.Date = strings.TrimSpace(f.Date)
	if f.Date == "" {
		f.Date = now.Format("2006-01-02")
	} else if !store.ValidDailyDate(f.Date) {
		return errors.New("日期格式应为 YYYY-MM-DD")
	}
	f.Time = strings.TrimSpace(f.Time)
	if f.Time == "" {
		f.Time = now.Format("15:04")
	} else if !hhmmRe.MatchString(f.Time) {
		return errors.New("时间格式应为 HH:MM")
	}
	f.URL = strings.TrimSpace(f.URL)
	if f.URL != "" && !strings.HasPrefix(f.URL, "http://") && !strings.HasPrefix(f.URL, "https://") {
		f.URL = ""
	}
	f.Title = strings.Join(strings.Fields(f.Title), " ")
	if utf8.RuneCountInString(f.Title) > 200 {
		f.Title = string([]rune(f.Title)[:200])
	}
	f.Site = strings.TrimSpace(f.Site)
	if strings.TrimSpace(f.Quote) == "" && strings.TrimSpace(f.Note) == "" && strings.TrimSpace(f.Markdown) == "" {
		return errors.New("没有要记下的内容")
	}
	return nil
}

var (
	blankRunRe  = regexp.MustCompile(`\n{3,}`)
	emptyLinkRe = regexp.MustCompile(`\[([^\]]*)\]\(\)`)
)

// RenderFlashNote fills the template. {{quote}} becomes a Markdown quote; a link with an empty URL
// collapses to its text, and runs of blank lines left by empty variables collapse to one.
func RenderFlashNote(tpl string, f FlashNote) string {
	if strings.TrimSpace(f.Markdown) != "" {
		return strings.TrimSpace(f.Markdown)
	}
	title := f.Title
	if title == "" {
		title = "随手闪记"
	}
	var quote string
	if q := strings.TrimSpace(f.Quote); q != "" {
		lines := strings.Split(q, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight("> "+l, " ")
		}
		quote = strings.Join(lines, "\n")
	}
	esc := strings.NewReplacer("[", "\\[", "]", "\\]")
	out := strings.NewReplacer(
		"{{time}}", f.Time,
		"{{date}}", f.Date,
		"{{title}}", esc.Replace(title),
		"{{url}}", f.URL,
		"{{site}}", f.Site,
		"{{quote}}", quote,
		"{{note}}", strings.TrimSpace(f.Note),
	).Replace(tpl)
	out = emptyLinkRe.ReplaceAllString(out, "$1")
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	out = strings.Join(lines, "\n")
	// A quote directly followed by text would merge into it: keep a blank line after the quote.
	if quote != "" {
		out = strings.Replace(out, quote+"\n", quote+"\n\n", 1)
	}
	return strings.TrimSpace(blankRunRe.ReplaceAllString(out, "\n\n"))
}

// EnsureDailyNote returns the note for date, creating the folder page and the note when missing.
// A daily note found in the trash is restored. When the folder page is locked or in the trash the
// day's note is created at the top level instead.
func (m *Module) EnsureDailyNote(date string) (*store.Note, error) {
	if m.IsEnabled != nil && !m.IsEnabled() {
		return nil, module.ErrModuleDisabled
	}
	if !store.ValidDailyDate(date) {
		return nil, errors.New("日期格式应为 YYYY-MM-DD")
	}
	id := store.DailyNoteID(date)
	if n, err := m.st.GetNote(id); err == nil && n != nil {
		if n.DeletedAt != nil {
			if _, err := m.st.RestoreTrashBatch(n.TrashBatch); err != nil {
				return nil, err
			}
			m.changed(n.ID)
			return m.st.GetNote(id)
		}
		return n, nil
	}
	cfg, _ := m.st.GetNotesSettings()
	parent := store.DailyNotesRootID()
	root, err := m.CreateFromMarkdownWithID(parent, "", cfg.DailyFolderTitleOr(), "", false, "每日笔记")
	if err != nil {
		return nil, err
	}
	if root.DeletedAt != nil || root.Locked {
		parent = ""
	} else if anc, err := m.st.FindLockedAncestor(parent); err != nil || anc != nil {
		parent = ""
	}
	return m.CreateFromMarkdownWithID(id, parent, date, "", false, "每日笔记")
}

// AppendFlashNote renders f with the configured template and appends it to the day's note.
func (m *Module) AppendFlashNote(r *http.Request, f *FlashNote) (*store.Note, error) {
	if err := f.normalize(time.Now()); err != nil {
		return nil, err
	}
	n, err := m.EnsureDailyNote(f.Date)
	if err != nil {
		return nil, err
	}
	cfg, _ := m.st.GetNotesSettings()
	return m.Append(r, n.ID, RenderFlashNote(cfg.ClipTemplateOr(), *f))
}

type dailyView struct {
	Date        string `json:"date"`
	Exists      bool   `json:"exists"`
	NoteID      string `json:"note_id"`
	Title       string `json:"title"`
	FolderTitle string `json:"folder_title"`
	Locked      bool   `json:"locked,omitempty"`
}

// handleDailyStatus: GET /notes/daily/status?date= — never returns note content.
func (m *Module) handleDailyStatus(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	if !store.ValidDailyDate(date) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("日期格式应为 YYYY-MM-DD"))
		return
	}
	cfg, _ := m.st.GetNotesSettings()
	v := dailyView{Date: date, NoteID: store.DailyNoteID(date), Title: date, FolderTitle: cfg.DailyFolderTitleOr()}
	if n, err := m.st.GetNote(v.NoteID); err == nil && n != nil && n.DeletedAt == nil {
		v.Exists, v.Locked = true, n.Locked
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

// handleDailyAppend: POST /notes/daily/append — appends one flash note to the day's note.
func (m *Module) handleDailyAppend(w http.ResponseWriter, r *http.Request) {
	var f FlashNote
	if err := decode(w, r, &f); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.AppendFlashNote(r, &f)
	if errors.Is(err, module.ErrModuleDisabled) {
		httpx.WriteErr(w, http.StatusConflict, errors.New("笔记模块已停用"))
		return
	}
	if errors.Is(err, errLocked) {
		httpx.WriteErr(w, http.StatusLocked, errors.New("今天的每日笔记已加密，请在面板中解锁后再追加"))
		return
	}
	if err != nil {
		writeLockErr(w, err)
		return
	}
	cfg, _ := m.st.GetNotesSettings()
	httpx.WriteJSON(w, http.StatusOK, dailyView{Date: f.Date, Exists: true, NoteID: n.ID, Title: n.Title, FolderTitle: cfg.DailyFolderTitleOr()})
}

// handleDailyOpen: POST /notes/daily/open {date} — the panel's 今日笔记 button (panel session only).
func (m *Module) handleDailyOpen(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Date string `json:"date"`
	}
	_ = decode(w, r, &in)
	if in.Date == "" {
		in.Date = time.Now().Format("2006-01-02")
	}
	n, err := m.EnsureDailyNote(in.Date)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"note_id": n.ID, "date": in.Date})
}
