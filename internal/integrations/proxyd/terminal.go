package proxyd

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"

	"dashbord/internal/connector"
	"dashbord/internal/httpx"
)

// handleTerminal proxies proxyd's browser terminal WebSocket (GET /api/remote/terminal).
//
// The browser authenticates to dashbord as usual; the upgraded connection is forwarded to proxyd
// with the integration's credentials. Cookies and the browser's Origin are dropped: proxyd checks
// Origin against its own host, and a request without Origin is a non-browser (server) client.
// proxyd returns 404 while its web terminal switch is off.
func (p *Integration) handleTerminal(w http.ResponseWriter, r *http.Request) {
	c, err := p.Client()
	if err != nil {
		writeErr(w, err)
		return
	}
	base, err := connector.NormalizeBaseURL(c.BaseURL)
	if err != nil {
		writeErr(w, err)
		return
	}
	target, err := url.Parse(base)
	if err != nil {
		writeErr(w, err)
		return
	}
	q := url.Values{}
	for _, k := range []string{"cols", "rows"} {
		if n, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil && n > 0 && n <= 1000 {
			q.Set(k, strconv.Itoa(n))
		}
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = target.Path + "/api/remote/terminal"
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = q.Encode()
			pr.Out.Host = target.Host
			for _, h := range []string{"Origin", "Cookie", "Authorization", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Referer"} {
				pr.Out.Header.Del(h)
			}
			c.Authorize(pr.Out)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "proxyd: " + err.Error()})
		},
	}
	proxy.ServeHTTP(w, r)
}
