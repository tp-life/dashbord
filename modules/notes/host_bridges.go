package notes

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/hostkit/sshkit"
)

// 外部业务能力 ID 常量与消费侧最小消息结构。
// notes 不导入其他业务模块的任何 Go 包（含 contract），仅通过通用 Broker 能力调用交互。
const (
	capRSSHTMLToMarkdownV1      = "rss.html_to_markdown.v1"
	capScheduleOccurrencesV1    = "schedule.occurrences.v1"
	capScheduleNextOccurrenceV1 = "schedule.next_occurrence.v1"
	capExternalMarketV1         = "market-v2.note_snapshot.v1"
	capWarningsGetSummaryV1     = "warnings.get_summary.v1"
	capCollectGetCardV1         = "collect.get_card.v1"
	capAssetsUploadSourceV1     = "assets.upload_source.v1"
	capAssetsResolveUploadV1    = "assets.resolve_upload.v1"
	capAssetsRegisterUploadV1   = "assets.register_upload.v1"
	capDeployHostDialV1         = "deploy.host_dial.v1"
	capDeployHostLookupV1       = "deploy.host_lookup.v1"
)

type extRSSPageReq struct {
	URL  string `json:"url"`
	HTML string `json:"html"`
}

type extRSSPageRes struct {
	Markdown string `json:"markdown"`
}

type extScheduleOccurrencesReq struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type extScheduleOccurrence struct {
	Title  string    `json:"title"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	AllDay bool      `json:"all_day"`
}

type extScheduleNextReq struct {
	ID string `json:"id"`
}

type extScheduleNextRes struct {
	Found bool                  `json:"found"`
	Item  extScheduleOccurrence `json:"item"`
}

type extMarketSnapshotReq struct {
	Ref    string `json:"ref"`
	Period string `json:"period"`
}

type extMarketSnapshotRes struct {
	Ref       string    `json:"ref"`
	Name      string    `json:"name"`
	Code      string    `json:"code"`
	Exchange  string    `json:"exchange"`
	Period    string    `json:"period"`
	Price     string    `json:"price"`
	Change    string    `json:"change"`
	ChangePct float64   `json:"change_pct"`
	Time      string    `json:"time"`
	Series    []float64 `json:"series"`
	Base      float64   `json:"base"`
	UpGreen   bool      `json:"up_green"`
}

type extWarningsSummaryReq struct {
	ID string `json:"id"`
}

type extWarningsSummaryRes struct {
	Found  bool   `json:"found"`
	Text   string `json:"text"`
	Level  string `json:"level"`
	Status string `json:"status"`
}

type extCollectCardReq struct {
	ID string `json:"id"`
}

type extCollectCardRes struct {
	Found   bool   `json:"found"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Kind    string `json:"kind"`
	Note    string `json:"note"`
	Content string `json:"content"`
	Source  string `json:"source"`
}

type extAssetsUploadSourceReq struct {
	ID string `json:"id"`
}

type extAssetsUploadSourceRes struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	ReadOnly     bool   `json:"read_only"`
	UploadPrefix string `json:"upload_prefix"`
	Endpoint     string `json:"endpoint"`
	Region       string `json:"region"`
	Bucket       string `json:"bucket"`
	AccessKey    string `json:"access_key"`
	SecretKey    string `json:"secret_key"`
	PathStyle    bool   `json:"path_style"`
	PublicACL    bool   `json:"public_acl"`
	PublicBase   string `json:"public_base"`
}

type extAssetsResolveUploadReq struct {
	SourceID     string    `json:"source_id"`
	CustomPrefix string    `json:"custom_prefix"`
	FileName     string    `json:"file_name"`
	At           time.Time `json:"at"`
}

type extAssetsResolveUploadRes struct {
	Key string `json:"key"`
}

type extAssetsRegisterUploadReq struct {
	SourceID  string `json:"source_id"`
	ObjectKey string `json:"object_key"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

type extDeployHostLookupReq struct {
	ID string `json:"id"`
}

type extDeployHostLookupRes struct {
	Found bool   `json:"found"`
	Name  string `json:"name"`
}

var (
	extRSSHTMLToMarkdown   = broker.Cap[extRSSPageReq, extRSSPageRes](capRSSHTMLToMarkdownV1)
	extScheduleOccurrences = broker.Cap[extScheduleOccurrencesReq, []extScheduleOccurrence](capScheduleOccurrencesV1)
	extScheduleNext        = broker.Cap[extScheduleNextReq, extScheduleNextRes](capScheduleNextOccurrenceV1)
	extMarketNoteSnapshot  = broker.Cap[extMarketSnapshotReq, extMarketSnapshotRes](capExternalMarketV1)
	extWarningsGetSummary  = broker.Cap[extWarningsSummaryReq, extWarningsSummaryRes](capWarningsGetSummaryV1)
	extCollectGetCard      = broker.Cap[extCollectCardReq, extCollectCardRes](capCollectGetCardV1)
	extAssetsUploadSource  = broker.Cap[extAssetsUploadSourceReq, extAssetsUploadSourceRes](capAssetsUploadSourceV1)
	extAssetsResolveUpload = broker.Cap[extAssetsResolveUploadReq, extAssetsResolveUploadRes](capAssetsResolveUploadV1)
	extAssetsRegister      = broker.Cap[extAssetsRegisterUploadReq, struct{}](capAssetsRegisterUploadV1)
	extDeployHostLookup    = broker.Cap[extDeployHostLookupReq, extDeployHostLookupRes](capDeployHostLookupV1)
)

// The bridges below give published notes their embedded calendar, market, warning and collect
// cards, image uploads into 素材中心 and publishing to deploy hosts, all through sibling modules'
// capabilities (Register installs them when a host did not inject its own).

// brokerCalendar is CalendarSource over schedule.occurrences.v1 / schedule.next_occurrence.v1.
type brokerCalendar struct{ b *broker.Broker }

func (c brokerCalendar) Range(from, to time.Time) ([]CalendarItem, error) {
	occ, err := extScheduleOccurrences.Invoke(context.Background(), c.b, "notes", extScheduleOccurrencesReq{From: from, To: to})
	if broker.IsUnavailable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]CalendarItem, len(occ))
	for i, o := range occ {
		out[i] = CalendarItem{Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay}
	}
	return out, nil
}

func (c brokerCalendar) Event(id string) (CalendarItem, bool) {
	res, err := extScheduleNext.Invoke(context.Background(), c.b, "notes", extScheduleNextReq{ID: id})
	if err != nil || !res.Found {
		return CalendarItem{}, false
	}
	o := res.Item
	return CalendarItem{Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay}, true
}

// Location is the time zone calendar blocks lay days out in (schedule's, the local zone).
func (c brokerCalendar) Location() *time.Location { return time.Local }

// brokerMarket 只依赖笔记侧的最小报价消息，由外部连接器提供报价。
type brokerMarket struct{ b *broker.Broker }

// Snapshot 接受请求上下文 ctx、标识 ref 和原周期 period，返回发布卡片或能力错误。
// 未安装、停用或授权被拒绝时保留静态内容，不再尝试已退役的内置接口。
func (s brokerMarket) Snapshot(ctx context.Context, ref, period string) (MarketSnapshot, error) {
	if period == "" {
		period = "intraday"
	}
	req := extMarketSnapshotReq{Ref: ref, Period: period}
	r, err := extMarketNoteSnapshot.Invoke(ctx, s.b, "notes", req)
	if err == nil && (r.Ref != ref || r.Price == "" || len(r.Series) > 600 || r.Period != "snapshot" && (r.Period != period || len(r.Series) < 2)) {
		return MarketSnapshot{}, errors.New("外部行情快照无效")
	}
	if err != nil {
		return MarketSnapshot{}, err
	}
	return MarketSnapshot{
		Ref: r.Ref, Name: r.Name, Code: r.Code, Exchange: r.Exchange, Period: r.Period, Price: r.Price,
		Change: r.Change, ChangePct: r.ChangePct, Time: r.Time, Series: r.Series, Base: r.Base, UpGreen: r.UpGreen,
	}, nil
}

// brokerWarnings is WarningSource over warnings.get_summary.v1.
type brokerWarnings struct{ b *broker.Broker }

func (w brokerWarnings) GetSummaryForRender(id string) (text, level, status string, ok bool) {
	res, err := extWarningsGetSummary.Invoke(context.Background(), w.b, "notes", extWarningsSummaryReq{ID: id})
	if err != nil || !res.Found {
		return "", "", "", false
	}
	return res.Text, res.Level, res.Status, true
}

// brokerCollect is CollectSource over collect.get_card.v1.
type brokerCollect struct{ b *broker.Broker }

func (c brokerCollect) GetCollectForRender(id string) (title, url, kind, note, content, source string, ok bool) {
	res, err := extCollectGetCard.Invoke(context.Background(), c.b, "notes", extCollectCardReq{ID: id})
	if err != nil || !res.Found {
		return "", "", "", "", "", "", false
	}
	return res.Title, res.URL, res.Kind, res.Note, res.Content, res.Source, true
}

// brokerAssets is AssetSourceBridge over assets.upload_source / resolve_upload / register_upload.
type brokerAssets struct{ b *broker.Broker }

func (a brokerAssets) GetSource(id string) (*AssetSourceInfo, error) {
	s, err := extAssetsUploadSource.Invoke(context.Background(), a.b, "notes", extAssetsUploadSourceReq{ID: id})
	if err != nil {
		return nil, err
	}
	return &AssetSourceInfo{
		ID: s.ID, Name: s.Name, Kind: s.Kind, ReadOnly: s.ReadOnly, UploadPrefix: s.UploadPrefix,
		Config: ObjectStoreConfig{
			Endpoint: s.Endpoint, Region: s.Region, Bucket: s.Bucket, AccessKey: s.AccessKey, SecretKey: s.SecretKey,
			PathStyle: s.PathStyle, PublicACL: s.PublicACL, PublicBase: s.PublicBase,
		},
	}, nil
}

func (a brokerAssets) ResolveKey(src *AssetSourceInfo, customPrefix, fileName string, now time.Time) (string, error) {
	if src == nil {
		return "", errors.New("素材源不存在")
	}
	res, err := extAssetsResolveUpload.Invoke(context.Background(), a.b, "notes", extAssetsResolveUploadReq{
		SourceID: src.ID, CustomPrefix: customPrefix, FileName: fileName, At: now,
	})
	return res.Key, err
}

func (a brokerAssets) RegisterUpload(rec AssetUploadRecord) {
	_, _ = extAssetsRegister.Invoke(context.Background(), a.b, "notes", extAssetsRegisterUploadReq{
		SourceID: rec.SourceID, ObjectKey: rec.ObjectKey, Kind: rec.Kind, Title: rec.Title, Filename: rec.Filename,
		MimeType: rec.MimeType, SizeBytes: rec.SizeBytes, SHA256: rec.SHA256, Width: rec.Width, Height: rec.Height,
	})
}

// hostLookup resolves a publish target through deploy.host_lookup.v1.
func hostLookup(b *broker.Broker) func(string) (string, error) {
	return func(hostID string) (string, error) {
		res, err := extDeployHostLookup.Invoke(context.Background(), b, "notes", extDeployHostLookupReq{ID: hostID})
		if err != nil {
			return "", err
		}
		if !res.Found {
			return "", errors.New("机器不存在")
		}
		return res.Name, nil
	}
}

// hostDial 接收 b（能力总线），返回按主机标识打开远端写入器的函数。缺席、拒绝或协议错误由调用时报告。
func hostDial(b *broker.Broker) func(context.Context, string) (RemoteWriter, error) {
	// 接收 ctx（发布上下文）与 hostID（主机标识），返回调用方负责关闭的写入器或连接错误。
	return func(ctx context.Context, hostID string) (RemoteWriter, error) {
		if b == nil {
			return nil, broker.ErrCapabilityUnavailable
		}
		raw, err := b.CallLocal(ctx, broker.BuiltinCaller("notes"), capDeployHostDialV1, struct{ HostID string }{hostID})
		if err != nil {
			return nil, err
		}
		c, ok := raw.(*sshkit.Client)
		if !ok || c == nil {
			return nil, errors.New("远端写入连接响应无效")
		}
		return sshWriter{c}, nil
	}
}

type sshWriter struct{ c *sshkit.Client }

func (w sshWriter) WriteFile(ctx context.Context, p string, data []byte, mode uint32) (string, error) {
	return w.c.WriteFile(ctx, p, data, os.FileMode(mode))
}

func (w sshWriter) Close() error { return w.c.Close() }
