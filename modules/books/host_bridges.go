// 书架只通过已声明的公开能力与可选来源协作，能力不可用时保留本模块操作。
package books

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	wbsyncer "github.com/tp-life/workbench/syncer"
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

// rssChats 只通过主题读写伴读消息，存储与并发策略由公开能力提供者负责。
type rssChats struct{ m *Module }

// GetReadingChat 接收书籍主题字符串，返回本机伴读轮次切片或读取错误，不交付其他主题。
func (c rssChats) GetReadingChat(subject string) ([]ChatTurn, error) {
	res, err := readerGetChatV1.Invoke(context.Background(), c.m.Broker, c.m.ID(), readerGetChatReq{Subject: subject})
	if err != nil {
		return nil, err
	}
	out := make([]ChatTurn, len(res.Turns))
	for i, t := range res.Turns {
		out[i] = ChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
	}
	return out, nil
}

// SaveReadingChat 接收主题字符串及本机轮次切片，返回保存错误。按协议发送整份对话，失败不盲目覆盖重试。
func (c rssChats) SaveReadingChat(subject string, turns []ChatTurn) error {
	in := readerChat{Subject: subject, Turns: make([]readerChatTurn, len(turns))}
	for i, t := range turns {
		in.Turns[i] = readerChatTurn{Role: t.Role, Content: t.Content, Quote: t.Quote}
	}
	_, err := readerSaveChatV1.Invoke(context.Background(), c.m.Broker, c.m.ID(), in)
	return err
}

var fallbackBookHTTPClient = &http.Client{Timeout: 60 * time.Second}

// rssClient 接收请求上下文和目标地址字符串，返回代理客户端。来源不可用或响应类型不符时使用限时客户端。
func (m *Module) rssClient(ctx context.Context, rawURL string) *http.Client {
	if m.Broker == nil {
		return fallbackBookHTTPClient
	}
	res, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), readerHTTPClientV1, rawURL)
	if err != nil {
		return fallbackBookHTTPClient
	}
	if c, ok := res.(*http.Client); ok && c != nil {
		return c
	}
	return fallbackBookHTTPClient
}
