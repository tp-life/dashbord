package collect

// Snapshot images (docs/plans/collect.md §5.2): a snapshot keeps the readable article, but its images
// would still point at the original site — they break when the site deletes them or blocks hotlinking
// (WeChat, Zhihu, CSDN …). After a snapshot is saved, its images are downloaded (with the page as
// Referer) into the content-addressed file store and the <img> points at /api/collect/blobs/<sha>,
// keeping the original address in data-orig-src as a fallback. The images are ordinary collect blobs:
// referenced through the snapshot (store.CollectSnapshotImageRefs), synced when file sync is on.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	snapshotImageMax   = 5 << 20  // one image
	snapshotImagesMax  = 30 << 20 // all images of one snapshot
	snapshotImageCount = 120
	snapshotImageConc  = 4
	blobURLPrefix      = "/api/collect/blobs/"
	origSrcAttr        = "data-orig-src"
	imageUserAgent     = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
)

func parseFragment(h string) ([]*html.Node, error) {
	return html.ParseFragment(strings.NewReader(h), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
}

func renderFragment(nodes []*html.Node) string {
	var buf bytes.Buffer
	for _, n := range nodes {
		_ = html.Render(&buf, n)
	}
	return buf.String()
}

func walk(n *html.Node, fn func(*html.Node)) {
	fn(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

func delAttr(n *html.Node, keys ...string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		drop := false
		for _, k := range keys {
			if a.Key == k {
				drop = true
			}
		}
		if !drop {
			out = append(out, a)
		}
	}
	n.Attr = out
}

// fetchImage downloads one image as the page would (Referer = page). SVG is refused: it can carry
// scripts and is rarely the hotlink-protected kind.
func (m *Module) fetchImage(ctx context.Context, src, pageURL string) ([]byte, string, error) {
	if err := m.checkFetchable(ctx, src); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", imageUserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*;q=0.8")
	if pageURL != "" {
		req.Header.Set("Referer", pageURL)
	}
	resp, err := m.client(ctx, src).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, snapshotImageMax+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > snapshotImageMax {
		return nil, "", errors.New("图片过大")
	}
	if len(data) == 0 {
		return nil, "", errors.New("空图片")
	}
	ctype := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if !strings.HasPrefix(ctype, "image/") {
		ctype = http.DetectContentType(data)
	}
	if !strings.HasPrefix(ctype, "image/") || strings.Contains(ctype, "svg") {
		return nil, "", fmt.Errorf("不是图片（%s）", ctype)
	}
	return data, ctype, nil
}

// LocalizeImages downloads the images of snapshot HTML and rewrites them to local file URLs. It returns
// the new HTML and how many images were stored; images that fail keep their original address.
func (m *Module) LocalizeImages(ctx context.Context, snapshot, pageURL string) (string, int, error) {
	nodes, err := parseFragment(snapshot)
	if err != nil {
		return snapshot, 0, err
	}
	var imgs []*html.Node
	srcs := map[string]bool{}
	var order []string
	for _, n := range nodes {
		walk(n, func(x *html.Node) {
			if x.Type != html.ElementNode || x.DataAtom != atom.Img {
				return
			}
			src := strings.TrimSpace(getAttr(x, "src"))
			if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
				return
			}
			imgs = append(imgs, x)
			if !srcs[src] && len(order) < snapshotImageCount {
				srcs[src] = true
				order = append(order, src)
			}
		})
	}
	if len(order) == 0 {
		return snapshot, 0, nil
	}

	var mu sync.Mutex
	local := map[string]string{} // original src → sha
	total := 0
	sem := make(chan struct{}, snapshotImageConc)
	var wg sync.WaitGroup
	for _, src := range order {
		wg.Add(1)
		sem <- struct{}{}
		go func(src string) {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			data, ctype, err := m.fetchImage(ctx, src, pageURL)
			if err != nil {
				return
			}
			mu.Lock()
			if total+len(data) > snapshotImagesMax {
				mu.Unlock()
				return
			}
			total += len(data)
			mu.Unlock()
			name := path.Base(strings.Split(src, "?")[0])
			if name == "" || name == "/" || name == "." {
				name = "image"
			}
			b, err := m.storeBlob(bytes.NewReader(data), name, ctype, snapshotImageMax)
			if err != nil {
				return
			}
			mu.Lock()
			local[src] = b.SHA256
			mu.Unlock()
		}(src)
	}
	wg.Wait()
	if len(local) == 0 {
		return snapshot, 0, nil
	}
	for _, x := range imgs {
		src := strings.TrimSpace(getAttr(x, "src"))
		sha, ok := local[src]
		if !ok {
			continue
		}
		setAttr(x, "src", blobURLPrefix+sha)
		setAttr(x, origSrcAttr, src)
		// Remote candidates would win over the local src.
		delAttr(x, "srcset", "sizes")
		if p := x.Parent; p != nil && p.DataAtom == atom.Picture {
			for c := p.FirstChild; c != nil; {
				next := c.NextSibling
				if c.Type == html.ElementNode && c.DataAtom == atom.Source {
					p.RemoveChild(c)
				}
				c = next
			}
		}
	}
	return renderFragment(nodes), len(local), nil
}

// localizeSnapshotAsync stores the images of an item's snapshot in the background (saving must not
// wait for dozens of downloads). The snapshot is only replaced if it did not change meanwhile.
func (m *Module) localizeSnapshotAsync(itemID, pageURL string) {
	if !m.st.GetCollectLocalSettings().SnapshotImages {
		return
	}
	go func() {
		m.imageSem <- struct{}{}
		defer func() { <-m.imageSem }()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		before, err := m.st.GetCollectSnapshot(itemID)
		if err != nil || before == "" {
			return
		}
		after, n, err := m.LocalizeImages(ctx, before, pageURL)
		if err != nil || n == 0 {
			return
		}
		if cur, _ := m.st.GetCollectSnapshot(itemID); cur != before {
			return
		}
		if err := m.st.SaveCollectSnapshot(itemID, after); err != nil {
			log.Printf("收藏：保存快照图片失败: %v", err)
			return
		}
		m.changed(fmt.Sprintf("快照已保存 %d 张图片", n))
		m.kickWorker()
	}()
}

// resolveSnapshotImages prepares a snapshot for viewing: local images missing on this device are
// pulled from the sync bucket when possible, otherwise they fall back to their original address.
func (m *Module) resolveSnapshotImages(ctx context.Context, snapshot string) string {
	if !strings.Contains(snapshot, blobURLPrefix) {
		return snapshot
	}
	nodes, err := parseFragment(snapshot)
	if err != nil {
		return snapshot
	}
	missing := map[string]bool{}
	var imgs []*html.Node
	for _, n := range nodes {
		walk(n, func(x *html.Node) {
			if x.Type != html.ElementNode || x.DataAtom != atom.Img {
				return
			}
			sha, ok := strings.CutPrefix(getAttr(x, "src"), blobURLPrefix)
			if !ok || !validSHA(sha) {
				return
			}
			imgs = append(imgs, x)
			if !m.hasLocal(sha) {
				missing[sha] = true
			}
		})
	}
	if len(missing) == 0 {
		return snapshot
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	m.st.CollectSnapshotImageRefs() // registers metadata rows so pull can store them
	var wg sync.WaitGroup
	sem := make(chan struct{}, snapshotImageConc)
	for sha := range missing {
		wg.Add(1)
		sem <- struct{}{}
		go func(sha string) {
			defer wg.Done()
			defer func() { <-sem }()
			_ = m.pull(ctx, sha)
		}(sha)
	}
	wg.Wait()
	for _, x := range imgs {
		sha := strings.TrimPrefix(getAttr(x, "src"), blobURLPrefix)
		if !m.hasLocal(sha) {
			if orig := getAttr(x, origSrcAttr); orig != "" {
				setAttr(x, "src", orig)
			}
		}
	}
	return renderFragment(nodes)
}

// snapshotMarkdown converts an item's snapshot to Markdown for 收藏转笔记 ("" without a snapshot).
// Snapshot URLs are already absolute (or local /api/collect/blobs/… paths that must stay relative),
// so no base URL is applied.
func (m *Module) snapshotMarkdown(itemID string) string {
	if m.Pages == nil {
		return ""
	}
	body, err := m.st.GetCollectSnapshot(itemID)
	if err != nil || strings.TrimSpace(body) == "" {
		return ""
	}
	return strings.TrimSpace(m.Pages.HTMLToMarkdown(body, ""))
}
