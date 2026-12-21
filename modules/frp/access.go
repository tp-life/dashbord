package frp

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// confStr / confInt / confList read a proxy conf as frps reports it (camelCase since 0.52,
// snake_case before).
func confStr(c map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := c[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func confInt(c map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := c[k].(type) {
		case float64:
			return int(v)
		case string:
			if n, err := strconv.Atoi(v); err == nil {
				return n
			}
		}
	}
	return 0
}

func confList(c map[string]any, keys ...string) []string {
	var out []string
	for _, k := range keys {
		switch v := c[k].(type) {
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok && s != "" {
					out = append(out, s)
				}
			}
		case string:
			for _, s := range strings.Split(v, ",") {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return out
}

func withPort(host string, port, dflt int) string {
	if port == 0 || port == dflt {
		return host
	}
	return host + ":" + strconv.Itoa(port)
}

// proxyAccess lists the public addresses of a proxy as seen by visitors.
func proxyAccess(srv *FrpServer, info *ServerInfo, p *ServerProxy) []string {
	c := p.Conf
	if c == nil {
		return nil
	}
	var out []string
	switch p.Type {
	case frpkit.TypeTCP, frpkit.TypeUDP:
		if rp := confInt(c, "remotePort", "remote_port"); rp > 0 {
			addr := srv.Addr + ":" + strconv.Itoa(rp)
			if p.Type == frpkit.TypeUDP {
				addr = "udp://" + addr
			}
			out = append(out, addr)
		}
	case frpkit.TypeHTTP, "https":
		root := info.SubdomainHost
		if root == "" {
			root = srv.SubdomainHost
		}
		// Dashbord-installed servers serve subdomains over HTTPS through Caddy.
		caddy := srv.Managed && srv.SubdomainHost != ""
		var hosts []string
		hosts = append(hosts, confList(c, "customDomains", "custom_domains")...)
		if sub := confStr(c, "subdomain", "sub_domain"); sub != "" && root != "" {
			hosts = append(hosts, sub+"."+root)
		}
		for _, h := range hosts {
			switch {
			case p.Type == "https":
				out = append(out, "https://"+withPort(h, info.VhostHTTPSPort, 443))
			case caddy && strings.HasSuffix(h, "."+srv.SubdomainHost):
				out = append(out, "https://"+h)
			case info.VhostHTTPPort > 0:
				out = append(out, "http://"+withPort(h, info.VhostHTTPPort, 80))
			}
		}
	}
	return out
}

// handleServerToken reveals the token, for configuring a client by hand.
func (m *Module) handleServerToken(w http.ResponseWriter, r *http.Request) {
	srv, err := m.st.GetFrpServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到该服务端"))
		return
	}
	if srv.Token == "" {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("没有记录该服务端的 Token"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"token": srv.Token})
}
