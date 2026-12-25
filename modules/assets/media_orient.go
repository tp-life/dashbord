package assets

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/draw"
	"math"
	"strconv"
	"strings"
	"sync"
)

// mediaCacheVersion bumps whenever thumbnail/preview generation semantics change (e.g. EXIF orientation
// correction in v2) so stale on-disk caches are transparently regenerated on next view.
const mediaCacheVersion = "v2"

// maxMediaConcurrency caps simultaneous server-side probe/thumbnail/preview generations so opening a
// dense asset grid never fans out hundreds of concurrent OSS downloads or ffmpeg processes.
const maxMediaConcurrency = 4

// assetContentFingerprint returns a stable fingerprint representing the asset's current file content.
func assetContentFingerprint(a Asset) string {
	if a.SHA256 != "" {
		return a.SHA256
	}
	if a.ETag != "" {
		return a.ETag
	}
	if a.LocalFP != "" {
		return a.LocalFP
	}
	return fmt.Sprintf("%d-%d", a.SizeBytes, a.UpdatedAt.Unix())
}

// mediaCacheFingerprint is stored in asset_media_cache.fingerprint and checked before serving cached
// thumbs/sprites/waveforms. Any content change or cache-version bump invalidates the cached entry.
func mediaCacheFingerprint(a Asset) string {
	return mediaCacheVersion + ":" + assetContentFingerprint(a)
}

// mediaCacheVersionTag returns a short URL-safe version query token for browser cache busting.
func mediaCacheVersionTag(a Asset) string {
	sum := sha256.Sum256([]byte(mediaCacheFingerprint(a)))
	return hex.EncodeToString(sum[:6])
}

// readJPEGExifOrientation extracts the EXIF Orientation tag (1..8) from raw JPEG bytes.
// Returns 1 (normal) if the input is not a JPEG or carries no valid Orientation tag.
func readJPEGExifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return 1
		}
		for i < len(data) && data[i] == 0xFF {
			i++
		}
		if i >= len(data) {
			return 1
		}
		marker := data[i]
		i++
		// SOS (0xDA) or EOI (0xD9): no more metadata segments.
		if marker == 0xDA || marker == 0xD9 {
			return 1
		}
		// Standalone markers without length.
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if i+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > len(data) {
			return 1
		}
		payload := data[i+2 : i+segLen]
		if marker == 0xE1 && len(payload) >= 14 && string(payload[:6]) == "Exif\x00\x00" {
			if orient := parseTIFFOrientation(payload[6:]); orient >= 1 && orient <= 8 {
				return orient
			}
		}
		i += segLen
	}
	return 1
}

// parseTIFFOrientation parses a TIFF header + IFD0 (used inside JPEG APP1 EXIF) and returns tag 0x0112.
func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 0x002A {
		return 1
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	entries := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	pos := ifdOff + 2
	for n := 0; n < entries && pos+12 <= len(tiff); n++ {
		tag := bo.Uint16(tiff[pos : pos+2])
		typ := bo.Uint16(tiff[pos+2 : pos+4])
		cnt := bo.Uint32(tiff[pos+4 : pos+8])
		if tag == 0x0112 && typ == 3 && cnt >= 1 {
			val := int(bo.Uint16(tiff[pos+8 : pos+10]))
			if val >= 1 && val <= 8 {
				return val
			}
		}
		pos += 12
	}
	return 1
}

// applyExifOrientation transforms img pixels according to EXIF Orientation (1..8) into upright order.
func applyExifOrientation(img image.Image, orientation int) image.Image {
	if img == nil || orientation <= 1 || orientation > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	// Convert to NRGBA/RGBA once for fast direct byte indexing.
	src, ok := img.(*image.RGBA)
	if !ok {
		src = image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	} else if b.Min.X != 0 || b.Min.Y != 0 {
		norm := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(norm, norm.Bounds(), src, b.Min, draw.Src)
		src = norm
	}

	dw, dh := w, h
	if orientation >= 5 && orientation <= 8 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))

	for y := 0; y < h; y++ {
		srcRow := y * src.Stride
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orientation {
			case 2: // flip horizontal
				dx, dy = w-1-x, y
			case 3: // rotate 180
				dx, dy = w-1-x, h-1-y
			case 4: // flip vertical
				dx, dy = x, h-1-y
			case 5: // transpose (flip horizontal + rotate 270 CW)
				dx, dy = y, x
			case 6: // rotate 90 CW
				dx, dy = h-1-y, x
			case 7: // transverse (flip horizontal + rotate 90 CW)
				dx, dy = h-1-y, w-1-x
			case 8: // rotate 270 CW (90 CCW)
				dx, dy = y, w-1-x
			}
			si := srcRow + x*4
			di := dy*dst.Stride + dx*4
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

type ffprobeSideData struct {
	SideDataType string   `json:"side_data_type"`
	Rotation     *float64 `json:"rotation"`
}

// parseFFprobeRotation extracts display rotation degrees (0, 90, 180, 270) from stream tags or side_data_list.
func parseFFprobeRotation(tags map[string]string, sideData []ffprobeSideData) int {
	normalizeDeg := func(deg float64) int {
		r := int(math.Round(deg)) % 360
		if r < 0 {
			r += 360
		}
		switch {
		case r >= 45 && r < 135:
			return 90
		case r >= 135 && r < 225:
			return 180
		case r >= 225 && r < 315:
			return 270
		default:
			return 0
		}
	}
	for _, sd := range sideData {
		if sd.Rotation != nil && *sd.Rotation != 0 {
			return normalizeDeg(*sd.Rotation)
		}
	}
	for k, v := range tags {
		if strings.EqualFold(k, "rotate") {
			if deg, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && deg != 0 {
				return normalizeDeg(deg)
			}
		}
	}
	return 0
}

// inflightCall represents a deduplicated in-flight media operation.
type inflightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

// inflightGroup deduplicates concurrent work for the same key. Callers waiting on an in-flight call
// can respect their own context cancellation without aborting the shared execution for other waiters.
type inflightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*inflightCall[T]
}

func (g *inflightGroup[T]) Do(ctx context.Context, key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = map[string]*inflightCall[T]{}
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-c.done:
			return c.val, c.err
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	c := &inflightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	go func() {
		defer func() {
			g.mu.Lock()
			delete(g.calls, key)
			g.mu.Unlock()
			close(c.done)
		}()
		c.val, c.err = fn()
	}()

	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// acquireMediaSlot waits for a global media-processing concurrency slot or returns ctx.Err().
func (m *Module) acquireMediaSlot(ctx context.Context) (func(), error) {
	m.mediaSemOnce.Do(func() {
		if m.mediaSem == nil {
			m.mediaSem = make(chan struct{}, maxMediaConcurrency)
		}
	})
	select {
	case m.mediaSem <- struct{}{}:
		return func() { <-m.mediaSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
