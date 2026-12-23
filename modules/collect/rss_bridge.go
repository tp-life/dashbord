package collect

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	rsscontract "dashbord/modules/rss/contract"
)

// rssBridge reaches the reader (rss) through its contract capabilities.
type rssBridge struct{ m *Module }

// call runs fn under a timeout; a reader that is not installed reads as switched off (409), as
// before the bridge went through the broker.
func (b rssBridge) call(fn func(ctx context.Context, brk *broker.Broker) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := fn(ctx, b.m.Broker)
	if broker.IsUnavailable(err) && !errors.Is(err, module.ErrModuleDisabled) {
		err = fmt.Errorf("%w: %w", err, module.ErrModuleDisabled)
	}
	return err
}

func (b rssBridge) article(articleID string, body bool) (*rsscontract.ArticleRef, error) {
	var res rsscontract.ArticleRefRes
	err := b.call(func(ctx context.Context, brk *broker.Broker) (err error) {
		res, err = rsscontract.ArticleRefV1.Invoke(ctx, brk, b.m.ID(), rsscontract.ArticleRefReq{ID: articleID, IncludeBody: body})
		return err
	})
	if err != nil {
		return nil, err
	}
	if !res.Found || res.Article == nil {
		return nil, ErrNotFound
	}
	return res.Article, nil
}

// MigrateStarred moves every starred reader article into collect, once per device. It does nothing
// (and retries on a later start) while the reader is unavailable.
func (b rssBridge) MigrateStarred() (int, error) {
	if b.m.st.RSSStarsMigrated() {
		return 0, nil
	}
	var res rsscontract.StarredArticlesRes
	err := b.call(func(ctx context.Context, brk *broker.Broker) (err error) {
		res, err = rsscontract.StarredArticlesV1.Invoke(ctx, brk, b.m.ID(), rsscontract.StarredArticlesReq{})
		return err
	})
	if broker.IsUnavailable(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return b.m.st.ImportRSSStars(res.Articles)
}

func (b rssBridge) ArticleSource(articleID string) (string, error) {
	a, err := b.article(articleID, false)
	if err != nil {
		return "", err
	}
	return CollectRSSSource(a.FeedKind, a.FeedURL, a.GUID), nil
}

func (b rssBridge) ArticleForSource(source, rawURL, title string) (string, error) {
	syncID, ok := strings.CutPrefix(source, "rss:")
	if !ok || syncID == "" {
		return "", ErrNotFound
	}
	var res rsscontract.FindArticleRes
	err := b.call(func(ctx context.Context, brk *broker.Broker) (err error) {
		res, err = rsscontract.FindArticleV1.Invoke(ctx, brk, b.m.ID(), rsscontract.FindArticleReq{SyncID: syncID, URL: rawURL, Title: title})
		return err
	})
	if err != nil {
		return "", err
	}
	if !res.Found {
		return "", ErrNotFound
	}
	return res.ID, nil
}

func (b rssBridge) ArticleCollect(articleID string) (CollectItemInput, string, error) {
	a, err := b.article(articleID, true)
	if err != nil {
		return CollectItemInput{}, "", err
	}
	return RSSArticleInput(*a), a.Body, nil
}

func (b rssBridge) ArticleExcerptCollect(articleID, content string) (CollectItemInput, error) {
	if strings.TrimSpace(content) == "" {
		return CollectItemInput{}, fmt.Errorf("%w: 摘抄内容不能为空", ErrCollectInvalid)
	}
	a, err := b.article(articleID, false)
	if err != nil {
		return CollectItemInput{}, err
	}
	return RSSExcerptInput(*a, content)
}

func (b rssBridge) ClearLater(articleID string) error {
	return b.call(func(ctx context.Context, brk *broker.Broker) error {
		_, err := rsscontract.ClearLaterV1.Invoke(ctx, brk, b.m.ID(), rsscontract.ClearLaterReq{ID: articleID})
		return err
	})
}

// RSSStarsMigrated reports whether this device already moved its reader stars into collect.
func (s *Store) RSSStarsMigrated() bool {
	var done bool
	ok, _ := s.getSettingJSON(collectRSSMigratedKey, &done)
	return ok && done
}

// ImportRSSStars collects every starred reader article not collected yet (deterministic IDs, so
// devices converge) with its starred snapshot, then marks the move done on this device.
func (s *Store) ImportRSSStars(list []rsscontract.StarredArticle) (int, error) {
	n := 0
	for _, sa := range list {
		a := sa.Article
		src := CollectRSSSource(a.FeedKind, a.FeedURL, a.GUID)
		if _, err := s.getCollectItemAny(CollectSourceItemID(src)); err == nil {
			continue
		}
		in := RSSArticleInput(a)
		created := a.CreatedAt
		in.CreatedAt = &created
		it, existed, err := s.CreateCollectItem(in)
		if err != nil || existed {
			continue
		}
		if sa.Snapshot != "" && len(sa.Snapshot) <= CollectSnapshotMaxBytes {
			_ = s.SaveCollectSnapshot(it.ID, sa.Snapshot)
		}
		n++
	}
	return n, s.saveSettingJSON(collectRSSMigratedKey, true)
}

// RSSArticleInput maps a reader article to a collect create payload (deterministic source).
func RSSArticleInput(a rsscontract.ArticleRef) CollectItemInput {
	kind := CollectKindLink
	meta := map[string]any{}
	switch {
	case a.MediaKind == "video" || a.VideoID != "" || a.FeedKind == rsscontract.FeedKindYouTube ||
		a.FeedKind == rsscontract.FeedKindBilibili || a.FeedKind == rsscontract.FeedKindVideoInbox:
		kind = CollectKindVideo
		if a.VideoID != "" {
			meta["video_id"] = a.VideoID
		}
	case a.Audio != "":
		kind = CollectKindAudio
		meta["audio_url"] = a.Audio
	}
	if a.Image != "" {
		meta["cover"] = a.Image
	}
	if a.Author != "" {
		meta["author"] = a.Author
	}
	if a.DurationS > 0 {
		meta["duration_s"] = a.DurationS
	}
	if a.PublishedAt != nil {
		meta["published_at"] = a.PublishedAt.UTC().Format(time.RFC3339)
	}
	link := a.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	if link == "" && kind == CollectKindAudio {
		link = a.Audio
	}
	content := ""
	if a.Summary != "" {
		content = clipRunes(a.Summary, 2000)
	}
	if kind == CollectKindLink && link == "" {
		kind = CollectKindText
		if content == "" {
			content = a.Title
		}
	}
	return CollectItemInput{
		Kind: kind, Title: a.Title, URL: link, Content: content, Source: CollectRSSSource(a.FeedKind, a.FeedURL, a.GUID),
		SourceLabel: a.FeedTitle, Meta: meta,
	}
}

// RSSExcerptInput builds a text-excerpt collect payload quoted from a reader article (random ID:
// one article may yield several excerpts).
func RSSExcerptInput(a rsscontract.ArticleRef, content string) (CollectItemInput, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return CollectItemInput{}, fmt.Errorf("%w: 摘抄内容不能为空", ErrCollectInvalid)
	}
	title := strings.TrimSpace(a.TitleZh)
	if title == "" {
		title = strings.TrimSpace(a.Title)
	}
	sourceLabel := title
	if ft := strings.TrimSpace(a.FeedTitle); ft != "" {
		if sourceLabel != "" && sourceLabel != ft {
			sourceLabel = sourceLabel + " · " + ft
		} else if sourceLabel == "" {
			sourceLabel = ft
		}
	}
	if sourceLabel == "" {
		sourceLabel = "阅读"
	}
	link := a.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	meta := map[string]any{}
	if a.FeedTitle != "" {
		meta["site"] = a.FeedTitle
	}
	if a.Author != "" {
		meta["author"] = a.Author
	}
	if a.PublishedAt != nil {
		meta["published_at"] = a.PublishedAt.UTC().Format(time.RFC3339)
	}
	return CollectItemInput{
		Kind:        CollectKindText,
		Title:       title,
		URL:         link,
		Content:     content,
		Source:      CollectRSSSource(a.FeedKind, a.FeedURL, a.GUID),
		SourceLabel: sourceLabel,
		Meta:        meta,
		RandomID:    true,
	}, nil
}
