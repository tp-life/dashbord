package frp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"

	frpkit "github.com/tp-life/dashbord/modules/hostkit/frp"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// The web services running on this machine, offered by 「暴露本地 Web」. The list is runtime state:
// it is probed on request, never stored, and therefore not part of multi-device sync (tunnels
// themselves are excluded too, see internal/syncer/adapters/frp.go).

const (
	localWebTimeout = time.Second     // one request
	localWebBudget  = 8 * time.Second // the whole scan
)

// LocalWeb is one local port that answers HTTP or HTTPS.
type LocalWeb struct {
	Port      int    `json:"port"`
	IP        string `json:"ip"`     // the address frpc can reach it at
	Scheme    string `json:"scheme"` // http | https
	Process   string `json:"process,omitempty"`
	Dir       string `json:"dir,omitempty"` // working directory name: tells several "node" apart
	Title     string `json:"title,omitempty"`
	Status    int    `json:"status"`               // 0 = a dev server that has not answered yet
	DevServer bool   `json:"dev_server,omitempty"` // likely checks the Host header (Vite...)
	Self      bool   `json:"self,omitempty"`       // Dashbord itself
}

type localListener struct {
	port int
	pid  int32 // 0 = owned by another user (root, Docker)
	ips  []string
}

// localListeners groups the listening TCP sockets by port. Unlike the local services module it
// keeps sockets whose process cannot be seen, such as ports published by Docker.
func localListeners(ctx context.Context) ([]localListener, error) {
	conns, err := psnet.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		return nil, err
	}
	byPort := map[int]*localListener{}
	for _, c := range conns {
		if c.Status != "LISTEN" || c.Laddr.Port == 0 {
			continue
		}
		port := int(c.Laddr.Port)
		l := byPort[port]
		if l == nil {
			l = &localListener{port: port}
			byPort[port] = l
		}
		if l.pid == 0 {
			l.pid = c.Pid
		}
		l.ips = append(l.ips, c.Laddr.IP)
	}
	out := make([]localListener, 0, len(byPort))
	for _, l := range byPort {
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].port < out[j].port })
	return out, nil
}

// dialCandidates orders the addresses to try: IPv4 loopback, IPv6 loopback (dev servers often
// listen on [::1] only), then the specific addresses the service is bound to.
func dialCandidates(ips []string) []string {
	v4, v6 := false, false
	var rest []string
	for _, ip := range ips {
		switch ip {
		case "0.0.0.0", "127.0.0.1", "*", "":
			v4 = true
		case "::":
			v4, v6 = true, true // usually dual-stack
		case "::1":
			v6 = true
		default:
			if a := net.ParseIP(ip); a != nil && !a.IsLinkLocalUnicast() {
				rest = append(rest, ip)
			}
		}
	}
	var out []string
	if v4 {
		out = append(out, "127.0.0.1")
	}
	if v6 {
		out = append(out, "::1")
	}
	sort.Strings(rest)
	return append(out, rest...)
}

var localWebClient = &http.Client{
	Timeout:       localWebTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		// Only reads the title of a service on this machine; its certificate is usually self-signed.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
	},
}

var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

func fetchLocalWeb(ctx context.Context, scheme, ip string, port int) (status int, title string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+net.JoinHostPort(ip, strconv.Itoa(port))+"/", nil)
	if err != nil {
		return 0, "", err
	}
	req.Host = "localhost:" + strconv.Itoa(port)
	req.Header.Set("Accept", "text/html,*/*")
	res, err := localWebClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if m := titleRe.FindSubmatch(body); m != nil {
		title = strings.Join(strings.Fields(html.UnescapeString(string(m[1]))), " ")
		if r := []rune(title); len(r) > 80 {
			title = string(r[:80]) + "…"
		}
	}
	return res.StatusCode, strings.ToValidUTF8(title, ""), nil
}

// probeLocalWeb finds how a listener speaks HTTP; ok is false when it does not.
func probeLocalWeb(ctx context.Context, l localListener) (w LocalWeb, ok bool) {
	for _, ip := range dialCandidates(l.ips) {
		w = LocalWeb{Port: l.port, IP: ip, Scheme: "http"}
		var err error
		if w.Status, w.Title, err = fetchLocalWeb(ctx, "http", ip, l.port); err == nil && w.Status != http.StatusBadRequest {
			w.describe(ctx, l.pid)
			return w, true
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			// Connected but silent: not a web service, unless it is a dev server still compiling
			// its first page.
			w.describe(ctx, l.pid)
			return w, w.DevServer
		}
		// HTTPS servers answer plain HTTP with an error page (400) or drop the connection.
		if status, title, tlsErr := fetchLocalWeb(ctx, "https", ip, l.port); tlsErr == nil {
			w.Scheme, w.Status, w.Title = "https", status, title
			err = nil
		}
		if err == nil {
			w.describe(ctx, l.pid)
			return w, true
		}
	}
	return LocalWeb{}, false
}

var devServerRe = regexp.MustCompile(`(?i)(^|[/\s])(vite|webpack|webpack-dev-server|next|nuxt|nuxi|astro|rsbuild|rspack|parcel|ng|vue-cli-service|react-scripts)(\.m?js)?(\s|$)`)

func (w *LocalWeb) describe(ctx context.Context, pid int32) {
	if pid == 0 {
		return
	}
	w.Self = int(pid) == os.Getpid()
	p, err := process.NewProcessWithContext(ctx, pid)
	if err != nil {
		return
	}
	w.Process, _ = p.NameWithContext(ctx)
	if cwd, err := p.CwdWithContext(ctx); err == nil && cwd != "/" && cwd != "" {
		w.Dir = filepath.Base(cwd)
	}
	if cmd, err := p.CmdlineWithContext(ctx); err == nil {
		w.DevServer = devServerRe.MatchString(cmd)
	}
}

// scanLocalWeb probes listeners in parallel, skipping the ports in skip.
func scanLocalWeb(ctx context.Context, listeners []localListener, skip map[int]bool) []LocalWeb {
	ctx, cancel := context.WithTimeout(ctx, localWebBudget)
	defer cancel()
	found := make([]*LocalWeb, len(listeners))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, l := range listeners {
		if skip[l.port] {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if w, ok := probeLocalWeb(ctx, l); ok {
				found[i] = &w
			}
		}()
	}
	wg.Wait()
	out := []LocalWeb{}
	for _, w := range found {
		if w != nil {
			out = append(out, *w)
		}
	}
	return out
}

// handleLocalWeb lists the web services running on this machine.
func (m *Module) handleLocalWeb(w http.ResponseWriter, r *http.Request) {
	if err := m.localSupported(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	listeners, err := localListeners(r.Context())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, fmt.Errorf("无法读取本机监听端口: %w", err))
		return
	}
	skip := map[int]bool{}
	if clients, err := m.st.ListFrpClientsByHost(""); err == nil {
		for _, c := range clients {
			skip[c.AdminPort] = true
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"services": scanLocalWeb(r.Context(), listeners, skip)})
}

// resolveSharedFolder expands ~/ and refuses folders that would publish private files. Remote
// clients only get the generic checks in Normalize: their disk is not visible from here.
func (m *Module) resolveSharedFolder(clientID string, p *frpkit.Proxy, enabled bool) error {
	if p.Plugin != frpkit.PluginStaticFile {
		return nil
	}
	c, err := m.st.GetFrpClient(clientID)
	if err != nil || !c.IsLocal() {
		return nil
	}
	dir := strings.TrimSpace(p.PluginPath)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
	}
	p.PluginPath = dir
	if !enabled || !filepath.IsAbs(dir) {
		return nil // a tunnel can always be switched off; Normalize reports relative paths
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("找不到要共享的文件夹 %s", dir)
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return fmt.Errorf("%s 不是文件夹", dir)
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if rel, err := filepath.Rel(real, home); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		return errors.New("不能共享整个主目录或它的上级目录，请选择具体的文件夹")
	}
	inside := real
	if rel, err := filepath.Rel(home, real); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		inside = rel
	}
	for _, part := range strings.Split(inside, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") {
			return fmt.Errorf("不能共享隐藏目录（%s），里面通常是密钥或配置", part)
		}
	}
	return nil
}
