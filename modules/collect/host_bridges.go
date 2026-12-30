// 收藏只通过已声明的公开能力与可选来源协作，能力不可用时保留本模块操作。
package collect

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

// syncModule is collect's sync module ID (its blob channel is blobs/collect/…).
const syncModule = "collect"

// hostBlobs is BlobChannel over the host's encrypted sync bucket (host.Context.BlobChannel).
type hostBlobs struct{ h host.Context }

func (b hostBlobs) OpenBlobStore(ctx context.Context) (BlobStore, error) {
	s, err := b.h.BlobChannel(ctx, syncModule)
	if err != nil {
		return nil, err
	}
	return sealedBlobs{s}, nil
}

type sealedBlobs struct{ s *wbsyncer.SealedBlobStore }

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

// hostDeviceName labels uploaded files with the sync device name, falling back to the hostname.
func hostDeviceName(h host.Context) func() string {
	return func() string {
		if _, name := h.DeviceInfo(); name != "" {
			return name
		}
		n, _ := os.Hostname()
		return n
	}
}

// rssPages is PageTools over 阅读's page extraction capabilities (rss.extract_page.v1 …) and its
// proxy-aware HTTP client (rss.http_client.v1).
type rssPages struct{ m *Module }

// ExtractPage 接收上下文和地址字符串，返回可读网页或能力调用错误。取消请求时不另行抓取。
func (p rssPages) ExtractPage(ctx context.Context, pageURL string) (string, error) {
	res, err := readerExtractPageV1.Invoke(ctx, p.m.Broker, p.m.ID(), readerPageReq{URL: pageURL})
	if err != nil {
		if p.m.Broker == nil {
			return "", module.ErrModuleDisabled
		}
		return "", err
	}
	return res.HTML, nil
}

// ExtractHTML 接收已捕获的网页正文及地址字符串，返回处理后的内容或服务错误。
func (p rssPages) ExtractHTML(pageHTML, pageURL string) (string, error) {
	res, err := readerExtractHTMLV1.Invoke(context.Background(), p.m.Broker, p.m.ID(), readerPageReq{URL: pageURL, HTML: pageHTML})
	if err != nil {
		if p.m.Broker == nil {
			return "", module.ErrModuleDisabled
		}
		return "", err
	}
	return res.HTML, nil
}

// HTMLToMarkdown 接收片段与地址字符串，返回转换结果。服务不可用时返回空串，不直接使用未经净化的输入。
func (p rssPages) HTMLToMarkdown(fragment, pageURL string) string {
	res, err := readerHTMLToMarkdownV1.Invoke(context.Background(), p.m.Broker, p.m.ID(), readerPageReq{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	return res.Markdown
}

// SanitizeHTML 接收片段及地址字符串，返回安全正文或空串。能力调用失败时禁止透传原文。
func (p rssPages) SanitizeHTML(fragment, pageURL string) string {
	res, err := readerSanitizeHTMLV1.Invoke(context.Background(), p.m.Broker, p.m.ID(), readerPageReq{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	return res.HTML
}

var fallbackCollectHTTPClient = &http.Client{Timeout: 30 * time.Second}

// ClientFor 接收请求上下文与地址字符串，返回代理客户端。无可用代理能力时退回限时客户端。
func (p rssPages) ClientFor(ctx context.Context, rawURL string) *http.Client {
	if p.m.Broker == nil {
		return fallbackCollectHTTPClient
	}
	res, err := p.m.Broker.CallLocal(ctx, broker.BuiltinCaller(p.m.ID()), readerHTTPClientV1, rawURL)
	if err != nil {
		return fallbackCollectHTTPClient
	}
	if c, ok := res.(*http.Client); ok && c != nil {
		return c
	}
	return fallbackCollectHTTPClient
}
