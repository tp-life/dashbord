package devtools

import (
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
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

const MaxResponseBytes = 10 << 20 // 10 MB

var varPlaceholderRe = regexp.MustCompile(`\{\{([A-Za-z0-9_.-]+)\}\}`)

// ResolveVars resolves variables by precedence: request > collection > env > global.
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
	apply(env)
	apply(col)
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

// SendHTTPRequest executes an HTTP request with httptrace timing breakdown, optional proxy, TLS skip, and 10MB cap.
func SendHTTPRequest(ctx context.Context, req store.DevtoolsRequest, colAuth *store.DevtoolsAuth, colHeaders []store.DevtoolsKV, vars map[string]string, proxyURL string) (*SendResponse, error) {
	var missingAll []string
	sub := func(s string) string {
		out, miss := SubstituteVars(s, vars)
		missingAll = append(missingAll, miss...)
		return out
	}

	rawURL := strings.TrimSpace(sub(req.URL))
	if rawURL == "" {
		return nil, errors.New("请求地址不能为空")
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		rawURL = "http://" + rawURL
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("无效的 URL: %w", err)
	}
	q := parsedURL.Query()
	for _, p := range req.Params {
		if p.Enabled && p.Key != "" {
			q.Add(sub(p.Key), sub(p.Value))
		}
	}

	// Effective auth (inherit from collection if set)
	auth := req.Auth
	if auth.Type == "inherit" && colAuth != nil {
		auth = *colAuth
	}
	if auth.Type == "apikey" && auth.KeyIn == "query" && auth.KeyName != "" {
		q.Set(sub(auth.KeyName), sub(auth.Secret))
	}
	parsedURL.RawQuery = q.Encode()

	// Build body
	var bodyReader io.Reader
	var autoCT string
	switch req.Body.Mode {
	case "json":
		bodyReader = strings.NewReader(sub(req.Body.Raw))
		autoCT = "application/json"
	case "raw":
		bodyReader = strings.NewReader(sub(req.Body.Raw))
	case "urlencoded":
		form := url.Values{}
		for _, kv := range req.Body.Form {
			if kv.Enabled && kv.Key != "" {
				form.Add(sub(kv.Key), sub(kv.Value))
			}
		}
		bodyReader = strings.NewReader(form.Encode())
		autoCT = "application/x-www-form-urlencoded"
	case "multipart":
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for _, kv := range req.Body.Form {
			if kv.Enabled && kv.Key != "" {
				_ = mw.WriteField(sub(kv.Key), sub(kv.Value))
			}
		}
		_ = mw.Close()
		bodyReader = &buf
		autoCT = mw.FormDataContentType()
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	timeout := time.Duration(req.Options.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 120*time.Second {
		timeout = 30 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// httptrace timing
	var dnsStart, connStart, tlsStart, wroteReq time.Time
	var timing HTTPTiming
	trace := &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { dnsStart = time.Now() },
		DNSDone:              func(httptrace.DNSDoneInfo) { if !dnsStart.IsZero() { timing.DNSMs = time.Since(dnsStart).Milliseconds() } },
		ConnectStart:         func(_, _ string) { connStart = time.Now() },
		ConnectDone:          func(_, _ string, _ error) { if !connStart.IsZero() { timing.ConnectMs = time.Since(connStart).Milliseconds() } },
		TLSHandshakeStart:    func() { tlsStart = time.Now() },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { if !tlsStart.IsZero() { timing.TLSMs = time.Since(tlsStart).Milliseconds() } },
		WroteRequest:         func(httptrace.WroteRequestInfo) { wroteReq = time.Now() },
		GotFirstResponseByte: func() { if !wroteReq.IsZero() { timing.TTFBMs = time.Since(wroteReq).Milliseconds() } },
	}
	reqCtx = httptrace.WithClientTrace(reqCtx, trace)

	httpReq, err := http.NewRequestWithContext(reqCtx, method, parsedURL.String(), bodyReader)
	if err != nil {
		return nil, err
	}

	// Default collection headers then request headers (request overrides)
	for _, h := range colHeaders {
		if h.Enabled && h.Key != "" {
			httpReq.Header.Set(sub(h.Key), sub(h.Value))
		}
	}
	if autoCT != "" && httpReq.Header.Get("Content-Type") == "" {
		httpReq.Header.Set("Content-Type", autoCT)
	}
	for _, h := range req.Headers {
		if h.Enabled && h.Key != "" {
			httpReq.Header.Set(sub(h.Key), sub(h.Value))
		}
	}

	switch auth.Type {
	case "bearer":
		if auth.Secret != "" {
			httpReq.Header.Set("Authorization", "Bearer "+sub(auth.Secret))
		}
	case "basic":
		httpReq.SetBasicAuth(sub(auth.Username), sub(auth.Secret))
	case "apikey":
		if auth.KeyIn != "query" && auth.KeyName != "" {
			httpReq.Header.Set(sub(auth.KeyName), sub(auth.Secret))
		}
	}

	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: req.Options.InsecureTLS}, //nolint:gosec
	}
	proxied := false
	if req.Options.UseProxy && proxyURL != "" {
		if pu, perr := url.Parse(proxyURL); perr == nil {
			tr.Proxy = http.ProxyURL(pu)
			proxied = true
		}
	}
	if publicOnly(ctx) {
		if proxied {
			if err := checkPublicHost(ctx, parsedURL.Hostname()); err != nil {
				return nil, err
			}
		} else {
			tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, Control: httpx.PublicOnlyControl(errPrivateTarget)}).DialContext
		}
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{Transport: tr}
	if !req.Options.FollowRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	t0 := time.Now()
	resp, err := client.Do(httpReq)
	timing.TotalMs = time.Since(t0).Milliseconds()
	if err != nil {
		return &SendResponse{
			Timing:      timing,
			MissingVars: dedupeStrings(missingAll),
			Error:       err.Error(),
		}, nil
	}
	defer resp.Body.Close()

	limited, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return &SendResponse{
			StatusCode:  resp.StatusCode,
			Status:      resp.Status,
			Timing:      timing,
			MissingVars: dedupeStrings(missingAll),
			Error:       err.Error(),
		}, nil
	}
	truncated := len(limited) > MaxResponseBytes
	if truncated {
		limited = limited[:MaxResponseBytes]
	}

	ct := resp.Header.Get("Content-Type")
	isBinary := strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "application/octet-stream") || strings.HasPrefix(ct, "application/pdf")
	bodyStr := string(limited)
	if isBinary {
		bodyStr = base64.StdEncoding.EncodeToString(limited)
	}
	return &SendResponse{
		StatusCode:  resp.StatusCode,
		Status:      resp.Status,
		Headers:     resp.Header,
		ContentType: ct,
		Body:        bodyStr,
		IsBase64:    isBinary,
		Truncated:   truncated,
		SizeBytes:   len(limited),
		Timing:      timing,
		MissingVars: dedupeStrings(missingAll),
	}, nil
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
		case "-F", "--form":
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

// ExportCurl formats a DevtoolsRequest as a copyable curl command.
func ExportCurl(req store.DevtoolsRequest) string {
	var parts []string
	parts = append(parts, "curl")
	if req.Method != "" && req.Method != "GET" {
		parts = append(parts, "-X", req.Method)
	}
	if req.Options.InsecureTLS {
		parts = append(parts, "-k")
	}
	if req.Options.FollowRedirects {
		parts = append(parts, "-L")
	}
	for _, h := range req.Headers {
		if h.Enabled && h.Key != "" {
			parts = append(parts, "-H", shellQuote(h.Key+": "+h.Value))
		}
	}
	if req.Auth.Type == "bearer" && req.Auth.Secret != "" {
		parts = append(parts, "-H", shellQuote("Authorization: Bearer "+req.Auth.Secret))
	} else if req.Auth.Type == "basic" {
		parts = append(parts, "-u", shellQuote(req.Auth.Username+":"+req.Auth.Secret))
	}
	if (req.Body.Mode == "json" || req.Body.Mode == "raw") && req.Body.Raw != "" {
		parts = append(parts, "--data-raw", shellQuote(req.Body.Raw))
	}
	parts = append(parts, shellQuote(req.URL))
	return strings.Join(parts, " ")
}

// ExportGoNetHTTP generates idiomatic, gofmt-formatted, compilable Go net/http code.
func ExportGoNetHTTP(req store.DevtoolsRequest) (string, error) {
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = "GET"
	}
	hasBody := (req.Body.Mode == "json" || req.Body.Mode == "raw") && req.Body.Raw != ""
	var sb strings.Builder
	sb.WriteString("package main\n\nimport (\n\t\"context\"\n\t\"fmt\"\n\t\"io\"\n\t\"net/http\"\n")
	if hasBody {
		sb.WriteString("\t\"strings\"\n")
	}
	sb.WriteString("\t\"time\"\n)\n\n")
	sb.WriteString("func doRequest(ctx context.Context) (string, error) {\n")
	timeout := req.Options.TimeoutSec
	if timeout <= 0 {
		timeout = 30
	}
	sb.WriteString(fmt.Sprintf("\tctx, cancel := context.WithTimeout(ctx, %d*time.Second)\n\tdefer cancel()\n\n", timeout))
	if hasBody {
		sb.WriteString(fmt.Sprintf("\tbody := strings.NewReader(%s)\n", strconv.Quote(req.Body.Raw)))
		sb.WriteString(fmt.Sprintf("\treq, err := http.NewRequestWithContext(ctx, %s, %s, body)\n", strconv.Quote(method), strconv.Quote(req.URL)))
	} else {
		sb.WriteString(fmt.Sprintf("\treq, err := http.NewRequestWithContext(ctx, %s, %s, nil)\n", strconv.Quote(method), strconv.Quote(req.URL)))
	}
	sb.WriteString("\tif err != nil {\n\t\treturn \"\", err\n\t}\n")
	if req.Body.Mode == "json" {
		sb.WriteString("\treq.Header.Set(\"Content-Type\", \"application/json\")\n")
	}
	for _, h := range req.Headers {
		if h.Enabled && h.Key != "" {
			sb.WriteString(fmt.Sprintf("\treq.Header.Set(%s, %s)\n", strconv.Quote(h.Key), strconv.Quote(h.Value)))
		}
	}
	if req.Auth.Type == "bearer" && req.Auth.Secret != "" {
		sb.WriteString(fmt.Sprintf("\treq.Header.Set(\"Authorization\", \"Bearer \"+%s)\n", strconv.Quote(req.Auth.Secret)))
	} else if req.Auth.Type == "basic" {
		sb.WriteString(fmt.Sprintf("\treq.SetBasicAuth(%s, %s)\n", strconv.Quote(req.Auth.Username), strconv.Quote(req.Auth.Secret)))
	}
	sb.WriteString("\tresp, err := http.DefaultClient.Do(req)\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n\tdefer resp.Body.Close()\n")
	sb.WriteString("\traw, err := io.ReadAll(resp.Body)\n\tif err != nil {\n\t\treturn \"\", err\n\t}\n")
	sb.WriteString("\tif resp.StatusCode >= 400 {\n\t\treturn string(raw), fmt.Errorf(\"HTTP %d\", resp.StatusCode)\n\t}\n")
	sb.WriteString("\treturn string(raw), nil\n}\n")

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
