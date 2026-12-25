package assets

import (
	"bytes"
	"context"
	"errors"
	"image"
	"math"
	"math/bits"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	xdraw "golang.org/x/image/draw"
)

const (
	defaultSimilarThreshold = 8 // Hamming distance out of 64 bits (<= 8 => >= 87.5% similarity)
	maxSimilarThreshold     = 18
)

// computeDHash64 computes a 64-bit difference perceptual hash (dHash) by scaling img to 9x8 grayscale
// and comparing adjacent horizontal pixels. Resilient to resizing, recompression, and mild color shifts.
func computeDHash64(img image.Image) uint64 {
	if img == nil {
		return 0
	}
	const w, h = 9, 8
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Src, nil)

	var gray [h][w]uint32
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*dst.Stride + x*4
			r := uint32(dst.Pix[off])
			g := uint32(dst.Pix[off+1])
			b := uint32(dst.Pix[off+2])
			// Rec.601 luma approximation
			gray[y][x] = (r*299 + g*587 + b*114) / 1000
		}
	}
	var hash uint64
	var bit uint
	for y := 0; y < h; y++ {
		for x := 0; x < w-1; x++ {
			if gray[y][x] > gray[y][x+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return hash
}

func computeDHash64FromBytes(data []byte) (uint64, bool) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, false
	}
	if orient := readJPEGExifOrientation(data); orient > 1 {
		img = applyExifOrientation(img, orient)
	}
	return computeDHash64(img), true
}

func dhashDistance(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}

func dhashSimilarityPct(dist int) int {
	if dist <= 0 {
		return 100
	}
	if dist >= 64 {
		return 0
	}
	return int(math.Round((1.0 - float64(dist)/64.0) * 100))
}

// ---------- Cache DB Persistence (regenerable, NEVER synced) ----------

type cachedImageHash struct {
	AssetID     string
	Fingerprint string
	DHash       uint64
}

func (s *Store) UpsertAssetImageHash(assetID, fingerprint string, dhash uint64) error {
	if s.cacheDB() == nil {
		return nil
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO asset_image_hashes (asset_id, fingerprint, dhash, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(asset_id) DO UPDATE SET fingerprint=excluded.fingerprint, dhash=excluded.dhash, updated_at=excluded.updated_at
	`, assetID, fingerprint, int64(dhash), time.Now().Unix())
	return err
}

func (s *Store) GetAssetImageHash(assetID string) (cachedImageHash, bool, error) {
	if s.cacheDB() == nil {
		return cachedImageHash{}, false, nil
	}
	var out cachedImageHash
	var raw int64
	err := s.cacheDB().QueryRow(`SELECT asset_id, fingerprint, dhash FROM asset_image_hashes WHERE asset_id = ?`, assetID).
		Scan(&out.AssetID, &out.Fingerprint, &raw)
	if err != nil {
		return cachedImageHash{}, false, nil
	}
	out.DHash = uint64(raw)
	return out, true, nil
}

func (s *Store) ListAssetImageHashes() (map[string]cachedImageHash, error) {
	out := map[string]cachedImageHash{}
	if s.cacheDB() == nil {
		return out, nil
	}
	rows, err := s.cacheDB().Query(`SELECT asset_id, fingerprint, dhash FROM asset_image_hashes`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var h cachedImageHash
		var raw int64
		if rows.Scan(&h.AssetID, &h.Fingerprint, &raw) == nil {
			h.DHash = uint64(raw)
			out[h.AssetID] = h
		}
	}
	return out, rows.Err()
}

// ensureImageDHash ensures a valid perceptual hash exists in cache.db for image asset a.
// If generateThumb is true and no thumbnail exists yet, it lazily generates one (local or S3).
func (m *Module) ensureImageDHash(ctx context.Context, a Asset, existing map[string]cachedImageHash, generateThumb bool) (uint64, bool) {
	if a.Kind != AssetKindImage {
		return 0, false
	}
	wantFP := mediaCacheFingerprint(a)
	if existing != nil {
		if h, ok := existing[a.ID]; ok && h.Fingerprint == wantFP {
			return h.DHash, true
		}
	} else if h, ok, _ := m.st.GetAssetImageHash(a.ID); ok && h.Fingerprint == wantFP {
		return h.DHash, true
	}

	readThumb := func() ([]byte, bool) {
		c, err := m.st.GetAssetMediaCache(a.ID)
		if err != nil || c.ThumbRel == "" {
			return nil, false
		}
		data, rErr := os.ReadFile(filepath.Join(m.cacheRoot(), c.ThumbRel))
		if rErr != nil || len(data) == 0 {
			return nil, false
		}
		return data, true
	}

	data, ok := readThumb()
	if !ok && generateThumb {
		if _, err := m.probeAndCacheAsset(ctx, a, ""); err == nil {
			data, ok = readThumb()
		}
	}
	if !ok {
		return 0, false
	}
	h, ok := computeDHash64FromBytes(data)
	if !ok {
		return 0, false
	}
	_ = m.st.UpsertAssetImageHash(a.ID, wantFP, h)
	return h, true
}

// ---------- Similar Image Queries ----------

type SimilarImageMatch struct {
	Item       AssetView `json:"item"`
	Distance   int       `json:"distance"`
	Similarity int       `json:"similarity"`
}

type SimilarImageGroup struct {
	ID          string      `json:"id"`
	MaxDistance int         `json:"max_distance"`
	Similarity  int         `json:"similarity"`
	Items       []AssetView `json:"items"`
}

func parseSimilarThreshold(raw string) int {
	t, err := strconv.Atoi(raw)
	if err != nil || t <= 0 {
		return defaultSimilarThreshold
	}
	if t > maxSimilarThreshold {
		return maxSimilarThreshold
	}
	return t
}

func (m *Module) handleFindSimilarItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, err := m.st.GetAsset(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("素材不存在"))
		return
	}
	if target.Kind != AssetKindImage {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("相似图片查找仅支持图片素材"))
		return
	}
	threshold := parseSimilarThreshold(r.URL.Query().Get("threshold"))
	limit := 24
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 100 {
		limit = l
	}

	hashes, _ := m.st.ListAssetImageHashes()
	targetHash, ok := m.ensureImageDHash(r.Context(), target, hashes, true)
	if !ok {
		httpx.WriteErr(w, http.StatusUnprocessableEntity, errors.New("无法生成该图片的感知指纹，请确认原文件可访问"))
		return
	}

	allImages, _, err := m.st.ListAssets(AssetQuery{Kind: AssetKindImage, Limit: AllAssets})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	type hit struct {
		asset Asset
		dist  int
	}
	var hits []hit
	for _, img := range allImages {
		if img.ID == target.ID {
			continue
		}
		h, ok := m.ensureImageDHash(r.Context(), img, hashes, false)
		if !ok {
			continue
		}
		d := dhashDistance(targetHash, h)
		if d <= threshold {
			hits = append(hits, hit{asset: img, dist: d})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].dist != hits[j].dist {
			return hits[i].dist < hits[j].dist
		}
		return hits[i].asset.CreatedAt.After(hits[j].asset.CreatedAt)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}

	rawAssets := make([]Asset, len(hits))
	for i, h := range hits {
		rawAssets[i] = h.asset
	}
	views := m.decorateAssets(rawAssets)
	matches := make([]SimilarImageMatch, len(hits))
	for i, h := range hits {
		matches[i] = SimilarImageMatch{
			Item:       views[i],
			Distance:   h.dist,
			Similarity: dhashSimilarityPct(h.dist),
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id":  target.ID,
		"threshold": threshold,
		"matches":   matches,
	})
}

func (m *Module) handleAnalyticsSimilar(w http.ResponseWriter, r *http.Request) {
	threshold := parseSimilarThreshold(r.URL.Query().Get("threshold"))
	limit := 50
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 200 {
		limit = l
	}

	allImages, _, err := m.st.ListAssets(AssetQuery{Kind: AssetKindImage, Limit: AllAssets})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	hashes, _ := m.st.ListAssetImageHashes()

	type hashedItem struct {
		asset Asset
		hash  uint64
	}
	hashed := make([]hashedItem, 0, len(allImages))
	unhashed := 0
	for _, img := range allImages {
		h, ok := m.ensureImageDHash(r.Context(), img, hashes, false)
		if !ok {
			unhashed++
			continue
		}
		hashed = append(hashed, hashedItem{asset: img, hash: h})
	}

	// Union-Find clustering for images within Hamming distance <= threshold.
	n := len(hashed)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	maxDistByRoot := map[int]int{}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			d := dhashDistance(hashed[i].hash, hashed[j].hash)
			if d <= threshold {
				union(i, j)
			}
		}
	}

	clusters := map[int][]int{}
	for i := 0; i < n; i++ {
		r := find(i)
		clusters[r] = append(clusters[r], i)
	}

	groups := make([]SimilarImageGroup, 0)
	for root, idxs := range clusters {
		if len(idxs) < 2 {
			continue
		}
		maxD := 0
		for a := 0; a < len(idxs); a++ {
			for b := a + 1; b < len(idxs); b++ {
				if d := dhashDistance(hashed[idxs[a]].hash, hashed[idxs[b]].hash); d > maxD {
					maxD = d
				}
			}
		}
		maxDistByRoot[root] = maxD
		// Sort members by resolution descending then newest first so the best candidate is first.
		sort.Slice(idxs, func(i, j int) bool {
			ai, aj := hashed[idxs[i]].asset, hashed[idxs[j]].asset
			pi, pj := ai.Width*ai.Height, aj.Width*aj.Height
			if pi != pj {
				return pi > pj
			}
			if ai.SizeBytes != aj.SizeBytes {
				return ai.SizeBytes > aj.SizeBytes
			}
			return ai.CreatedAt.Before(aj.CreatedAt)
		})
		items := make([]Asset, len(idxs))
		for k, idx := range idxs {
			items[k] = hashed[idx].asset
		}
		groups = append(groups, SimilarImageGroup{
			ID:          items[0].ID,
			MaxDistance: maxD,
			Similarity:  dhashSimilarityPct(maxD),
			Items:       m.decorateAssets(items),
		})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].MaxDistance != groups[j].MaxDistance {
			return groups[i].MaxDistance < groups[j].MaxDistance
		}
		return len(groups[i].Items) > len(groups[j].Items)
	})
	if len(groups) > limit {
		groups = groups[:limit]
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"threshold":      threshold,
		"groups":         groups,
		"hashed_count":   len(hashed),
		"total_images":   len(allImages),
		"unhashed_count": unhashed,
	})
}

// handleBackfillSimilarHashes computes dHash for images that do not yet have one (generating local/cached thumbs as needed).
func (m *Module) handleBackfillSimilarHashes(w http.ResponseWriter, r *http.Request) {
	allImages, _, err := m.st.ListAssets(AssetQuery{Kind: AssetKindImage, Limit: AllAssets})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	hashes, _ := m.st.ListAssetImageHashes()
	computed, failed := 0, 0
	for _, img := range allImages {
		wantFP := mediaCacheFingerprint(img)
		if h, ok := hashes[img.ID]; ok && h.Fingerprint == wantFP {
			continue
		}
		if _, ok := m.ensureImageDHash(r.Context(), img, hashes, true); ok {
			computed++
		} else {
			failed++
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{
		"computed": computed,
		"failed":   failed,
		"total":    len(allImages),
	})
}
