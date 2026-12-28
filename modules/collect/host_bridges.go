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

	rsscontract "dashbord/modules/rss/contract"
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

func (p rssPages) ExtractPage(ctx context.Context, pageURL string) (string, error) {
	res, err := rsscontract.ExtractPageV1.Invoke(ctx, p.m.Broker, p.m.ID(), rsscontract.PageReq{URL: pageURL})
	if err != nil {
		if p.m.Broker == nil {
			return "", module.ErrModuleDisabled
		}
		return "", err
	}
	return res.HTML, nil
}

func (p rssPages) ExtractHTML(pageHTML, pageURL string) (string, error) {
	res, err := rsscontract.ExtractHTMLV1.Invoke(context.Background(), p.m.Broker, p.m.ID(), rsscontract.PageReq{URL: pageURL, HTML: pageHTML})
	if err != nil {
		if p.m.Broker == nil {
			return "", module.ErrModuleDisabled
		}
		return "", err
	}
	return res.HTML, nil
}

func (p rssPages) HTMLToMarkdown(fragment, pageURL string) string {
	res, err := rsscontract.HTMLToMarkdownV1.Invoke(context.Background(), p.m.Broker, p.m.ID(), rsscontract.PageReq{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	return res.Markdown
}

func (p rssPages) SanitizeHTML(fragment, pageURL string) string {
	res, err := rsscontract.SanitizeHTMLV1.Invoke(context.Background(), p.m.Broker, p.m.ID(), rsscontract.PageReq{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	return res.HTML
}

var fallbackCollectHTTPClient = &http.Client{Timeout: 30 * time.Second}

// ClientFor returns 阅读's proxy-aware client for rawURL, falling back to a bounded-timeout client.
func (p rssPages) ClientFor(ctx context.Context, rawURL string) *http.Client {
	if p.m.Broker == nil {
		return fallbackCollectHTTPClient
	}
	res, err := p.m.Broker.CallLocal(ctx, broker.BuiltinCaller(p.m.ID()), rsscontract.HTTPClientV1, rawURL)
	if err != nil {
		return fallbackCollectHTTPClient
	}
	if c, ok := res.(*http.Client); ok && c != nil {
		return c
	}
	return fallbackCollectHTTPClient
}
