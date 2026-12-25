package notes

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/tp-life/workbench/broker"

	assetscontract "dashbord/modules/assets/contract"
	collectcontract "dashbord/modules/collect/contract"
	deploycontract "dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/sshkit"
	marketcontract "dashbord/modules/market/contract"
	schedulecontract "dashbord/modules/schedule/contract"
	warningscontract "dashbord/modules/warnings/contract"
)

// The bridges below give published notes their embedded calendar, market, warning and collect
// cards, image uploads into 素材中心 and publishing to deploy hosts, all through sibling modules'
// capabilities (Register installs them when a host did not inject its own).

// brokerCalendar is CalendarSource over schedule.occurrences.v1 / schedule.next_occurrence.v1.
type brokerCalendar struct{ b *broker.Broker }

func (c brokerCalendar) Range(from, to time.Time) ([]CalendarItem, error) {
	occ, err := schedulecontract.OccurrencesV1.Invoke(context.Background(), c.b, "notes", schedulecontract.OccurrencesReq{From: from, To: to})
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
	res, err := schedulecontract.NextOccurrenceV1.Invoke(context.Background(), c.b, "notes", schedulecontract.NextOccurrenceReq{ID: id})
	if err != nil || !res.Found {
		return CalendarItem{}, false
	}
	o := res.Item
	return CalendarItem{Title: o.Title, Start: o.Start, End: o.End, AllDay: o.AllDay}, true
}

// Location is the time zone calendar blocks lay days out in (schedule's, the local zone).
func (c brokerCalendar) Location() *time.Location { return time.Local }

// brokerMarket is MarketSource over market.note_snapshot.v1.
type brokerMarket struct{ b *broker.Broker }

func (s brokerMarket) Snapshot(ctx context.Context, ref, period string) (MarketSnapshot, error) {
	r, err := marketcontract.NoteSnapshotV1.Invoke(ctx, s.b, "notes", marketcontract.SnapshotReq{Ref: ref, Period: period})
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
	res, err := warningscontract.GetSummaryV1.Invoke(context.Background(), w.b, "notes", warningscontract.GetSummaryReq{ID: id})
	if err != nil || !res.Found {
		return "", "", "", false
	}
	return res.Text, res.Level, res.Status, true
}

// brokerCollect is CollectSource over collect.get_card.v1.
type brokerCollect struct{ b *broker.Broker }

func (c brokerCollect) GetCollectForRender(id string) (title, url, kind, note, content, source string, ok bool) {
	res, err := collectcontract.GetCardV1.Invoke(context.Background(), c.b, "notes", collectcontract.GetCardReq{ID: id})
	if err != nil || !res.Found {
		return "", "", "", "", "", "", false
	}
	return res.Title, res.URL, res.Kind, res.Note, res.Content, res.Source, true
}

// brokerAssets is AssetSourceBridge over assets.upload_source / resolve_upload / register_upload.
type brokerAssets struct{ b *broker.Broker }

func (a brokerAssets) GetSource(id string) (*AssetSourceInfo, error) {
	s, err := assetscontract.UploadSourceV1.Invoke(context.Background(), a.b, "notes", assetscontract.UploadSourceReq{ID: id})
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
	res, err := assetscontract.ResolveUploadV1.Invoke(context.Background(), a.b, "notes", assetscontract.ResolveUploadReq{
		SourceID: src.ID, CustomPrefix: customPrefix, FileName: fileName, At: now,
	})
	return res.Key, err
}

func (a brokerAssets) RegisterUpload(rec AssetUploadRecord) {
	_, _ = assetscontract.RegisterUploadV1.Invoke(context.Background(), a.b, "notes", assetscontract.Upload{
		SourceID: rec.SourceID, ObjectKey: rec.ObjectKey, Kind: rec.Kind, Title: rec.Title, Filename: rec.Filename,
		MimeType: rec.MimeType, SizeBytes: rec.SizeBytes, SHA256: rec.SHA256, Width: rec.Width, Height: rec.Height,
	})
}

// hostLookup resolves a publish target through deploy.host_lookup.v1.
func hostLookup(b *broker.Broker) func(string) (string, error) {
	return func(hostID string) (string, error) {
		res, err := deploycontract.HostLookupV1.Invoke(context.Background(), b, "notes", deploycontract.HostLookupReq{ID: hostID})
		if err != nil {
			return "", err
		}
		if !res.Found {
			return "", errors.New("机器不存在")
		}
		return res.Name, nil
	}
}

// hostDial opens an SSH file writer to a publish target through deploy.host_dial.v1.
func hostDial(b *broker.Broker) func(context.Context, string) (RemoteWriter, error) {
	return func(ctx context.Context, hostID string) (RemoteWriter, error) {
		c, err := hostcaps.HostDial(ctx, b, "notes", hostcaps.HostDialArg{HostID: hostID})
		if err != nil {
			return nil, err
		}
		return sshWriter{c}, nil
	}
}

type sshWriter struct{ c *sshkit.Client }

func (w sshWriter) WriteFile(ctx context.Context, p string, data []byte, mode uint32) (string, error) {
	return w.c.WriteFile(ctx, p, data, os.FileMode(mode))
}

func (w sshWriter) Close() error { return w.c.Close() }
