package proxyd

import (
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// ConsoleProxy serves the full proxyd web console on a separate local port with single sign-on:
// the panel guard (core.Server.GuardSibling) authenticates the user with the dashbord session, and
// this proxy injects proxyd's Basic credentials.
//
// A separate port is used because proxyd's SPA requests root paths (/api, /assets), so it cannot be
// mounted under a sub-path. proxyd's own write guard (Origin must match Host) stays enabled: the
// browser Origin was already verified against this listener, then it is rewritten to proxyd's own
// origin together with the Host header.
type ConsoleProxy struct {
	Integration *Integration
	// Enabled reports whether the user turned the integration on.
	Enabled func() bool
}

func (c *ConsoleProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.Enabled != nil && !c.Enabled() {
		http.Error(w, "proxyd 未启用：请先在 Dashbord「外部工具」中配置并启用", http.StatusConflict)
		return
	}
	client, err := c.Integration.Client()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	base, err := url.Parse(client.BaseURL)
	if err != nil || base.Host == "" {
		http.Error(w, "proxyd 地址无效", http.StatusBadGateway)
		return
	}
	origin := base.Scheme + "://" + base.Host
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(base)
			pr.Out.Host = base.Host
			// Never forward the panel's own credentials to proxyd.
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			if client.Username != "" || client.Password != "" {
				pr.Out.SetBasicAuth(client.Username, client.Password)
			}
			if pr.In.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", origin)
			}
			if ref := pr.In.Header.Get("Referer"); ref != "" {
				if u, err := url.Parse(ref); err == nil {
					u.Scheme, u.Host = base.Scheme, base.Host
					pr.Out.Header.Set("Referer", u.String())
				}
			}
			pr.Out.Header.Del("X-Forwarded-For")
		},
		ModifyResponse: func(resp *http.Response) error {
			// Avoid the browser's Basic-auth prompt if proxyd ever rejects the injected credentials.
			resp.Header.Del("WWW-Authenticate")
			// Rewrite absolute redirects to proxyd back to this listener.
			if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, origin) {
				resp.Header.Set("Location", strings.TrimPrefix(loc, origin))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "无法连接 proxyd: "+err.Error(), http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

// ConsoleURL returns the single-sign-on console URL for a browser that reached the panel at
// panelHost (the request Host). The proxy listens on consoleAddr; the browser must use the same
// hostname as the panel so the session cookie is sent. ok is false when the listener is not
// reachable under that hostname (e.g. it binds loopback but the panel was opened over the LAN).
func ConsoleURL(panelHost, consoleAddr string, tls bool) (string, bool) {
	if consoleAddr == "" {
		return "", false
	}
	lh, port, err := net.SplitHostPort(consoleAddr)
	if err != nil {
		return "", false
	}
	ph := panelHost
	if h, _, err := net.SplitHostPort(panelHost); err == nil {
		ph = h
	}
	ph = strings.Trim(ph, "[]")
	reachable := lh == "" || lh == "0.0.0.0" || lh == "::" || strings.EqualFold(lh, ph) ||
		(isLoopback(lh) && isLoopback(ph))
	if !reachable {
		return "", false
	}
	scheme := "http"
	if tls {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(ph, port) + "/", true
}

func isLoopback(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
