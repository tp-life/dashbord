package devtools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

const MaxResponseBytes = 10 << 20 // 10 MB

var varPlaceholderRe = regexp.MustCompile(`\{\{([A-Za-z0-9_.-]+)\}\}`)

// ResolveVars resolves variables by precedence: request > env > collection > global (as in Postman, so
// that an environment can override the base_url an imported collection brings along).
func ResolveVars(global, env, col, req []store.DevtoolsVar) map[string]string {
	out := map[string]string{}
	apply := func(list []store.DevtoolsVar) {
		for _, v := range list {
			if v.Enabled && v.Key != "" {
				out[v.Key] = v.Value
			}
		}
	}
	apply(global)
	apply(col)
	apply(env)
	apply(req)
	return out
}

// SubstituteVars replaces {{key}} placeholders and returns the result plus any missing variable names.
func SubstituteVars(input string, vars map[string]string) (string, []string) {
	missingSet := map[string]bool{}
	res := varPlaceholderRe.ReplaceAllStringFunc(input, func(match string) string {
		m := varPlaceholderRe.FindStringSubmatch(match)
		if len(m) < 2 {
			return match
		}
		if v, ok := vars[m[1]]; ok {
			return v
		}
		missingSet[m[1]] = true
		return match
	})
	var missing []string
	for k := range missingSet {
		missing = append(missing, k)
	}
	sort.Strings(missing)
	return res, missing
}

type HTTPTiming struct {
	DNSMs     int64 `json:"dns_ms"`
	ConnectMs int64 `json:"connect_ms"`
	TLSMs     int64 `json:"tls_ms"`
	TTFBMs    int64 `json:"ttfb_ms"`
	TotalMs   int64 `json:"total_ms"`
}

type SendResponse struct {
	StatusCode  int                 `json:"status_code"`
	Status      string              `json:"status"`
	Headers     map[string][]string `json:"headers"`
	ContentType string              `json:"content_type"`
	Body        string              `json:"body"`
	IsBase64    bool                `json:"is_base64,omitempty"`
	Truncated   bool                `json:"truncated,omitempty"`
	SizeBytes   int                 `json:"size_bytes"`
	Stream      bool                `json:"stream,omitempty"` // text/event-stream, delivered as events
	Timing      HTTPTiming          `json:"timing"`
	MissingVars []string            `json:"missing_vars,omitempty"`
	Error       string              `json:"error,omitempty"`
}

type blockPrivateKey struct{}

// WithPublicOnly marks ctx so SendHTTPRequest refuses loopback / private / metadata targets
// (server profile without the net.private capability: the request would originate on the server).
func WithPublicOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, blockPrivateKey{}, true)
}

func publicOnly(ctx context.Context) bool {
	v, _ := ctx.Value(blockPrivateKey{}).(bool)
	return v
}

// checkPublicHost resolves host and rejects it if any address is internal. Needed when a proxy is
// used, because the dial-time guard then only sees the proxy address.
func checkPublicHost(ctx context.Context, host string) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		if httpx.BlockedIP(ip) {
			return errPrivateTarget
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if httpx.BlockedIP(a) {
			return errPrivateTarget
		}
	}
	return nil
}

var errPrivateTarget = errors.New("服务器模式下不能从服务器请求本机或内网地址（需在服务器设置 DASHBORD_ALLOW_EXEC=1）")

// resolvedRequest is a request with variables, params, default headers and auth applied.
type resolvedRequest struct {
	Method  string
	URL     *url.URL
	Header  http.Header
	Body    []byte
	Form    []store.DevtoolsKV // enabled form fields (multipart / urlencoded), substituted
	Missing []string
}

// escapeRawQuery percent-encodes bytes that must not appear in a request line and keeps everything
// else, including the order of parameters (signed URLs depend on it).
func escapeRawQuery(q string) string {
	var b strings.Builder
	for i := 0; i < len(q); i++ {
		if c := q[i]; c <= 0x20 || c >= 0x7f || c == '"' || c == '<' || c == '>' {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// resolveRequest is shared by the HTTP sender, the WebSocket session and the code export.
func resolveRequest(req store.DevtoolsRequest, colAuth *store.DevtoolsAuth, colHeaders []store.DevtoolsKV, vars map[string]string) (*resolvedRequest, error) {
	out := &resolvedRequest{Header: http.Header{}}
	sub := func(s string) string {
		v, miss := SubstituteVars(s, vars)
		out.Missing = append(out.Missing, miss...)
		return v
	}
	ws := req.Kind == store.DevtoolsKindWS

	rawURL := strings.TrimSpace(sub(req.URL))
	if rawURL == "" {
		return nil, errors.New("请求地址不能为空")
	}
	if !strings.Contains(rawURL, "://") {
		if ws {
			rawURL = "ws://" + rawURL
		} else {
			rawURL = "http://" + rawURL
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("无效的 URL: %w", err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if ws {
		switch u.Scheme {
		case "http":
			u.Scheme = "ws"
		case "https":
			u.Scheme = "wss"
		}
		if u.Scheme != "ws" && u.Scheme != "wss" {
			return nil, fmt.Errorf("WebSocket 地址应以 ws:// 或 wss:// 开头")
		}
	} else if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("不支持的协议 %s://（WebSocket 请新建 WebSocket 请求）", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("无效的 URL: 缺少主机名")
	}

	// Effective auth (inherit from collection if set)
	auth := req.Auth
	if auth.Type == "inherit" {
		auth = store.DevtoolsAuth{}
		if colAuth != nil {
			auth = *colAuth
		}
	}
	query := []string{}
	if u.RawQuery != "" {
		query = append(query, escapeRawQuery(u.RawQuery))
	}
	for _, p := range req.Params {
		if p.Enabled && p.Key != "" {
			query = append(query, url.QueryEscape(sub(p.Key))+"="+url.QueryEscape(sub(p.Value)))
		}
	}
	if auth.Type == "apikey" && auth.KeyIn == "query" && auth.KeyName != "" {
		query = append(query, url.QueryEscape(sub(auth.KeyName))+"="+url.QueryEscape(sub(auth.Secret)))
	}
	u.RawQuery = strings.Join(query, "&")
	out.URL = u

	out.Method = strings.ToUpper(strings.TrimSpace(req.Method))
	if out.Method == "" || ws {
		out.Method = http.MethodGet
	}

	var autoCT string
	if !ws {
		switch req.Body.Mode {
		case "json":
			out.Body = []byte(sub(req.Body.Raw))
			autoCT = "application/json"
		case "raw":
			out.Body = []byte(sub(req.Body.Raw))
		case "urlencoded", "multipart":
			for _, kv := range req.Body.Form {
				if kv.Enabled && kv.Key != "" {
					out.Form = append(out.Form, store.DevtoolsKV{Key: sub(kv.Key), Value: sub(kv.Value), Enabled: true})
				}
			}
			if req.Body.Mode == "urlencoded" {
				form := url.Values{}
				for _, kv := range out.Form {
					form.Add(kv.Key, kv.Value)
				}
				out.Body = []byte(form.Encode())
				autoCT = "application/x-www-form-urlencoded"
				break
			}
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			for _, kv := range out.Form {
				_ = mw.WriteField(kv.Key, kv.Value)
			}
			_ = mw.Close()
			out.Body = buf.Bytes()
			autoCT = mw.FormDataContentType()
		}
	}

	// Default collection headers then request headers (request overrides)
	for _, h := range colHeaders {
		if h.Enabled && h.Key != "" {
			out.Header.Set(sub(h.Key), sub(h.Value))
		}
	}
	if autoCT != "" && out.Header.Get("Content-Type") == "" {
		out.Header.Set("Content-Type", autoCT)
	}
	for _, h := range req.Headers {
		if h.Enabled && h.Key != "" {
			out.Header.Set(sub(h.Key), sub(h.Value))
		}
	}
	switch auth.Type {
	case "bearer":
		if auth.Secret != "" {
			out.Header.Set("Authorization", "Bearer "+sub(auth.Secret))
		}
	case "basic":
		cred := sub(auth.Username) + ":" + sub(auth.Secret)
		out.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cred)))
	case "apikey":
		if auth.KeyIn != "query" && auth.KeyName != "" {
			out.Header.Set(sub(auth.KeyName), sub(auth.Secret))
		}
	}
	out.Missing = dedupeStrings(out.Missing)
	return out, nil
}

// route is how the target is reached: TLS settings, proxy and the server-mode address guard.
type route struct {
	TLS   *tls.Config
	Proxy func(*http.Request) (*url.URL, error)
	Dial  func(ctx context.Context, network, addr string) (net.Conn, error)
}

func buildRoute(ctx context.Context, opts store.DevtoolsRequestOptions, proxyURL, host string) (route, error) {
	rt := route{TLS: &tls.Config{InsecureSkipVerify: opts.InsecureTLS}} //nolint:gosec
	if opts.UseProxy {
		if proxyURL == "" {
			return rt, errors.New("已开启「通过 proxyd 代理发送」，但 proxyd 未连接")
		}
		pu, err := url.Parse(proxyURL)
		if err != nil {
			return rt, fmt.Errorf("代理地址无效: %w", err)
		}
		rt.Proxy = http.ProxyURL(pu)
	}
	if publicOnly(ctx) {
		if rt.Proxy != nil {
			return rt, checkPublicHost(ctx, host)
		}
		rt.Dial = (&net.Dialer{Timeout: 30 * time.Second, Control: httpx.PublicOnlyControl(errPrivateTarget)}).DialContext
	}
	return rt, nil
}

func requestTimeout(opts store.DevtoolsRequestOptions) time.Duration {
	d := time.Duration(opts.TimeoutSec) * time.Second
	if d <= 0 || d > 120*time.Second {
		d = 30 * time.Second
	}
	return d
}

// SSEEvent is one event of a text/event-stream response.
type SSEEvent struct {
	ID    string `json:"id,omitempty"`
	Event string `json:"event,omitempty"`
	Data  string `json:"data"`
	AtMs  int64  `json:"at_ms"` // since the request was sent
}

// StreamSink receives a text/event-stream response while it arrives. An error from either callback
// stops reading.
type StreamSink struct {
	Head  func(*SendResponse) error
	Event func(SSEEvent) error
}

// sseIdleTimeout ends a stream that went silent.
const sseIdleTimeout = 10 * time.Minute

var errSSEIdle = errors.New("超过 10 分钟没有新数据，已断开")

// SendHTTPRequest executes an HTTP request with httptrace timing breakdown, optional proxy, TLS skip, and 10MB cap.
func SendHTTPRequest(ctx context.Context, req store.DevtoolsRequest, colAuth *store.DevtoolsAuth, colHeaders []store.DevtoolsKV, vars map[string]string, proxyURL string) (*SendResponse, error) {
	return sendHTTP(ctx, req, colAuth, colHeaders, vars, proxyURL, nil)
}

// sendHTTP sends the request. With a sink, a text/event-stream response is delivered event by event
// and the timeout only covers the wait for the response headers.
func sendHTTP(ctx context.Context, req store.DevtoolsRequest, colAuth *store.DevtoolsAuth, colHeaders []store.DevtoolsKV, vars map[string]string, proxyURL string, sink *StreamSink) (*SendResponse, error) {
	res, err := resolveRequest(req, colAuth, colHeaders, vars)
	if err != nil {
		return nil, err
	}
	rt, err := buildRoute(ctx, req.Options, proxyURL, res.URL.Hostname())
	if err != nil {
		return nil, err
	}

	timeout := requestTimeout(req.Options)
	errTimeout := fmt.Errorf("请求超时（%d 秒）", int(timeout/time.Second))
	reqCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	deadline := time.AfterFunc(timeout, func() { cancel(errTimeout) })
	defer deadline.Stop()
	reason := func(err error) string {
		if cause := context.Cause(reqCtx); cause != nil {
			if errors.Is(cause, context.Canceled) {
				return "已取消"
			}
			return cause.Error()
		}
		return err.Error()
	}

	// httptrace timing. Callbacks can run on other goroutines, even after the request returned.
	var mu sync.Mutex
	var dnsStart, connStart, tlsStart, wroteReq time.Time
	var timing HTTPTiming
	mark := func(at *time.Time) { mu.Lock(); *at = time.Now(); mu.Unlock() }
	lap := func(from *time.Time, to *int64) {
		mu.Lock()
		if !from.IsZero() {
			*to = time.Since(*from).Milliseconds()
		}
		mu.Unlock()
	}
	snapshot := func() HTTPTiming { mu.Lock(); defer mu.Unlock(); return timing }
	trace := &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { mark(&dnsStart) },
		DNSDone:              func(httptrace.DNSDoneInfo) { lap(&dnsStart, &timing.DNSMs) },
		ConnectStart:         func(_, _ string) { mark(&connStart) },
		ConnectDone:          func(_, _ string, _ error) { lap(&connStart, &timing.ConnectMs) },
		TLSHandshakeStart:    func() { mark(&tlsStart) },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { lap(&tlsStart, &timing.TLSMs) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { mark(&wroteReq) },
		GotFirstResponseByte: func() { lap(&wroteReq, &timing.TTFBMs) },
	}

	var body io.Reader
	if len(res.Body) > 0 {
		body = bytes.NewReader(res.Body)
	}
	httpReq, err := http.NewRequestWithContext(httptrace.WithClientTrace(reqCtx, trace), res.Method, res.URL.String(), body)
	if err != nil {
		return nil, err
	}
	httpReq.Header = res.Header
	if h := res.Header.Get("Host"); h != "" {
		httpReq.Host = h
		httpReq.Header.Del("Host")
	}

	tr := &http.Transport{TLSClientConfig: rt.TLS, Proxy: rt.Proxy, DialContext: rt.Dial}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	if !req.Options.FollowRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	} else if publicOnly(ctx) && rt.Proxy != nil {
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("重定向超过 10 次")
			}
			return checkPublicHost(next.Context(), next.URL.Hostname())
		}
	}

	t0 := time.Now()
	resp, err := client.Do(httpReq)
	headMs := time.Since(t0).Milliseconds()
	out := &SendResponse{MissingVars: res.Missing}
	finish := func(err error) *SendResponse {
		out.Timing = snapshot()
		out.Timing.TotalMs = time.Since(t0).Milliseconds()
		if err != nil {
			out.Error = reason(err)
		}
		return out
	}
	if err != nil {
		return finish(err), nil
	}
	defer resp.Body.Close()
	out.StatusCode, out.Status, out.Headers = resp.StatusCode, resp.Status, resp.Header
	out.ContentType = resp.Header.Get("Content-Type")

	if sink != nil && strings.HasPrefix(strings.ToLower(out.ContentType), "text/event-stream") {
		deadline.Stop()
		out.Stream = true
		out.Timing = snapshot()
		out.Timing.TotalMs = headMs
		if err := sink.Head(out); err != nil {
			return finish(err), nil
		}
		idle := time.AfterFunc(sseIdleTimeout, func() { cancel(errSSEIdle) })
		defer idle.Stop()
		n, err := readSSE(resp.Body, func(ev SSEEvent) error {
			idle.Reset(sseIdleTimeout)
			ev.AtMs = time.Since(t0).Milliseconds()
			return sink.Event(ev)
		})
		out.SizeBytes = n
		return finish(err), nil
	}

	limited, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if len(limited) > MaxResponseBytes {
		out.Truncated = true
		limited = limited[:MaxResponseBytes]
	}
	out.SizeBytes = len(limited)
	out.IsBase64 = isBinaryBody(out.ContentType, limited)
	if out.IsBase64 {
		out.Body = base64.StdEncoding.EncodeToString(limited)
	} else {
		out.Body = string(limited)
	}
	return finish(err), nil
}

// isBinaryBody reports whether body has to be transferred as base64. Text in a legacy encoding is
// not valid UTF-8 either; it is shown as text (with replacement characters) when declared as such.
func isBinaryBody(contentType string, body []byte) bool {
	ct := strings.ToLower(contentType)
	if strings.HasPrefix(ct, "image/") && !strings.HasPrefix(ct, "image/svg") {
		return true
	}
	if strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") {
		return false
	}
	return !utf8.Valid(body)
}

// readSSE parses a text/event-stream body and returns the number of bytes read.
func readSSE(r io.Reader, emit func(SSEEvent) error) (int, error) {
	total := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var ev SSEEvent
	var data []string
	flush := func() error {
		if len(data) == 0 {
			ev.Event = ""
			return nil
		}
		ev.Data = strings.Join(data, "\n")
		err := emit(ev)
		ev.Event, data = "", nil // the ID stays in effect for later events
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		if total == 0 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		total += len(sc.Bytes()) + 1
		if line == "" {
			if err := flush(); err != nil {
				return total, err
			}
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "data":
			data = append(data, value)
		case "event":
			ev.Event = value
		case "id":
			ev.ID = value
		}
	}
	if err := sc.Err(); err != nil {
		return total, err
	}
	// Some APIs end the stream without the closing blank line; showing the event beats dropping it.
	return total, flush()
}

// ---------------------------------------------------------------- Curl Import / Export & Go Codegen

// ParseCurl parses common curl command invocations (-X, -H, -d/--data/--data-raw/--data-urlencode, -u, -F, -k, -L).
func ParseCurl(cmd string) (*store.DevtoolsRequest, error) {
	tokens := splitShellTokens(cmd)
	if len(tokens) == 0 {
		return nil, errors.New("空的 curl 命令")
	}
	if strings.EqualFold(tokens[0], "curl") {
		tokens = tokens[1:]
	}
	req := &store.DevtoolsRequest{
		Method:  "GET",
		Params:  []store.DevtoolsKV{},
		Headers: []store.DevtoolsKV{},
		Options: store.DevtoolsRequestOptions{TimeoutSec: 30, FollowRedirects: true},
	}
	methodExplicit := false
	var dataParts []string

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		next := func() string {
			if i+1 < len(tokens) {
				i++
				return tokens[i]
			}
			return ""
		}
		switch tok {
		case "-X", "--request":
			req.Method = strings.ToUpper(next())
			methodExplicit = true
		case "-H", "--header":
			hv := next()
			if k, v, ok := strings.Cut(hv, ":"); ok {
				req.Headers = append(req.Headers, store.DevtoolsKV{Key: strings.TrimSpace(k), Value: strings.TrimSpace(v), Enabled: true})
			}
		case "-d", "--data", "--data-raw", "--data-binary", "--data-ascii":
			dataParts = append(dataParts, next())
		case "--data-urlencode":
			v := next()
			k, val, _ := strings.Cut(v, "=")
			req.Body.Mode = "urlencoded"
			req.Body.Form = append(req.Body.Form, store.DevtoolsKV{Key: k, Value: val, Enabled: true})
			if !methodExplicit {
				req.Method = "POST"
			}
		case "-F", "--form", "--form-string":
			v := next()
			k, val, _ := strings.Cut(v, "=")
			req.Body.Mode = "multipart"
			req.Body.Form = append(req.Body.Form, store.DevtoolsKV{Key: k, Value: val, Enabled: true})
			if !methodExplicit {
				req.Method = "POST"
			}
		case "-u", "--user":
			u, p, _ := strings.Cut(next(), ":")
			req.Auth = store.DevtoolsAuth{Type: "basic", Username: u, Secret: p, HasSecret: p != ""}
		case "-k", "--insecure":
			req.Options.InsecureTLS = true
		case "-L", "--location":
			req.Options.FollowRedirects = true
		case "--compressed":
			// handled natively by Go net/http
		default:
			if strings.HasPrefix(tok, "http://") || strings.HasPrefix(tok, "https://") || (!strings.HasPrefix(tok, "-") && req.URL == "") {
				req.URL = tok
			}
		}
	}
	if len(dataParts) > 0 {
		if !methodExplicit {
			req.Method = "POST"
		}
		joined := strings.Join(dataParts, "&")
		req.Body.Raw = joined
		var js any
		if json.Unmarshal([]byte(joined), &js) == nil {
			req.Body.Mode = "json"
		} else {
			req.Body.Mode = "raw"
		}
	}
	if req.URL == "" {
		return nil, errors.New("未在 curl 命令中找到 URL")
	}
	if req.Name == "" {
		if u, err := url.Parse(req.URL); err == nil {
			req.Name = req.Method + " " + u.Path
		} else {
			req.Name = req.Method + " " + req.URL
		}
	}
	return req, nil
}

// sortedHeaders returns header names in a stable order.
func sortedHeaders(h http.Header) []string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ExportCurl formats a resolved request as a copyable curl command.
func ExportCurl(res *resolvedRequest, opts store.DevtoolsRequestOptions) string {
	multi := strings.HasPrefix(res.Header.Get("Content-Type"), "multipart/form-data; boundary=") && len(res.Form) > 0
	parts := []string{"curl"}
	defaultMethod := http.MethodGet
	if len(res.Body) > 0 || multi {
		defaultMethod = http.MethodPost
	}
	if res.Method == http.MethodHead {
		parts = append(parts, "-I")
	} else if res.Method != defaultMethod {
		parts = append(parts, "-X", res.Method)
	}
	if opts.InsecureTLS {
		parts = append(parts, "-k")
	}
	if opts.FollowRedirects {
		parts = append(parts, "-L")
	}
	for _, k := range sortedHeaders(res.Header) {
		if multi && k == "Content-Type" {
			continue // curl writes it with its own boundary
		}
		parts = append(parts, "-H", shellQuote(k+": "+res.Header.Get(k)))
	}
	if multi {
		for _, kv := range res.Form {
			parts = append(parts, "--form-string", shellQuote(kv.Key+"="+kv.Value))
		}
	} else if len(res.Body) > 0 {
		parts = append(parts, "--data-raw", shellQuote(string(res.Body)))
	}
	return strings.Join(append(parts, shellQuote(res.URL.String())), " ")
}

// ExportGoNetHTTP generates idiomatic, gofmt-formatted, compilable Go net/http code.
func ExportGoNetHTTP(res *resolvedRequest, opts store.DevtoolsRequestOptions) (string, error) {
	imports := []string{"context", "fmt", "io", "net/http", "time"}
	body := "nil"
	if len(res.Body) > 0 {
		imports = append(imports, "strings")
		body = "strings.NewReader(" + strconv.Quote(string(res.Body)) + ")"
	}
	client := ""
	if opts.InsecureTLS {
		imports = append(imports, "crypto/tls")
		client += "Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},\n"
	}
	if !opts.FollowRedirects {
		client += "CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },\n"
	}
	if client != "" {
		client = "\n" + client
	}
	sort.Strings(imports)
	var sb strings.Builder
	sb.WriteString("package main\n\nimport (\n")
	for _, i := range imports {
		fmt.Fprintf(&sb, "\t%q\n", i)
	}
	fmt.Fprintf(&sb, ")\n\nfunc doRequest(ctx context.Context) (string, error) {\nctx, cancel := context.WithTimeout(ctx, %d*time.Second)\ndefer cancel()\n\n", int(requestTimeout(opts)/time.Second))
	fmt.Fprintf(&sb, "req, err := http.NewRequestWithContext(ctx, %q, %s, %s)\nif err != nil {\nreturn \"\", err\n}\n", res.Method, strconv.Quote(res.URL.String()), body)
	for _, k := range sortedHeaders(res.Header) {
		v := strconv.Quote(res.Header.Get(k))
		if k == "Host" {
			fmt.Fprintf(&sb, "req.Host = %s\n", v)
			continue
		}
		fmt.Fprintf(&sb, "req.Header.Set(%q, %s)\n", k, v)
	}
	fmt.Fprintf(&sb, "client := &http.Client{%s}\nresp, err := client.Do(req)\n", client)
	sb.WriteString("if err != nil {\nreturn \"\", err\n}\ndefer resp.Body.Close()\nraw, err := io.ReadAll(resp.Body)\nif err != nil {\nreturn \"\", err\n}\n")
	sb.WriteString("if resp.StatusCode >= 400 {\nreturn string(raw), fmt.Errorf(\"HTTP %d\", resp.StatusCode)\n}\nreturn string(raw), nil\n}\n")
	formatted, err := format.Source([]byte(sb.String()))
	if err != nil {
		return sb.String(), err
	}
	return string(formatted), nil
}

func splitShellTokens(s string) []string {
	s = strings.ReplaceAll(s, "\\\r\n", " ")
	s = strings.ReplaceAll(s, "\\\n", " ")
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
