package collect

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// 失效链接检查: started by hand, one run at a time. Results stay on this device.

const (
	linkCheckHosts   = 8                      // hosts checked at the same time
	linkCheckTimeout = 15 * time.Second       // per request
	linkCheckPause   = 300 * time.Millisecond // between two requests to one host
)

// linkCheckState is the progress of the current or last run.
type linkCheckState struct {
	Running   bool `json:"running"`
	Total     int  `json:"total"`
	Done      int  `json:"done"`
	Cancelled bool `json:"cancelled"`
}

type linkChecker struct {
	mu     sync.Mutex
	state  linkCheckState
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// probeLink requests raw and classifies the answer. noHost reports a domain that does not resolve:
// that only means "dead" when this device is online, which the caller decides.
func (m *Module) probeLink(ctx context.Context, raw string) (status string, code int, noHost bool) {
	ctx, cancel := context.WithTimeout(ctx, linkCheckTimeout)
	defer cancel()
	err := m.checkFetchable(ctx, raw)
	var resp *http.Response
	if err == nil {
		var req *http.Request
		if req, err = http.NewRequestWithContext(ctx, http.MethodGet, raw, nil); err == nil {
			req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Dashbord/1.0; +collect)")
			req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
			req.Close = true
			resp, err = m.client(ctx, raw).Do(req)
		}
	}
	if err != nil {
		var dns *net.DNSError
		return store.CollectLinkUnknown, 0, errors.As(err, &dns) && dns.IsNotFound
	}
	_ = resp.Body.Close() // the status line is enough
	switch c := resp.StatusCode; {
	case c == http.StatusNotFound || c == http.StatusGone:
		return store.CollectLinkDead, c, false
	case c >= 400:
		return store.CollectLinkUnknown, c, false
	default:
		return store.CollectLinkOK, c, false
	}
}

// startLinkCheck begins a run; false when one is already going.
func (m *Module) startLinkCheck() (bool, error) {
	c := &m.links
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Running {
		return false, nil
	}
	targets, err := m.st.CollectLinkTargets()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.state = linkCheckState{Running: true, Total: len(targets)}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer cancel()
		m.runLinkCheck(ctx, targets)
		c.mu.Lock()
		c.state.Running = false
		c.state.Cancelled = ctx.Err() != nil
		c.mu.Unlock()
		m.changed("链接检查完成")
	}()
	return true, nil
}

func (m *Module) runLinkCheck(ctx context.Context, targets []store.CollectLinkTarget) {
	var order []string
	hosts := map[string][]store.CollectLinkTarget{}
	for _, t := range targets {
		h := ""
		if u, err := url.Parse(t.URL); err == nil {
			h = strings.ToLower(u.Hostname())
		}
		if hosts[h] == nil {
			order = append(order, h)
		}
		hosts[h] = append(hosts[h], t)
	}
	queue := make(chan string)
	go func() {
		defer close(queue)
		for _, h := range order {
			select {
			case queue <- h:
			case <-ctx.Done():
				return
			}
		}
	}()
	save := func(t store.CollectLinkTarget, status string, code int) {
		if err := m.st.SaveCollectLinkCheck(t, status, code); err != nil {
			log.Printf("收藏：保存链接检查结果失败: %v", err)
		}
	}
	var (
		mu     sync.Mutex
		online bool
		noHost []store.CollectLinkTarget
		wg     sync.WaitGroup
	)
	for range linkCheckHosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for h := range queue {
				for i, t := range hosts[h] {
					if i > 0 {
						select {
						case <-time.After(linkCheckPause):
						case <-ctx.Done():
						}
					}
					if ctx.Err() != nil {
						return
					}
					status, code, missing := m.probeLink(ctx, t.URL)
					if ctx.Err() != nil {
						return // cut off by the cancel: not a result
					}
					mu.Lock()
					online = online || code > 0
					if missing {
						noHost = append(noHost, t)
					}
					mu.Unlock()
					if !missing {
						save(t, status, code)
					}
					m.links.mu.Lock()
					m.links.state.Done++
					m.links.mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	// Offline, every domain looks missing. Trust "no such domain" only when some site did answer.
	status := store.CollectLinkUnknown
	if online {
		status = store.CollectLinkDead
	}
	for _, t := range noHost {
		save(t, status, 0)
	}
}

// stopLinkCheck cancels the current run and waits for it.
func (m *Module) stopLinkCheck() {
	m.links.mu.Lock()
	if m.links.cancel != nil {
		m.links.cancel()
	}
	m.links.mu.Unlock()
	m.links.wg.Wait()
}

func (m *Module) handleLinkCheck(w http.ResponseWriter, _ *http.Request) {
	sum, err := m.st.CollectLinkSummary()
	if err != nil {
		writeErr(w, err)
		return
	}
	m.links.mu.Lock()
	state := m.links.state
	m.links.mu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"state": state, "summary": sum})
}

func (m *Module) handleStartLinkCheck(w http.ResponseWriter, r *http.Request) {
	if _, err := m.startLinkCheck(); err != nil {
		writeErr(w, err)
		return
	}
	m.handleLinkCheck(w, r)
}

func (m *Module) handleCancelLinkCheck(w http.ResponseWriter, r *http.Request) {
	m.stopLinkCheck()
	m.handleLinkCheck(w, r)
}
