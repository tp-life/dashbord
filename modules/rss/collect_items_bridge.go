package rss

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/rss/contract"
)

// The collect bridge: collect saves reader articles (and the one-time move of reader stars) through
// these capabilities instead of reading rss tables (docs/plans/service-registry-architecture.md 2B).

const articleFeedJoin = `FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id`

// articleFeedKey returns an article's feed URL and GUID (the inputs of its natural sync ID).
func (s *Store) articleFeedKey(articleID string) (feedURL, guid string, err error) {
	err = s.db().QueryRow(`SELECT f.url, a.guid `+articleFeedJoin+` WHERE a.id=?`, articleID).Scan(&feedURL, &guid)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return feedURL, guid, err
}

// articleRef is the rss.article_ref.v1 view of a (loaded) article.
func articleRef(a *RSSArticle, feedURL, guid string) contract.ArticleRef {
	return contract.ArticleRef{
		ID: a.ID, SyncID: RSSArticleSyncID(a.FeedKind, feedURL, guid),
		FeedKind: a.FeedKind, FeedURL: feedURL, FeedTitle: a.FeedTitle, GUID: guid,
		URL: a.URL, Title: a.Title, TitleZh: a.TitleZh, Author: a.Author, PublishedAt: a.PublishedAt,
		SortAt: a.SortAt, Image: a.Image, Audio: a.Audio, MediaKind: a.MediaKind, VideoID: a.VideoID,
		DurationS: a.DurationS, Summary: a.Summary, CreatedAt: a.CreatedAt,
	}
}

// ArticleRef returns a local article with its feed; with body, also the longer of its stored full
// text and feed content.
func (s *Store) ArticleRef(articleID string, body bool) (*contract.ArticleRef, error) {
	a, err := s.GetRSSArticle(articleID)
	if err != nil {
		return nil, err
	}
	feedURL, guid, err := s.articleFeedKey(articleID)
	if err != nil {
		return nil, err
	}
	ref := articleRef(a, feedURL, guid)
	if body {
		ref.Body = a.FullContent
		if len(a.Content) > len(ref.Body) {
			ref.Body = a.Content
		}
	}
	return &ref, nil
}

// FindArticleBySyncID resolves an article's natural sync ID to the local article ID ("" when it is
// not on this device). URL and title narrow the search before a full scan.
func (s *Store) FindArticleBySyncID(syncID, link, title string) (string, error) {
	if syncID == "" {
		return "", nil
	}
	scan := func(query string, args ...any) (string, error) {
		rows, err := s.db().Query(query, args...)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind, feedURL, guid string
			if err := rows.Scan(&id, &kind, &feedURL, &guid); err != nil {
				return "", err
			}
			if RSSArticleSyncID(kind, feedURL, guid) == syncID {
				return id, nil
			}
		}
		return "", rows.Err()
	}
	const sel = `SELECT a.id, f.kind, f.url, a.guid ` + articleFeedJoin
	if link != "" || title != "" {
		id, err := scan(sel+` WHERE (?<>'' AND a.url=?) OR (?<>'' AND a.title=?)`, link, link, title, title)
		if err != nil || id != "" {
			return id, err
		}
	}
	return scan(sel)
}

// StarredArticles lists every starred article with the longer body of its starred snapshot.
func (s *Store) StarredArticles() ([]contract.StarredArticle, error) {
	rows, err := s.db().Query(`SELECT a.id, f.kind, f.url, f.title, a.guid, a.url, a.title, a.author, a.published_at, a.sort_at,
		a.image, a.audio, a.media_kind, a.video_id, a.duration_s, a.summary, a.created_at
		` + articleFeedJoin + ` WHERE a.starred=1`)
	if err != nil {
		return nil, err
	}
	var out []contract.StarredArticle
	for rows.Next() {
		var r contract.ArticleRef
		var published sql.NullTime
		if err := rows.Scan(&r.ID, &r.FeedKind, &r.FeedURL, &r.FeedTitle, &r.GUID, &r.URL, &r.Title, &r.Author, &published, &r.SortAt,
			&r.Image, &r.Audio, &r.MediaKind, &r.VideoID, &r.DurationS, &r.Summary, &r.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		if published.Valid {
			t := published.Time
			r.PublishedAt = &t
		}
		r.SyncID = RSSArticleSyncID(r.FeedKind, r.FeedURL, r.GUID)
		out = append(out, contract.StarredArticle{Article: r})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if c, f, ok := s.GetRSSStarredSnapshot(out[i].Article.ID); ok {
			body := f
			if len(c) > len(body) {
				body = c
			}
			out[i].Snapshot = body
		}
	}
	return out, nil
}

// provideCollectBridge publishes the capabilities collect uses to save reader articles.
func (m *Module) provideCollectBridge(b *broker.Broker) {
	internal := func(title, desc, effect string) module.CapabilitySpec {
		return module.CapabilitySpec{Title: title, Description: desc, Effect: effect, Visibility: "compiled_only"}
	}
	_ = contract.ArticleRefV1.Provide(b, m.ID(), internal("读取阅读文章收藏信息（内部）",
		"供收藏按文章 ID 读取标题、来源订阅、跨设备自然 ID 与正文，用于收藏文章或摘抄", "read"),
		func(_ context.Context, _ broker.Caller, req contract.ArticleRefReq) (contract.ArticleRefRes, error) {
			ref, err := m.st.ArticleRef(strings.TrimSpace(req.ID), req.IncludeBody)
			if errors.Is(err, ErrNotFound) {
				return contract.ArticleRefRes{}, nil
			}
			if err != nil {
				return contract.ArticleRefRes{}, err
			}
			return contract.ArticleRefRes{Found: true, Article: ref}, nil
		})
	_ = contract.FindArticleV1.Provide(b, m.ID(), internal("按跨设备自然 ID 查找本机文章（内部）",
		"供收藏把「阅读」来源的收藏条目定位回本机文章", "read"),
		func(_ context.Context, _ broker.Caller, req contract.FindArticleReq) (contract.FindArticleRes, error) {
			id, err := m.st.FindArticleBySyncID(strings.TrimSpace(req.SyncID), req.URL, req.Title)
			if err != nil {
				return contract.FindArticleRes{}, err
			}
			return contract.FindArticleRes{Found: id != "", ID: id}, nil
		})
	_ = contract.StarredArticlesV1.Provide(b, m.ID(), internal("列出阅读星标文章（内部）",
		"供收藏一次性把阅读星标文章及其星标快照迁入收藏", "read"),
		func(_ context.Context, _ broker.Caller, _ contract.StarredArticlesReq) (contract.StarredArticlesRes, error) {
			list, err := m.st.StarredArticles()
			if err != nil {
				return contract.StarredArticlesRes{}, err
			}
			if list == nil {
				list = []contract.StarredArticle{}
			}
			return contract.StarredArticlesRes{Articles: list}, nil
		})
	_ = contract.ClearLaterV1.Provide(b, m.ID(), internal("移出稍后读（内部）",
		"收藏「稍后读」文章后把它移出阅读的稍后读列表", "write"),
		func(_ context.Context, _ broker.Caller, req contract.ClearLaterReq) (contract.ClearLaterRes, error) {
			no := false
			if err := m.st.SetRSSArticleFlags(strings.TrimSpace(req.ID), nil, nil, &no); err != nil {
				return contract.ClearLaterRes{}, err
			}
			return contract.ClearLaterRes{}, nil
		})
}
