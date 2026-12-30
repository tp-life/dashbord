// 收藏只通过已声明的公开能力与可选来源协作，能力不可用时保留本模块操作。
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
)

// rssBridge 以收藏自己的消息访问阅读公开能力，不持有阅读仓储。
type rssBridge struct{ m *Module }

// call 接收带上下文及代理的能力函数，最多等待三十秒。返回调用错误，不重试有副作用的操作。
func (b rssBridge) call(fn func(ctx context.Context, brk *broker.Broker) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := fn(ctx, b.m.Broker)
	if broker.IsUnavailable(err) && !errors.Is(err, module.ErrModuleDisabled) {
		err = fmt.Errorf("%w: %w", err, module.ErrModuleDisabled)
	}
	return err
}

// article 接收文章编号字符串与是否需要正文的布尔标志，返回来源或读取错误。找不到记录时拒绝生成空收藏。
func (b rssBridge) article(articleID string, body bool) (*ReadingArticle, error) {
	var res readerArticleRefRes
	err := b.call(func(ctx context.Context, brk *broker.Broker) (err error) {
		res, err = readerArticleRefV1.Invoke(ctx, brk, b.m.ID(), readerArticleRefReq{ID: articleID, IncludeBody: body})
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

// MigrateStarred 无参数，返回本次迁入数量或读取错误。阅读不可用时保留迁移标志，待下一次启动重试。
func (b rssBridge) MigrateStarred() (int, error) {
	if b.m.st.RSSStarsMigrated() {
		return 0, nil
	}
	var res readerStarredArticlesRes
	err := b.call(func(ctx context.Context, brk *broker.Broker) (err error) {
		res, err = readerStarredArticlesV1.Invoke(ctx, brk, b.m.ID(), readerStarredArticlesReq{})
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

// ArticleSource 接收文章编号字符串，返回跨设备稳定的来源键或查询错误，不读取正文。
func (b rssBridge) ArticleSource(articleID string) (string, error) {
	a, err := b.article(articleID, false)
	if err != nil {
		return "", err
	}
	return CollectRSSSource(a.FeedKind, a.FeedURL, a.GUID), nil
}

// ArticleForSource 接收来源、链接及标题字符串，返回本机文章号或解析错误。链接与标题只用于缩小检索范围。
func (b rssBridge) ArticleForSource(source, rawURL, title string) (string, error) {
	syncID, ok := strings.CutPrefix(source, "rss:")
	if !ok || syncID == "" {
		return "", ErrNotFound
	}
	var res readerFindArticleRes
	err := b.call(func(ctx context.Context, brk *broker.Broker) (err error) {
		res, err = readerFindArticleV1.Invoke(ctx, brk, b.m.ID(), readerFindArticleReq{SyncID: syncID, URL: rawURL, Title: title})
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

// ArticleCollect 接收文章编号字符串，返回收藏输入、正文及查询错误。正文按次请求，不缓存能力结果。
func (b rssBridge) ArticleCollect(articleID string) (CollectItemInput, string, error) {
	a, err := b.article(articleID, true)
	if err != nil {
		return CollectItemInput{}, "", err
	}
	return RSSArticleInput(*a), a.Body, nil
}

// ArticleExcerptCollect 接收文章编号与选段字符串，返回摘抄输入或无效来源错误，不读取其他段落。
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

// ClearLater 接收文章编号字符串，返回公开能力操作错误。调用不确定时不重试，避免覆盖并发设置。
func (b rssBridge) ClearLater(articleID string) error {
	return b.call(func(ctx context.Context, brk *broker.Broker) error {
		_, err := readerClearLaterV1.Invoke(ctx, brk, b.m.ID(), readerClearLaterReq{ID: articleID})
		return err
	})
}

// RSSStarsMigrated 无参数，返回本机是否完成星标迁移，缺少标志时允许重试，不持有写锁。
func (s *Store) RSSStarsMigrated() bool {
	var done bool
	ok, _ := s.getSettingJSON(collectRSSMigratedKey, &done)
	return ok && done
}

// ImportRSSStars 接收星标消息切片，返回新增条数与写入错误。逐项按稳定来源键防重，不用长事务锁住整个迁移批次。
func (s *Store) ImportRSSStars(list []ReadingStar) (int, error) {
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

// RSSArticleInput 接收 ReadingArticle，返回按稳定来源键构造的收藏输入。纯转换，无数据库写入或错误。
func RSSArticleInput(a ReadingArticle) CollectItemInput {
	kind := CollectKindLink
	meta := map[string]any{}
	switch {
	case a.MediaKind == "video" || a.VideoID != "" || a.FeedKind == "youtube" ||
		a.FeedKind == "bilibili" || a.FeedKind == "video_inbox":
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

// RSSExcerptInput 接收文章消息及选段字符串，返回独立摘抄或空内容错误。同一篇文章可产生多条摘抄。
func RSSExcerptInput(a ReadingArticle, content string) (CollectItemInput, error) {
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
