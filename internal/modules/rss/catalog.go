package rss

import (
	_ "embed"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
)

// Discovery catalogue bundled with the panel:
//   - data/independent-blogs.json: Chinese independent blogs from timqian/chinese-independent-blogs
//     (MIT, see data/LICENSE-chinese-independent-blogs);
//   - data/podcast-feeds.json: podcast feed addresses listed by joeseesun/qiaomu-ai-rss.

//go:embed data/independent-blogs.json
var blogsJSON []byte

//go:embed data/podcast-feeds.json
var podcastsJSON []byte

//go:embed data/tech-videos.json
var techVideosJSON []byte

// CatalogItem is one suggested feed.
type CatalogItem struct {
	Name     string   `json:"name"`
	URL      string   `json:"url"`
	Site     string   `json:"site,omitempty"`
	Tags     []string `json:"tags"`
	Kind     string   `json:"kind"` // blog | podcast
	Language string   `json:"language,omitempty"`
}

// TagCount is a tag with the number of catalogue items carrying it.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

var (
	catalogOnce sync.Once
	catalog     []CatalogItem
	catalogTags []TagCount
)

func loadCatalog() {
	var blogs struct {
		Items []struct {
			Name string   `json:"name"`
			URL  string   `json:"url"`
			Site string   `json:"site"`
			Tags []string `json:"tags"`
		} `json:"items"`
	}
	if err := json.Unmarshal(blogsJSON, &blogs); err != nil {
		log.Printf("[rss] 读取博客目录失败: %v", err)
	}
	var pods struct {
		Items []struct {
			Name     string `json:"name"`
			URL      string `json:"url"`
			Language string `json:"language"`
		} `json:"items"`
	}
	if err := json.Unmarshal(podcastsJSON, &pods); err != nil {
		log.Printf("[rss] 读取播客目录失败: %v", err)
	}
	counts := map[string]int{}
	for _, b := range blogs.Items {
		tags := b.Tags
		if tags == nil {
			tags = []string{}
		}
		catalog = append(catalog, CatalogItem{Name: b.Name, URL: b.URL, Site: b.Site, Tags: tags, Kind: "blog"})
		for _, t := range tags {
			counts[t]++
		}
	}
	for _, p := range pods.Items {
		catalog = append(catalog, CatalogItem{Name: strings.TrimSuffix(p.Name, " — Podcast"), URL: p.URL, Tags: []string{"播客"}, Kind: "podcast", Language: p.Language})
	}
	counts["播客"] += len(pods.Items)
	var vids struct {
		Items []struct {
			Name string   `json:"name"`
			URL  string   `json:"url"`
			Site string   `json:"site"`
			Tags []string `json:"tags"`
			Kind string   `json:"kind"`
		} `json:"items"`
	}
	if err := json.Unmarshal(techVideosJSON, &vids); err == nil {
		for _, v := range vids.Items {
			tags := v.Tags
			if len(tags) == 0 {
				tags = []string{"技术视频"}
			}
			k := v.Kind
			if k == "" {
				k = "youtube"
			}
			catalog = append(catalog, CatalogItem{Name: v.Name, URL: v.URL, Site: v.Site, Tags: tags, Kind: k})
			for _, t := range tags {
				counts[t]++
			}
		}
	}
	for t, n := range counts {
		catalogTags = append(catalogTags, TagCount{t, n})
	}
	sort.Slice(catalogTags, func(i, j int) bool {
		if catalogTags[i].Count != catalogTags[j].Count {
			return catalogTags[i].Count > catalogTags[j].Count
		}
		return catalogTags[i].Tag < catalogTags[j].Tag
	})
}

// searchCatalog filters the catalogue by tag and query (name, URL, tags), at most limit items.
func searchCatalog(q, tag string, limit int) (items []CatalogItem, total int, tags []TagCount) {
	catalogOnce.Do(loadCatalog)
	q = strings.ToLower(strings.TrimSpace(q))
	items = []CatalogItem{}
	for _, it := range catalog {
		if tag != "" && !contains(it.Tags, tag) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.URL+" "+it.Site+" "+strings.Join(it.Tags, " ")), q) {
			continue
		}
		total++
		if len(items) < limit {
			items = append(items, it)
		}
	}
	return items, total, catalogTags
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
