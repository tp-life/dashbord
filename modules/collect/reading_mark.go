// 收藏提供只读定位能力。网页快照与摘抄由收藏独立维护，外部只拿到标记号和版本，不下发网址、批注或完整内容。
package collect

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
)

// locationQuery 只允许标题检索或指定单条标记。正文选段的许可不会跨请求复用。
type locationQuery struct {
	Action  string `json:"action"`
	Query   string `json:"query"`
	Mark    string `json:"mark"`
	Excerpt bool   `json:"excerpt"`
}

// locationOption 按操作裁剪。检索不会返回版本、选文及本机定位目标。
type locationOption struct {
	Mark    string `json:"mark"`
	Title   string `json:"title"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Target  string `json:"target,omitempty"`
	Stamp   string `json:"stamp,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// locationList 以空集合统一表示原件缺失、归属不明或在回收站，不泄露旧标题。
type locationList struct {
	Items []locationOption `json:"items"`
}

// snapshotAnchor 只在收藏阅读器内部传递。颜色和批注不参与定位，改变它们不会使引用过期。
type snapshotAnchor struct {
	Exact  string `json:"exact"`
	Prefix string `json:"prefix"`
	Suffix string `json:"suffix"`
}

// snapshotLocation 保存同一条查询读出的正文和锚点。仅收藏自己的阅读器可取得这份完整数据。
type snapshotLocation struct {
	Item   CollectItem     `json:"item"`
	HTML   string          `json:"html"`
	Anchor *snapshotAnchor `json:"anchor,omitempty"`
}

var snapshotMarks = broker.Cap[locationQuery, locationList]("collect.reading_mark.v1")

// 整份快照直接使用自身条目；网页划线只能匹配同规范网址下唯一未回收且有正文的链接。
// 先过滤非网页标记，排除带时间戳的媒体摘录，避免把后者误当成网页位置。查询仅访问收藏自己的表。
const locationRows = `
 FROM collect_items a
 JOIN collect_items b ON b.url_norm=a.url_norm AND b.kind='link' AND b.deleted_at IS NULL
 JOIN collect_snapshots s ON s.item_id=b.id AND s.size>0
 WHERE a.deleted_at IS NULL AND a.url_norm<>'' AND (
 a.id=b.id OR (a.kind='text' AND json_valid(a.meta)
 AND json_type(a.meta,'$.highlight.exact')='text' AND trim(json_extract(a.meta,'$.highlight.exact'))<>''
 AND json_type(a.meta,'$.highlight.timestamp_s') IS NULL
 AND NOT EXISTS(SELECT 1 FROM collect_items other JOIN collect_snapshots snap ON snap.item_id=other.id AND snap.size>0
 WHERE other.url_norm=a.url_norm AND other.id<>b.id AND other.kind='link' AND other.deleted_at IS NULL)))`

// describe 接收是否为整份快照的标志，就地补充显示类型与无隐私的标签，无返回或错误。
func (o *locationOption) describe(whole bool) {
	if strings.TrimSpace(o.Title) == "" {
		o.Title = "未命名快照"
	}
	o.Kind, o.Label = "highlight", "快照划线"
	if whole {
		o.Kind, o.Label = "snapshot", "网页快照"
	}
}

// findLocations 接收请求上下文和标题，返回最近二十个候选及查询错误。只读单语句不持有额外事务，避免解压未选择的正文。
func (s *Store) findLocations(ctx context.Context, query string) (locationList, error) {
	out := locationList{Items: []locationOption{}}
	rows, err := s.db().QueryContext(ctx, `SELECT a.id,substr(b.title,1,180),a.id=b.id`+locationRows+` AND instr(lower(b.title),lower(?))>0 ORDER BY a.created_at DESC,a.id LIMIT 20`, strings.TrimSpace(query))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var o locationOption
		var whole bool
		if err := rows.Scan(&o.Mark, &o.Title, &whole); err != nil {
			return locationList{}, err
		}
		o.describe(whole)
		out.Items = append(out.Items, o)
	}
	return out, rows.Err()
}

// resolveLocation 接收上下文与收藏标记号，返回候选、供本模块使用的当前原件及错误。失效时返回 ErrNotFound。
// 一条只读语句同时取得条目、划线和快照，避免跨查询时发生回收或改版。解压在游标关闭后执行，无需锁住数据库。
func (s *Store) resolveLocation(ctx context.Context, id string) (locationOption, snapshotLocation, error) {
	var o locationOption
	var v snapshotLocation
	var gz []byte
	var meta string
	if len(id) != 36 || uuid.Validate(id) != nil {
		return o, v, ErrNotFound
	}
	err := s.db().QueryRowContext(ctx, `SELECT a.id,b.id,b.title,b.url,b.url_norm,a.meta,s.content_gz`+locationRows+` AND a.id=?`, id).Scan(&o.Mark, &o.Target, &v.Item.Title, &v.Item.URL, &v.Item.URLNorm, &meta, &gz)
	if errors.Is(err, sql.ErrNoRows) {
		return o, v, ErrNotFound
	}
	if err != nil {
		return o, v, err
	}
	o.Title = clipRunes(v.Item.Title, 180)
	o.describe(o.Mark == o.Target)
	v.Item.ID, v.Item.Kind, v.Item.HasSnapshot = o.Target, "link", true
	if o.Kind == "highlight" {
		var anchor struct {
			Highlight snapshotAnchor `json:"highlight"`
		}
		if json.Unmarshal([]byte(meta), &anchor) != nil || strings.TrimSpace(anchor.Highlight.Exact) == "" {
			return o, v, ErrNotFound
		}
		v.Anchor = &anchor.Highlight
	}
	// 快照来自可能离线恢复的压缩记录，不能只相信声明的长度。限制膨胀上限并校验完整压缩流。
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return o, v, ErrNotFound
	}
	defer zr.Close()
	body, err := io.ReadAll(io.LimitReader(zr, CollectSnapshotMaxBytes+1))
	if err != nil || len(body) > CollectSnapshotMaxBytes || len(bytes.TrimSpace(body)) == 0 {
		return o, v, ErrNotFound
	}
	v.HTML = string(body)
	// 对解压后的内容计算版本。跨端重新压缩、重命名、标签或个人备注变化不应让原来的阅读位置失效。
	anchor, _ := json.Marshal(v.Anchor)
	raw, _ := json.Marshal([]string{o.Mark, o.Target, v.Item.URLNorm, string(anchor), fmt.Sprintf("%x", sha256.Sum256(body))})
	o.Stamp = fmt.Sprintf("%x", sha256.Sum256(raw))
	return o, v, ctx.Err()
}

// readingLocations 接收上下文、总线核验的调用身份与只读请求，返回最小消息。拒绝混合检索、批量摘录和非内置学习调用。
func (m *Module) readingLocations(ctx context.Context, c broker.Caller, q locationQuery) (locationList, error) {
	out := locationList{Items: []locationOption{}}
	if !c.Internal || c.Kind != "builtin" || c.ID != "practice" {
		return out, broker.ErrCapabilityDenied
	}
	if q.Action == "find" && len(q.Query) <= 400 && q.Mark == "" && !q.Excerpt {
		return m.st.findLocations(ctx, q.Query)
	}
	if q.Action != "inspect" || q.Query != "" || len(q.Mark) != 36 {
		return out, broker.ErrCapabilityDenied
	}
	o, v, err := m.st.resolveLocation(ctx, q.Mark)
	if errors.Is(err, ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if q.Excerpt && v.Anchor != nil {
		o.Excerpt = clipRunes(v.Anchor.Exact, 500)
	}
	out.Items = append(out.Items, o)
	return out, nil
}

// handleReadingLocation 接收响应和收藏页面发起的版本核对，无返回值。读取与比较使用同一快照，跳转途中版本变化不返回新正文。
// 请求只用于当前阅读器，不允许缓存或回退至原网站；核验失败不返回标题、网址、选段或数据库错误。
func (m *Module) handleReadingLocation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var q struct {
		Mark  string `json:"mark"`
		Stamp string `json:"stamp"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || len(q.Stamp) != 64 {
		httpx.WriteErr(w, 400, errors.New("快照定位无效"))
		return
	}
	o, v, err := m.st.resolveLocation(r.Context(), q.Mark)
	if err != nil || o.Stamp != q.Stamp {
		httpx.WriteErr(w, 409, errors.New("快照已变化或标记不可用，请返回核对原件"))
		return
	}
	httpx.WriteJSON(w, 200, v)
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

var tutorPassage = broker.Cap[tutorPassageRequest, tutorPassageText]("collect.tutor_passage.v1")

// readTutorPassage 接收请求上下文、总线认证身份和单条划线授权，返回当前可用文字或拒绝、读取错误。
// 复用本模块定位器的只读查询和来源权限检查，不持有跨请求锁。每次重新验证原件，版本不符时不得返回新版文字。
func (m *Module) readTutorPassage(ctx context.Context, caller broker.Caller, q tutorPassageRequest) (tutorPassageText, error) {
	var empty tutorPassageText
	// 选段只开放单次讲解和独立出题。两种用途均须经原有调用身份、内容权限和版本校验，不允许整库提取或持久授权。
	if (q.Purpose != "coach" && q.Purpose != "variation") || len(q.Stamp) != 64 || len(q.Mark) != 36 {
		return empty, broker.ErrCapabilityDenied
	}
	result, err := m.readingLocations(ctx, caller, locationQuery{Action: "inspect", Mark: q.Mark, Excerpt: true})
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
