package rss

import (
	"strings"

	"dashbord/modules/rss/contract"
)

// listArticlesCapability serves rss.list_articles.v1.
func (m *Module) listArticlesCapability(req contract.ListArticlesReq) (contract.ListArticlesRes, error) {
	f := RSSFilter{
		FeedID: strings.TrimSpace(req.FeedID),
		Folder: strings.TrimSpace(req.Folder),
		Query:  strings.TrimSpace(req.Query),
		Limit:  req.Limit,
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	switch strings.TrimSpace(req.View) {
	case "unread":
		f.Unread = true
	case "starred":
		f.Starred = true
	case "later":
		f.Later = true
	}
	articles, err := m.st.ListRSSArticles(f)
	if err != nil {
		return contract.ListArticlesRes{}, err
	}
	var res contract.ListArticlesRes
	if articles != nil {
		res.Articles = make([]contract.Article, len(articles))
		for i, a := range articles {
			res.Articles[i] = contractArticle(a)
		}
	}
	if req.IncludeFeeds {
		if feeds, ferr := m.st.ListRSSFeeds(); ferr == nil {
			res.Feeds = make([]contract.Feed, len(feeds))
			for i, fd := range feeds {
				res.Feeds[i] = contractFeed(fd)
			}
		}
	}
	return res, nil
}

// contractArticle mirrors an RSSArticle's JSON (TestContractArticleMatchesJSON).
func contractArticle(a RSSArticle) contract.Article {
	return contract.Article{
		ID: a.ID, FeedID: a.FeedID, GUID: a.GUID, URL: a.URL, Title: a.Title, TitleZh: a.TitleZh,
		Author: a.Author, PublishedAt: a.PublishedAt, SortAt: a.SortAt, Image: a.Image, Audio: a.Audio,
		MediaKind: a.MediaKind, VideoID: a.VideoID, DurationS: a.DurationS, Summary: a.Summary,
		Content: a.Content, FullContent: a.FullContent, FullError: a.FullError, Read: a.Read,
		Starred: a.Starred, Later: a.Later, LaterAt: a.LaterAt, CreatedAt: a.CreatedAt,
		FeedTitle: a.FeedTitle, FeedKind: a.FeedKind,
	}
}

// contractFeed mirrors an RSSFeed's JSON (TestContractArticleMatchesJSON).
func contractFeed(f RSSFeed) contract.Feed {
	return contract.Feed{
		ID: f.ID, Kind: f.Kind, URL: f.URL, Title: f.Title, SiteURL: f.SiteURL, Folder: f.Folder,
		FullText: f.FullText, LastFetchedAt: f.LastFetchedAt, LastError: f.LastError,
		ErrorCount: f.ErrorCount, SortOrder: f.SortOrder, CreatedAt: f.CreatedAt,
		Unread: f.Unread, Total: f.Total,
	}
}
