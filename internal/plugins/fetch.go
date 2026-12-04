package plugins

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Fetch proxy limits.
const (
	fetchDefaultTimeout = 30 * time.Second
	fetchMaxTimeout     = 60 * time.Second
	fetchMaxBody        = 10 << 20
	fetchMaxReqBody     = 4 << 20
	fetchMaxRedirects   = 5
)

// ErrBlockedAddress is returned when a target resolves to a loopback / private / special address.
var ErrBlockedAddress = errors.New("目标地址属于本机或内网，已被 SSRF 防护拦截（可在插件权限中开启本机网络例外）")

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// BlockedIP reports whether ip must not be reached without the local network exception.
func BlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// guardedDialer checks the resolved address at connect time (defeats DNS rebinding).
func guardedDialer(allowLocal bool) *net.Dialer {
	return &net.Dialer{
		Timeout: 15 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			if allowLocal {
				return nil
			}
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || BlockedIP(ip) {
				return ErrBlockedAddress
			}
			return nil
		},
	}
}

// checkResolved resolves host and rejects blocked addresses (used before sending through a proxy,
// where the connection to the target is made by the proxy).
func checkResolved(ctx context.Context, host string) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		if BlockedIP(ip) {
			return ErrBlockedAddress
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("解析域名失败：%w", err)
	}
	for _, a := range addrs {
		if BlockedIP(a) {
			return ErrBlockedAddress
		}
	}
	return nil
}

// FetchRequest is a plugin's cross-origin request.
type FetchRequest struct {
	URL          string            `json:"url"`
	Method       string            `json:"method,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Body         string            `json:"body,omitempty"`
	BodyBase64   bool              `json:"body_base64,omitempty"`
	ResponseType string            `json:"response_type,omitempty"` // text | json | base64
	TimeoutMs    int               `json:"timeout_ms,omitempty"`
}

// FetchResponse is returned to the plugin.
type FetchResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    any               `json:"body"`
	URL     string            `json:"url"`
}

// forbiddenHeaders are never forwarded from a plugin: panel credentials and hop-by-hop headers.
var forbiddenHeaders = map[string]bool{
	"cookie": true, "host": true, "connection": true, "proxy-authorization": true, "proxy-connection": true,
	"transfer-encoding": true, "upgrade": true, "te": true, "trailer": true, "keep-alive": true,
	"content-length": true, "x-dashbord-session": true, "origin": true, "referer": true,
}

// fetcher performs plugin fetches against granted host patterns.
type fetcher struct {
	hosts      []string
	allowLocal bool
	proxy      func(ctx context.Context) (string, error)
	// transport overrides the network (tests).
	transport http.RoundTripper
}

func (f *fetcher) checkURL(ctx context.Context, u *url.URL, viaProxy bool) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("仅支持 http / https")
	}
	if u.User != nil {
		return errors.New("URL 中不允许携带用户名密码")
	}
	if !matchURL(f.hosts, u) {
		return fmt.Errorf("%s 不在插件已授权的 host_permissions 白名单内", u.Scheme+"://"+u.Host)
	}
	if viaProxy && !f.allowLocal {
		return checkResolved(ctx, u.Hostname())
	}
	return nil
}

func (f *fetcher) client(ctx context.Context, viaProxy bool, timeout time.Duration) (*http.Client, error) {
	var tr http.RoundTripper
	switch {
	case f.transport != nil:
		tr = f.transport
	case viaProxy:
		addr, err := f.proxy(ctx)
		if err != nil || strings.TrimSpace(addr) == "" {
			return nil, errors.New("本机代理不可用")
		}
		pu, err := url.Parse("http://" + strings.TrimSpace(addr))
		if err != nil {
			return nil, err
		}
		tr = &http.Transport{Proxy: http.ProxyURL(pu), TLSHandshakeTimeout: 15 * time.Second}
	default:
		tr = &http.Transport{DialContext: guardedDialer(f.allowLocal).DialContext, TLSHandshakeTimeout: 15 * time.Second, Proxy: nil}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= fetchMaxRedirects {
				return fmt.Errorf("重定向超过 %d 次", fetchMaxRedirects)
			}
			return f.checkURL(req.Context(), req.URL, viaProxy)
		},
	}, nil
}

// do runs req directly (dial-time IP checks); on a network failure it retries through proxyd
// (with pre-resolved IP checks) when a proxy is available.
func (f *fetcher) do(ctx context.Context, in FetchRequest) (*FetchResponse, error) {
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil {
		return nil, errors.New("URL 不合法")
	}
	if err := f.checkURL(ctx, u, false); err != nil {
		return nil, err
	}
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default:
		return nil, fmt.Errorf("不支持的请求方法 %s", method)
	}
	var body []byte
	if in.Body != "" {
		if in.BodyBase64 {
			if body, err = base64.StdEncoding.DecodeString(in.Body); err != nil {
				return nil, errors.New("body 不是合法 base64")
			}
		} else {
			body = []byte(in.Body)
		}
	}
	if len(body) > fetchMaxReqBody {
		return nil, errors.New("请求体超过 4 MB 上限")
	}
	timeout := fetchDefaultTimeout
	if in.TimeoutMs > 0 {
		timeout = time.Duration(in.TimeoutMs) * time.Millisecond
	}
	if timeout > fetchMaxTimeout {
		timeout = fetchMaxTimeout
	}

	attempt := func(viaProxy bool) (*http.Response, error) {
		if viaProxy {
			if err := f.checkURL(ctx, u, true); err != nil {
				return nil, err
			}
		}
		c, err := f.client(ctx, viaProxy, timeout)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(string(body)))
		if err != nil {
			return nil, err
		}
		for k, v := range in.Headers {
			if forbiddenHeaders[strings.ToLower(strings.TrimSpace(k))] || strings.ContainsAny(k+v, "\r\n") {
				continue
			}
			req.Header.Set(k, v)
		}
		if req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", "dashbord-plugin")
		}
		return c.Do(req)
	}
	resp, err := attempt(false)
	if err != nil && !errors.Is(err, ErrBlockedAddress) && f.proxy != nil && f.transport == nil && ctx.Err() == nil {
		if r2, err2 := attempt(true); err2 == nil {
			resp, err = r2, nil
		}
	}
	if err != nil {
		if errors.Is(err, ErrBlockedAddress) {
			return nil, ErrBlockedAddress
		}
		return nil, fmt.Errorf("请求失败：%w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应失败：%w", err)
	}
	if len(raw) > fetchMaxBody {
		return nil, errors.New("响应体超过 10 MB 上限（大文件请直接用 <audio>/<img> 加载远端地址）")
	}
	out := &FetchResponse{Status: resp.StatusCode, Headers: map[string]string{}, URL: resp.Request.URL.String()}
	for k, v := range resp.Header {
		if strings.EqualFold(k, "Set-Cookie") {
			continue
		}
		out.Headers[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	switch in.ResponseType {
	case "base64":
		out.Body = base64.StdEncoding.EncodeToString(raw)
	case "json":
		var v any
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, fmt.Errorf("响应不是合法 JSON（HTTP %d）", resp.StatusCode)
			}
		}
		out.Body = v
	default:
		out.Body = string(raw)
	}
	return out, nil
}
