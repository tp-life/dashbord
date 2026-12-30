// 阅读划线能力按订阅的自然键解析本机文章。设备上的文章号会变化，所以只有划线号能用作长期引用。
package rss

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tp-life/workbench/broker"
)

// articleMarkRequest 仅允许按标题搜索或按一个已选择的标记核对。摘录授权只适用于后者。
type articleMarkRequest struct {
	Action  string `json:"action"`
	Query   string `json:"query"`
	Mark    string `json:"mark"`
	Excerpt bool   `json:"excerpt"`
}

// articleMarkView 不提供链接、订阅地址、机器路径、注释或上下文，避免调用方保存超出所需的信息。
type articleMarkView struct {
	Mark    string `json:"mark"`
	Title   string `json:"title"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Target  string `json:"target,omitempty"`
	Stamp   string `json:"stamp,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// articleMarkResult 按最新划线优先排列，单条核验失败时使用空集合，禁止回退到原网站。
type articleMarkResult struct {
	Items []articleMarkView `json:"items"`
}

var readingMark = broker.Cap[articleMarkRequest, articleMarkResult]("rss.reading_mark.v1")

// readingMarks 接收请求上下文、总线身份与查询，返回文章候选或单条本机结果。非法身份和参数拒绝，查询错误交给调用方降级。
// 先在主库单条查询中定位文章，结束游标后再访问可再生缓存。缓存无跨库写锁，改版由下次保存或导航时复核。
func (m *Module) readingMarks(ctx context.Context, caller broker.Caller, q articleMarkRequest) (articleMarkResult, error) {
	out := articleMarkResult{Items: []articleMarkView{}}
	if !caller.Internal || caller.Kind != "builtin" || caller.ID != "practice" {
		return out, broker.ErrCapabilityDenied
	}
	const base = ` FROM rss_annotations n JOIN rss_feeds f ON f.kind=n.feed_kind AND f.url=n.feed_url JOIN rss_articles a ON a.feed_id=f.id AND a.guid=n.guid WHERE n.exact<>'' `
	if q.Action == "find" && q.Mark == "" && !q.Excerpt && len(q.Query) <= 400 {
		rows, err := m.st.db().QueryContext(ctx, `SELECT n.id,substr(a.title,1,180),substr(n.feed_title,1,120)`+base+` AND instr(lower(a.title),lower(?))>0 ORDER BY n.created_at DESC,n.id LIMIT 20`, strings.TrimSpace(q.Query))
		if err != nil {
			return out, err
		}
		defer rows.Close()
		for rows.Next() {
			o := articleMarkView{Kind: "highlight"}
			if err := rows.Scan(&o.Mark, &o.Title, &o.Label); err != nil {
				return articleMarkResult{}, err
			}
			out.Items = append(out.Items, o)
		}
		return out, rows.Err()
	}
	if q.Action != "inspect" || len(q.Mark) != 36 || q.Query != "" {
		return out, broker.ErrCapabilityDenied
	}
	o := articleMarkView{Kind: "highlight"}
	var kind, url, guid, version, exact, prefix, suffix string
	err := m.st.db().QueryRowContext(ctx, `SELECT n.id,substr(a.title,1,180),substr(n.feed_title,1,120),a.id,n.feed_kind,n.feed_url,n.guid,n.version,n.exact,n.prefix,n.suffix`+base+` AND n.id=?`, q.Mark).Scan(&o.Mark, &o.Title, &o.Label, &o.Target, &kind, &url, &guid, &version, &exact, &prefix, &suffix)
	if err == sql.ErrNoRows {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	// 不走可能抓取全文、生成翻译或请求远程服务的阅读接口。只有本机能确定的原文或缓存译文才允许建立版本引用。
	var body string
	switch version {
	case "original":
		a, err := m.st.GetRSSArticle(o.Target)
		if err != nil || a.GUID != guid || a.FeedKind != kind {
			return out, nil
		}
		body = bodyOf(a)
	case "translation", "rewrite":
		if kind == FeedKindQiaomu || m.st.cacheDB() == nil {
			return out, nil
		}
		cached, err := m.st.GetRSSAI(o.Target, version)
		if err != nil {
			return out, nil
		}
		body = cached.Content
	default:
		return out, nil
	}
	if strings.TrimSpace(body) == "" {
		return out, nil
	}
	// 摘要覆盖来源身份、原文版本和文本锚点。本机文章号、抓取时间和个人笔记不影响跨设备版本判断。
	raw, _ := json.Marshal([]string{kind, url, guid, version, o.Mark, exact, prefix, suffix, fmt.Sprintf("%x", sha256.Sum256([]byte(body)))})
	o.Stamp = fmt.Sprintf("%x", sha256.Sum256(raw))
	if q.Excerpt {
		r := []rune(exact)
		o.Excerpt = string(r[:min(500, len(r))])
	}
	out.Items = append(out.Items, o)
	return out, ctx.Err()
}

// tutorPassageRequest 仅接受本轮讲解或出题授权的标记与已见指纹。定位预览、普通检索及旧版自测请求均不能用于此能力。
type tutorPassageRequest struct {
	Mark    string `json:"mark"`
	Stamp   string `json:"stamp"`
	Purpose string `json:"purpose"`
}

// tutorPassageText 只返回已核对的划线，最多五百字，不向学习模块附加标题、上下文、路径或批注。
type tutorPassageText struct {
	Text string `json:"text"`
}

var tutorPassage = broker.Cap[tutorPassageRequest, tutorPassageText]("rss.tutor_passage.v1")

// readTutorPassage 接收请求上下文、总线认证身份和单条划线授权，返回当前可用文字或拒绝、读取错误。
// 复用本模块定位器的只读查询和来源权限检查，不持有跨请求锁。每次重新验证原件，版本不符时不得返回新版文字。
func (m *Module) readTutorPassage(ctx context.Context, caller broker.Caller, q tutorPassageRequest) (tutorPassageText, error) {
	var empty tutorPassageText
	// 选段只开放单次讲解和独立出题。两种用途均须经原有调用身份、内容权限和版本校验，不允许整库提取或持久授权。
	if (q.Purpose != "coach" && q.Purpose != "variation") || len(q.Stamp) != 64 || len(q.Mark) != 36 {
		return empty, broker.ErrCapabilityDenied
	}
	result, err := m.readingMarks(ctx, caller, articleMarkRequest{Action: "inspect", Mark: q.Mark, Excerpt: true})
	if err != nil {
		return empty, err
	}
	if len(result.Items) != 1 {
		return empty, broker.ErrCapabilityDenied
	}
	entry := result.Items[0]
	if entry.Kind != "highlight" || entry.Mark != q.Mark || entry.Stamp != q.Stamp || strings.TrimSpace(entry.Excerpt) == "" {
		return empty, broker.ErrCapabilityDenied
	}
	return tutorPassageText{Text: entry.Excerpt}, ctx.Err()
}
