package rss

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func (m *Module) Mount(r chi.Router) {
	m.mountInbound(r)
	r.Get("/rss/feeds", m.handleFeeds)
	r.Post("/rss/feeds", m.handleSubscribe)
	r.Put("/rss/feeds/{id}", m.handleUpdateFeed)
	r.Delete("/rss/feeds/{id}", m.handleDeleteFeed)
	r.Put("/rss/folders", m.handleRenameFolder)
	r.Post("/rss/refresh", m.handleRefresh)
	r.Get("/rss/articles", m.handleArticles)
	r.Get("/rss/later", m.handleLaterList)
	r.Get("/rss/articles/{id}", m.handleArticle)
	r.Put("/rss/articles/{id}", m.handleArticleState)
	r.Delete("/rss/articles/{id}", m.handleDeleteArticle)
	r.Post("/rss/articles/{id}/fulltext", m.handleFullText)
	r.Get("/rss/articles/{id}/versions/{version}", m.handleVersion)
	r.Post("/rss/mark-read", m.handleMarkRead)
	r.Post("/rss/mark-unread", m.handleMarkUnread)
	r.Get("/rss/discover", m.handleDiscover)
	r.Get("/rss/qiaomu/sources", m.handleQiaomuSources)
	r.Get("/rss/opml", m.handleExportOPML)
	r.Post("/rss/opml", m.handleImportOPML)
	r.Get("/rss/settings", m.handleGetSettings)
	r.Put("/rss/settings", m.handleSaveSettings)
	m.mountAI(r)
	m.mountNotes(r)
	m.mountVideo(r)
	m.mountReading(r)
}

func decode(w http.ResponseWriter, r *http.Request, dest any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(dest); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteErr(w, http.StatusNotFound, errors.New("不存在或已被删除"))
	default:
		httpx.WriteErr(w, http.StatusInternalServerError, err)
	}
}

// ---------------------------------------------------------------- feeds

func (m *Module) handleFeeds(w http.ResponseWriter, r *http.Request) {
	feeds, err := m.st.ListRSSFeeds()
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"feeds": feeds})
}

// QiaomuFolder is the default folder of curated Qiaomu channels.
const QiaomuFolder = "乔木精选"

type subscribeReq struct {
	Kind     string `json:"kind"`
	URL      string `json:"url"`
	Folder   string `json:"folder"`
	Title    string `json:"title"`
	FullText string `json:"full_text"`
}

// Subscribe adds a feed (resolving web pages to their advertised feed) and fetches it once.
func (m *Module) Subscribe(ctx context.Context, in subscribeReq) (*store.RSSFeed, error) {
	if in.Kind == "" || in.Kind == store.FeedKindRSS {
		detected, isSingle := detectFeedKind(in.URL)
		if isSingle {
			return nil, errors.New("这是单个视频链接，请点击左上角视频图标粘贴添加单条视频，或填入频道主页地址订阅整个频道")
		}
		if detected != "" && detected != store.FeedKindRSS {
			in.Kind = detected
		}
	}
	f := store.RSSFeed{Kind: in.Kind, Folder: in.Folder, Title: strings.TrimSpace(in.Title), FullText: in.FullText}
	var articles []store.RSSArticle
	res := store.RSSFetchResult{}
	switch in.Kind {
	case store.FeedKindQiaomu:
		src, err := m.qiaomu.Source(ctx, strings.TrimSpace(in.URL))
		if err != nil {
			return nil, err
		}
		f.URL, f.SiteURL = src.ID, src.SiteURL
		if f.Folder == "" {
			f.Folder = QiaomuFolder
		}
		if f.Title == "" {
			f.Title = src.Name
		}
		if articles, err = m.qiaomu.Entries(ctx, src.ID, qiaomuPageSize); err != nil {
			return nil, err
		}
	case store.FeedKindYouTube:
		feedURL, err := m.resolveYouTubeChannelFeed(ctx, strings.TrimSpace(in.URL))
		if err != nil {
			return nil, err
		}
		if existing, err := m.st.FindRSSFeed(store.FeedKindYouTube, feedURL); err == nil {
			return existing, store.ErrFeedExists
		}
		_, pf, err := resolveFeed(ctx, m.httpClientFor(ctx, true), feedURL)
		if err != nil {
			return nil, err
		}
		enrichVideoArticles(pf.Articles)
		f.URL, f.SiteURL, articles = feedURL, pf.SiteURL, pf.Articles
		if f.Folder == "" {
			f.Folder = "技术视频"
		}
		if f.Title == "" {
			f.Title = pf.Title
		}
	case store.FeedKindBilibili:
		return nil, errors.New("暂仅支持 YouTube 视频订阅")
	case store.FeedKindPush:
		// URL is the slug; articles arrive through /api/inbound, nothing to fetch now.
		feed, err := m.st.CreatePushFeed(strings.TrimSpace(in.URL), f.Title, f.Folder)
		if err != nil {
			return nil, err
		}
		m.changed("新建推送源：" + feed.Title)
		return feed, nil
	case "", store.FeedKindRSS:
		f.Kind = store.FeedKindRSS
		if existing, err := m.st.FindRSSFeed(f.Kind, strings.TrimSpace(in.URL)); err == nil {
			return existing, store.ErrFeedExists
		}
		feedURL, pf, err := resolveFeed(ctx, m.httpClientFor(ctx, shouldUseProxyForURL(in.URL)), in.URL)
		if err != nil {
			return nil, err
		}
		enrichVideoArticles(pf.Articles)
		f.URL, f.SiteURL, articles = feedURL, pf.SiteURL, pf.Articles
		if f.Title == "" {
			f.Title = pf.Title
		}
		if f.Title == "" {
			f.Title = pf.SiteURL
		}
	default:
		return nil, fmt.Errorf("未知的订阅类型 %q", in.Kind)
	}
	feed, err := m.st.CreateRSSFeed(f)
	if err != nil {
		return nil, err
	}
	if _, err := m.storeArticles(feed.ID, articles); err != nil {
		res.Err = err
	}
	res.Next = time.Now().Add(time.Duration(m.settings().RefreshMinutes) * time.Minute)
	_ = m.st.RecordRSSFetch(feed.ID, res)
	m.changed("订阅：" + feed.Title)
	return feed, nil
}

func (m *Module) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	var in subscribeReq
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	feed, err := m.Subscribe(ctx, in)
	if err != nil {
		code := http.StatusBadGateway
		if in.Kind == store.FeedKindPush {
			code = http.StatusBadRequest // validation only, no upstream involved
		}
		if errors.Is(err, store.ErrFeedExists) {
			code = http.StatusConflict
		}
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, feed)
}

func (m *Module) handleUpdateFeed(w http.ResponseWriter, r *http.Request) {
	var p store.RSSFeedPatch
	if err := decode(w, r, &p); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	f, err := m.st.UpdateRSSFeed(chi.URLParam(r, "id"), p)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeStoreErr(w, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("修改订阅：" + f.Title)
	httpx.WriteJSON(w, http.StatusOK, f)
}

func (m *Module) handleDeleteFeed(w http.ResponseWriter, r *http.Request) {
	n, err := m.st.DeleteRSSFeed(chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	m.changed("取消订阅")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "articles": n})
}

func (m *Module) handleRenameFolder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.st.RenameRSSFolder(in.From, in.To)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("修改分组")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"feeds": n})
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FeedID string `json:"feed_id"`
		// Backfill also brings in entries older than the retention (one feed only).
		Backfill bool `json:"backfill"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	var feeds []store.RSSFeed
	if in.FeedID != "" {
		f, err := m.st.GetRSSFeed(in.FeedID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		if in.Backfill {
			// As if never fetched: no conditional request, and the newest entries are kept whatever their age.
			f.ETag, f.LastModified, f.LastFetchedAt = "", "", nil
		}
		feeds = []store.RSSFeed{*f}
	} else {
		var err error
		if feeds, err = m.st.ListRSSFeeds(); err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	added, failed := m.fetchMany(ctx, feeds)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"feeds": len(feeds), "added": added, "failed": failed})
}

// ---------------------------------------------------------------- articles

func filterFrom(r *http.Request) (store.RSSFilter, error) {
	q := r.URL.Query()
	f := store.RSSFilter{FeedID: q.Get("feed"), Folder: q.Get("folder"), Query: q.Get("q")}
	if q.Has("folder") && f.Folder == "" {
		f.Folder = store.FolderNone
	}
	switch q.Get("view") {
	case "unread":
		f.Unread = true
	case "starred":
		f.Starred = true
	case "later":
		f.Later = true
	}
	if v := q.Get("before"); v != "" {
		at, id, _ := strings.Cut(v, "|")
		t, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return f, errors.New("游标无效")
		}
		f.BeforeAt, f.BeforeID = t, id
	}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	return f, nil
}

func (m *Module) handleArticles(w http.ResponseWriter, r *http.Request) {
	f, err := filterFrom(r)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	list, err := m.st.ListRSSArticles(f)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	next := ""
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if len(list) >= limit {
		last := list[len(list)-1]
		cursorAt := last.SortAt
		if f.Later && last.LaterAt != nil {
			cursorAt = *last.LaterAt
		}
		next = cursorAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"articles": list, "next": next})
}

func (m *Module) handleLaterList(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListRSSArticles(store.RSSFilter{Later: true, Limit: 200})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list, "total": len(list)})
}

// ArticleView is an article with its best available body.
type ArticleView struct {
	*store.RSSArticle
	Body string `json:"body"`
	// FullText is true when Body was extracted from the web page.
	FullText bool `json:"full_text"`
}

// Article returns an article, completing summary-only bodies from Qiaomu or the web page
// (once; the result is cached).
func (m *Module) Article(ctx context.Context, id string) (*ArticleView, error) {
	a, err := m.st.GetRSSArticle(id)
	if err != nil {
		return nil, err
	}
	feed, err := m.st.GetRSSFeed(a.FeedID)
	if err != nil {
		return nil, err
	}
	if a.FullContent == "" && a.FullError == "" {
		var full string
		var ferr error
		switch {
		case feed.Kind == store.FeedKindQiaomu:
			var e *store.RSSArticle
			if e, ferr = m.qiaomu.Entry(ctx, a.GUID); ferr == nil {
				full = e.Content
				if len([]rune(plainText(full))) < shortContentRunes && a.URL != "" && feed.FullText != store.FullTextNever {
					if ex, err := extractArticle(ctx, m, a.URL); err == nil {
						full = ex
					}
				}
			}
		case needsFullText(feed, a):
			full, ferr = extractArticle(ctx, m, a.URL)
		default:
			return &ArticleView{RSSArticle: a, Body: a.Content}, nil
		}
		if ctx.Err() == nil {
			_ = m.st.SetRSSFullContent(a.ID, full, ferr)
			a.FullContent = full
			if ferr != nil {
				a.FullError = ferr.Error()
			}
		}
	}
	body := bodyOf(a)
	return &ArticleView{RSSArticle: a, Body: body, FullText: body != a.Content}, nil
}

func (m *Module) handleArticle(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	v, err := m.Article(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	v.Content, v.FullContent = "", ""
	httpx.WriteJSON(w, http.StatusOK, v)
}

func (m *Module) handleFullText(w http.ResponseWriter, r *http.Request) {
	a, err := m.st.GetRSSArticle(chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if a.URL == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("这篇文章没有原文链接"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	full, ferr := extractArticle(ctx, m, a.URL)
	if ferr != nil {
		httpx.WriteErr(w, http.StatusBadGateway, ferr)
		return
	}
	_ = m.st.SetRSSFullContent(a.ID, full, nil)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"body": full, "full_text": true})
}

func (m *Module) handleArticleState(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Read    *bool `json:"read"`
		Starred *bool `json:"starred"`
		Later   *bool `json:"later"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SetRSSArticleFlags(chi.URLParam(r, "id"), in.Read, in.Starred, in.Later); err != nil {
		writeStoreErr(w, err)
		return
	}
	m.changed("")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FeedID  string     `json:"feed_id"`
		Folder  *string    `json:"folder"`
		Starred bool       `json:"starred"`
		Later   bool       `json:"later"`
		Query   string     `json:"q"`
		Before  *time.Time `json:"before"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	f := store.RSSFilter{FeedID: in.FeedID, Starred: in.Starred, Later: in.Later, Query: in.Query}
	if in.Folder != nil {
		f.Folder = *in.Folder
		if f.Folder == "" {
			f.Folder = store.FolderNone
		}
	}
	if in.Before != nil {
		f.BeforeAt = *in.Before
	}
	ids, err := m.st.MarkRSSRead(f)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	m.changed(fmt.Sprintf("%d 篇标为已读", len(ids)))
	out := map[string]any{"marked": len(ids)}
	if len(ids) <= maxUndoRead {
		out["ids"] = ids
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// maxUndoRead is how many articles one "mark all read" can be undone for.
const maxUndoRead = 5000

// handleMarkUnread undoes a "mark all read".
func (m *Module) handleMarkUnread(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || len(in.IDs) > maxUndoRead {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if err := m.st.SetRSSReadBulk(in.IDs, false); err != nil {
		writeStoreErr(w, err)
		return
	}
	m.changed(fmt.Sprintf("%d 篇恢复为未读", len(in.IDs)))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"restored": len(in.IDs)})
}

// handleVersion returns a reading version: original, translation or rewrite.
// versionView is one reading version of an article.
type versionView struct {
	Version string `json:"version"`
	Title   string `json:"title"`
	Body    string `json:"body,omitempty"`
	Source  string `json:"source"` // feed | qiaomu | ai
	Model   string `json:"model,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

var errUnknownVersion = errors.New("未知的阅读版本")

// version returns the original, translated or rewritten body of an article.
func (m *Module) version(ctx context.Context, v *ArticleView, version string) (versionView, error) {
	out := versionView{Version: version, Title: v.Title, Source: "feed"}
	switch version {
	case "original":
		out.Body = v.Body
	case "translation", "rewrite":
		if v.FeedKind == store.FeedKindQiaomu {
			var title, body string
			var err error
			if version == "rewrite" {
				title, body, err = m.qiaomu.Rewrite(ctx, v.GUID)
			} else {
				body, err = m.qiaomu.Translation(ctx, v.GUID)
				title = v.TitleZh
			}
			if err == nil {
				if title != "" {
					out.Title = title
				}
				out.Body, out.Source = body, "qiaomu"
				return out, nil
			}
			if !errors.Is(err, errNoVersion) {
				return out, err
			}
		}
		// AI-generated versions are cached per article.
		if c, err := m.st.GetRSSAI(v.ID, version); err == nil {
			out.Body, out.Source, out.Model = markdownToHTML(c.Content), "ai", c.Model
			if version == "translation" && v.TitleZh != "" {
				out.Title = v.TitleZh
			}
			return out, nil
		}
		out.Missing = true
	default:
		return out, errUnknownVersion
	}
	return out, nil
}

func (m *Module) handleVersion(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	v, err := m.Article(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	out, err := m.version(ctx, v, chi.URLParam(r, "version"))
	switch {
	case errors.Is(err, errUnknownVersion):
		httpx.WriteErr(w, http.StatusBadRequest, err)
	case err != nil:
		httpx.WriteErr(w, http.StatusBadGateway, err)
	default:
		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

// ---------------------------------------------------------------- discovery & OPML

func (m *Module) handleDiscover(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	items, total, tags := searchCatalog(q.Get("q"), q.Get("tag"), 120)
	subscribed := map[string]bool{}
	if feeds, err := m.st.ListRSSFeeds(); err == nil {
		for _, f := range feeds {
			subscribed[f.URL] = true
		}
	}
	type item struct {
		CatalogItem
		Subscribed bool `json:"subscribed"`
	}
	out := make([]item, len(items))
	for i, it := range items {
		out[i] = item{it, subscribed[it.URL]}
	}
	if len(tags) > 40 {
		tags = tags[:40]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": out, "total": total, "tags": tags})
}

func (m *Module) handleQiaomuSources(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	list, err := m.qiaomu.Sources(ctx, r.URL.Query().Get("force") == "1")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	subscribed := map[string]bool{}
	if feeds, err := m.st.ListRSSFeeds(); err == nil {
		for _, f := range feeds {
			if f.Kind == store.FeedKindQiaomu {
				subscribed[f.URL] = true
			}
		}
	}
	type item struct {
		QiaomuSource
		Subscribed bool `json:"subscribed"`
	}
	out := make([]item, len(list))
	for i, s := range list {
		out[i] = item{s, subscribed[s.ID]}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": out})
}

func (m *Module) handleExportOPML(w http.ResponseWriter, r *http.Request) {
	feeds, err := m.st.ListRSSFeeds()
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	out, err := buildOPML(feeds)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-opml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="dashbord-feeds.opml"`)
	_, _ = w.Write(out)
}

// handleImportOPML adds the feeds of an uploaded OPML file (raw body) without fetching them; the
// background loop fetches them right after.
func (m *Module) handleImportOPML(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("文件过大（上限 4 MB）"))
		return
	}
	list, err := parseOPML(data)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	added, skipped := 0, 0
	var errs []string
	for _, f := range list {
		_, err := m.st.CreateRSSFeed(store.RSSFeed{Kind: store.FeedKindRSS, URL: f.URL, Title: f.Title, SiteURL: f.Site, Folder: f.Folder})
		switch {
		case err == nil:
			added++
		case errors.Is(err, store.ErrFeedExists):
			skipped++
		default:
			if len(errs) < 5 {
				errs = append(errs, f.URL+": "+err.Error())
			}
		}
	}
	if added > 0 {
		m.changed(fmt.Sprintf("导入 %d 个订阅", added))
		go m.fetchDue()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"added": added, "skipped": skipped, "errors": errs})
}

// ---------------------------------------------------------------- settings

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, m.settings())
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var in store.RSSSettings
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := m.st.SaveRSSSettings(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.setSettings(cfg)
	httpx.WriteJSON(w, http.StatusOK, cfg)
}
