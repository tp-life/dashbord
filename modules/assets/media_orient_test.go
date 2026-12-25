package assets

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// makeJPEGWithExifOrientation builds a valid JPEG containing an APP1 EXIF segment with tag 0x0112.
func makeJPEGWithExifOrientation(t *testing.T, img image.Image, orient uint16, littleEndian bool) []byte {
	t.Helper()
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	jb := raw.Bytes()
	if len(jb) < 2 || jb[0] != 0xFF || jb[1] != 0xD8 {
		t.Fatal("invalid jpeg")
	}

	var bo binary.ByteOrder = binary.BigEndian
	endianTag := []byte("MM")
	if littleEndian {
		bo = binary.LittleEndian
		endianTag = []byte("II")
	}
	// TIFF header (8) + IFD count (2) + 1 entry (12) + next IFD offset (4) = 26 bytes
	tiff := make([]byte, 26)
	copy(tiff[0:2], endianTag)
	bo.PutUint16(tiff[2:4], 0x002A)
	bo.PutUint32(tiff[4:8], 8)
	bo.PutUint16(tiff[8:10], 1)
	bo.PutUint16(tiff[10:12], 0x0112) // Orientation tag
	bo.PutUint16(tiff[12:14], 3)      // SHORT
	bo.PutUint32(tiff[14:18], 1)      // count = 1
	bo.PutUint16(tiff[18:20], orient) // value
	bo.PutUint32(tiff[22:26], 0)

	payload := append([]byte("Exif\x00\x00"), tiff...)
	segLen := uint16(len(payload) + 2)

	var out bytes.Buffer
	out.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(payload)
	out.Write(jb[2:])
	return out.Bytes()
}

func TestReadJPEGExifOrientationAndApply(t *testing.T) {
	// Create a 40x20 landscape image with a red top-left quadrant so rotation is verifiable.
	src := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			if x < 10 && y < 10 {
				src.SetRGBA(x, y, color.RGBA{R: 240, G: 20, B: 20, A: 255})
			} else {
				src.SetRGBA(x, y, color.RGBA{R: 20, G: 20, B: 240, A: 255})
			}
		}
	}

	for _, le := range []bool{true, false} {
		for orient := uint16(1); orient <= 8; orient++ {
			data := makeJPEGWithExifOrientation(t, src, orient, le)
			got := readJPEGExifOrientation(data)
			if got != int(orient) {
				t.Fatalf("le=%v orient=%d: readJPEGExifOrientation=%d", le, orient, got)
			}
		}
	}

	// Orientation 6 (90 CW): 40x20 becomes 20x40 portrait; top-left red moves to top-right.
	rot6Data := makeJPEGWithExifOrientation(t, src, 6, true)
	w, h, _, thumb, ok := extractImageInfo(rot6Data)
	if !ok || w != 20 || h != 40 {
		t.Fatalf("orient 6 extractImageInfo: ok=%v got %dx%d, want 20x40", ok, w, h)
	}
	thumbImg, _, err := image.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatalf("decode thumb: %v", err)
	}
	if tb := thumbImg.Bounds(); tb.Dx() != 20 || tb.Dy() != 40 {
		t.Fatalf("orient 6 thumb bounds: %dx%d, want 20x40", tb.Dx(), tb.Dy())
	}
	r, _, b, _ := thumbImg.At(16, 4).RGBA()
	if r>>8 < 180 || b>>8 > 80 {
		t.Fatalf("orient 6 top-right pixel expected reddish, got r=%d b=%d", r>>8, b>>8)
	}

	// Orientation 8 (270 CW / 90 CCW): 40x20 becomes 20x40; top-left red moves to bottom-left.
	rot8 := applyExifOrientation(src, 8)
	if rot8.Bounds().Dx() != 20 || rot8.Bounds().Dy() != 40 {
		t.Fatalf("orient 8 bounds: %v", rot8.Bounds())
	}
	r8, _, b8, _ := rot8.At(2, 36).RGBA()
	if r8>>8 < 200 || b8>>8 > 50 {
		t.Fatalf("orient 8 bottom-left pixel expected red, got r=%d b=%d", r8>>8, b8>>8)
	}

	// Orientation 3 (180): 40x20 stays 40x20; top-left red moves to bottom-right.
	rot3 := applyExifOrientation(src, 3)
	r3, _, b3, _ := rot3.At(38, 18).RGBA()
	if r3>>8 < 200 || b3>>8 > 50 {
		t.Fatalf("orient 3 bottom-right pixel expected red, got r=%d b=%d", r3>>8, b3>>8)
	}
}

func TestParseFFprobeRotation(t *testing.T) {
	neg90 := -90.0
	pos90 := 90.0
	pos180 := 180.0
	cases := []struct {
		name string
		tags map[string]string
		sd   []ffprobeSideData
		want int
	}{
		{"none", nil, nil, 0},
		{"tag 90", map[string]string{"rotate": "90"}, nil, 90},
		{"tag -90", map[string]string{"Rotate": "-90"}, nil, 270},
		{"side_data -90", nil, []ffprobeSideData{{SideDataType: "Display Matrix", Rotation: &neg90}}, 270},
		{"side_data 90", nil, []ffprobeSideData{{SideDataType: "Display Matrix", Rotation: &pos90}}, 90},
		{"side_data 180", nil, []ffprobeSideData{{SideDataType: "Display Matrix", Rotation: &pos180}}, 180},
	}
	for _, tc := range cases {
		if got := parseFFprobeRotation(tc.tags, tc.sd); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestThumbCacheInvalidatesOnFingerprintOrVersionMismatch(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	dir := t.TempDir()
	mod := New(wb, dir)

	vol := t.TempDir()
	// Write a landscape JPEG with EXIF orient 6 (should render as 20x40 portrait).
	img1 := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			img1.SetRGBA(x, y, color.RGBA{R: 20, G: 200, B: 20, A: 255})
		}
	}
	p := filepath.Join(vol, "photo.jpg")
	if err := os.WriteFile(p, makeJPEGWithExifOrientation(t, img1, 6, true), 0o644); err != nil {
		t.Fatal(err)
	}

	src, err := st.CreateAssetSource(AssetSource{Name: "盘", Kind: AssetSourceLocal, LocalRootPath: vol})
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := st.UpsertAsset(Asset{
		SourceID:  src.ID,
		ObjectKey: "photo.jpg",
		Kind:      AssetKindImage,
		Filename:  "photo.jpg",
		MimeType:  "image/jpeg",
		ETag:      "etag-v1",
		SizeBytes: 123,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Seed a stale v1 cache entry (no "v2:" prefix) with dummy bytes.
	staleRel := filepath.Join("thumbs", a.ID+".jpg")
	if err := writeFileAtomic(filepath.Join(mod.cacheRoot(), staleRel), []byte("stale-v1-thumb")); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAssetMediaCache(AssetMediaCache{
		AssetID:     a.ID,
		Fingerprint: "etag-v1", // legacy format without v2:
		ThumbRel:    staleRel,
		ByteSize:    14,
	}); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	mod.Mount(r)

	// Decorated URL must carry ?v=<tag>
	view := mod.decorateAsset(a, src)
	if !strings.Contains(view.ThumbURL, "?v=") {
		t.Fatalf("expected versioned thumb url, got %q", view.ThumbURL)
	}

	// Fetching /thumb must detect stale fingerprint and regenerate a real 20x40 portrait JPEG.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/items/"+a.ID+"/thumb", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("thumb status %d", rec.Code)
	}
	gotImg, _, err := image.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("regenerated thumb not valid image: %v", err)
	}
	if gotImg.Bounds().Dx() != 20 || gotImg.Bounds().Dy() != 40 {
		t.Fatalf("regenerated thumb bounds %dx%d, want 20x40", gotImg.Bounds().Dx(), gotImg.Bounds().Dy())
	}

	// DB dimensions must also be updated to portrait 20x40!
	updated, err := st.GetAsset(a.ID)
	if err != nil || updated.Width != 20 || updated.Height != 40 {
		t.Fatalf("updated asset dimensions %dx%d, want 20x40 (err=%v)", updated.Width, updated.Height, err)
	}
	// Changing ETag changes the version tag in ThumbURL.
	a2 := updated
	a2.ETag = "etag-v2"
	if mod.decorateAsset(a2, src).ThumbURL == view.ThumbURL {
		t.Fatalf("ThumbURL version tag should change when ETag changes")
	}
}

func TestMediaSingleflightAndConcurrencyCap(t *testing.T) {
	var fg inflightGroup[int]
	var calls atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := fg.Do(context.Background(), "same-key", func() (int, error) {
				calls.Add(1)
				time.Sleep(30 * time.Millisecond)
				return 42, nil
			})
			if err != nil || v != 42 {
				t.Errorf("unexpected result: %d %v", v, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("expected 1 singleflight execution, got %d", calls.Load())
	}

	// Concurrency semaphore cap check
	wb, _ := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	var active, peak atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := mod.acquireMediaSlot(context.Background())
			if err != nil {
				t.Errorf("acquireMediaSlot: %v", err)
				return
			}
			defer rel()
			cur := active.Add(1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			active.Add(-1)
		}()
	}
	wg.Wait()
	if peak.Load() > maxMediaConcurrency {
		t.Fatalf("concurrency peak %d exceeded cap %d", peak.Load(), maxMediaConcurrency)
	}
}

func TestVideoPortraitRotationAndSeekSprite(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	vol := t.TempDir()
	vidPath := filepath.Join(vol, "portrait.mp4")

	// Generate a 3s 320x180 video and tag it with a 90° Display Matrix rotation (vertical phone capture).
	rawPath := filepath.Join(vol, "raw.mp4")
	cmd := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=3:size=320x180:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		rawPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg test video generation failed: %v %s", err, out)
	}
	rotCmd := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-display_rotation", "90", "-i", rawPath, "-c", "copy", vidPath,
	)
	if out, err := rotCmd.CombinedOutput(); err != nil {
		// Fallback for older ffmpeg without -display_rotation.
		rotCmd2 := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
			"-i", rawPath, "-c", "copy", "-metadata:s:v:0", "rotate=90", vidPath,
		)
		if out2, err2 := rotCmd2.CombinedOutput(); err2 != nil {
			t.Skipf("ffmpeg rotate tagging failed: %v %s / %v %s", err, out, err2, out2)
		}
	}
	_ = os.Remove(rawPath)

	src, err := st.CreateAssetSource(AssetSource{Name: "视频盘", Kind: AssetSourceLocal, LocalRootPath: vol})
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := st.UpsertAsset(Asset{
		SourceID:  src.ID,
		ObjectKey: "portrait.mp4",
		Kind:      AssetKindVideo,
		Filename:  "portrait.mp4",
		MimeType:  "video/mp4",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	probed, err := mod.probeAndCacheAsset(context.Background(), a, "")
	if err != nil {
		t.Fatalf("probe video: %v", err)
	}
	if probed.Width != 180 || probed.Height != 320 {
		t.Fatalf("rotated portrait video expected 180x320, got %dx%d (aspect=%s)", probed.Width, probed.Height, probed.AspectRatio)
	}
	if probed.AspectRatio != "9:16" {
		t.Fatalf("expected 9:16 aspect ratio, got %q", probed.AspectRatio)
	}
	cache, err := st.GetAssetMediaCache(a.ID)
	if err != nil || cache.SpriteRel == "" {
		t.Fatalf("expected seek sprite to be generated: cache=%+v err=%v", cache, err)
	}
	var meta map[string]int
	if err := json.Unmarshal([]byte(cache.SpriteMetaJSON), &meta); err != nil || meta["cols"] != 4 || meta["rows"] != 3 || meta["count"] != 12 {
		t.Fatalf("unexpected sprite meta: %s", cache.SpriteMetaJSON)
	}
	spriteBytes, err := os.ReadFile(filepath.Join(mod.cacheRoot(), cache.SpriteRel))
	if err != nil {
		t.Fatalf("read sprite file: %v", err)
	}
	spriteImg, _, err := image.Decode(bytes.NewReader(spriteBytes))
	if err != nil {
		t.Fatalf("decode sprite jpeg: %v", err)
	}
	if spriteImg.Bounds().Dx() != meta["tile_w"]*4 || spriteImg.Bounds().Dy() != meta["tile_h"]*3 {
		t.Fatalf("sprite image dimensions %v do not match 4x3 tiles %dx%d", spriteImg.Bounds(), meta["tile_w"], meta["tile_h"])
	}
}
