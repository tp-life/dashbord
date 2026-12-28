package books

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	wbsyncer "github.com/tp-life/workbench/syncer"

	rsscontract "dashbord/modules/rss/contract"
)

// syncModule is books' sync module ID (its blob channel is blobs/books/…).
const syncModule = "books"

// hostBlobs is BlobChannel over the host's encrypted sync bucket (host.Context.BlobChannel).
type hostBlobs struct{ h host.Context }

func (b hostBlobs) OpenBooksBlobStore(ctx context.Context) (BlobStore, error) {
	s, err := b.h.BlobChannel(ctx, syncModule)
	if err != nil {
		return nil, err
	}
	return sealedBlobs{s: s, h: b.h}, nil
}

func (b hostBlobs) BooksChannelHint() string { return b.h.BlobChannelHint(syncModule) }

type sealedBlobs struct {
	s *wbsyncer.SealedBlobStore
	h host.Context
}

func (s sealedBlobs) Head(ctx context.Context, key string) error { return s.s.Head(ctx, key) }

func (s sealedBlobs) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := s.s.Get(ctx, key)
	if errors.Is(err, wbsyncer.ErrNotFound) {
		return nil, ErrBlobNotFound
	}
	return data, err
}

func (s sealedBlobs) Put(ctx context.Context, key string, plaintext []byte) error {
	return s.s.Put(ctx, key, plaintext)
}

func (s sealedBlobs) Delete(ctx context.Context, key string) error { return s.s.Delete(ctx, key) }

func (s sealedBlobs) List(ctx context.Context, prefix string) ([]BlobObject, error) {
	objs, err := s.s.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]BlobObject, len(objs))
	for i, o := range objs {
		out[i] = BlobObject{Key: o.Key, LastModified: o.LastModified}
	}
	return out, nil
}

// Usage reports the whole sync bucket's usage against the configured quota.
func (s sealedBlobs) Usage(ctx context.Context) (int64, int64) {
	st := s.h.Store()
	if st == nil {
		return 0, 0
	}
	cfg, err := st.GetSyncSettings()
	if err != nil {
		return 0, 0
	}
	rep, err := wbsyncer.ComputeUsage(ctx, s.s.Backend(), cfg.QuotaMB)
	if err != nil {
		return 0, 0
	}
	return rep.TotalBytes, int64(cfg.QuotaMB) << 20
}

// rssChats is ChatStore over rss.get_chat.v1 / rss.save_chat.v1 (the shared reading_chats table).
type rssChats struct{ m *Module }

func (c rssChats) GetReadingChat(subject string) ([]ChatTurn, error) {
	res, err := rsscontract.GetChatV1.Invoke(context.Background(), c.m.Broker, c.m.ID(), rsscontract.GetChatReq{Subject: subject})
	if err != nil {
		return nil, err
	}
	out := make([]ChatTurn, len(res.Turns))
	for i, t := range res.Turns {
		out[i] = ChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
	}
	return out, nil
}

func (c rssChats) SaveReadingChat(subject string, turns []ChatTurn) error {
	in := rsscontract.Chat{Subject: subject, Turns: make([]rsscontract.ChatTurn, len(turns))}
	for i, t := range turns {
		in.Turns[i] = rsscontract.ChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
	}
	_, err := rsscontract.SaveChatV1.Invoke(context.Background(), c.m.Broker, c.m.ID(), in)
	return err
}

var fallbackBookHTTPClient = &http.Client{Timeout: 60 * time.Second}

// rssClient returns 阅读's proxy-aware HTTP client for rawURL (rss.http_client.v1), falling back
// to a bounded-timeout client (never nil).
func (m *Module) rssClient(ctx context.Context, rawURL string) *http.Client {
	if m.Broker == nil {
		return fallbackBookHTTPClient
	}
	res, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), rsscontract.HTTPClientV1, rawURL)
	if err != nil {
		return fallbackBookHTTPClient
	}
	if c, ok := res.(*http.Client); ok && c != nil {
		return c
	}
	return fallbackBookHTTPClient
}
