package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	defaultMediaCacheMaxBytes   int64 = 2 << 30 // 2 GB
	defaultPreviewCacheMaxBytes int64 = 512 << 20
	maxDecodeImagePixels              = 100_000_000 // ~100 MP cap to prevent image decompression bombs
	maxWaveformPCMBytes         int64 = 64 << 20    // cap raw PCM memory during waveform extraction
)

func (m *Module) cacheRoot() string {
	return filepath.Join(m.DataDir, "cache", "assets")
}

func detectFFTools() (ffmpegPath, ffprobePath string) {
	ffmpegPath, _ = exec.LookPath("ffmpeg")
	ffprobePath, _ = exec.LookPath("ffprobe")
	return ffmpegPath, ffprobePath
}

func detectImageTools() (magickPath, sipsPath string) {
	if p, err := exec.LookPath("magick"); err == nil {
		magickPath = p
	} else if p, err := exec.LookPath("convert"); err == nil {
		magickPath = p
	}
	sipsPath, _ = exec.LookPath("sips")
	return magickPath, sipsPath
}

// needsWebPreviewTranscode reports whether an image format is not natively renderable
// in Chromium/Firefox/Edge <img> tags and requires server-side JPEG preview transcoding.
func needsWebPreviewTranscode(filename, mimeType string) bool {
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch mt {
	case "image/tiff", "image/x-tiff", "image/heic", "image/heif", "image/heic-sequence", "image/heif-sequence":
		return true
	}
	switch strings.ToLower(path.Ext(strings.TrimSpace(filename))) {
	case ".tif", ".tiff", ".heic", ".heif":
		return true
	}
	return false
}

type ffprobeOutput struct {
	Streams []struct {
		CodecType    string            `json:"codec_type"`
		CodecName    string            `json:"codec_name"`
		Width        int               `json:"width"`
		Height       int               `json:"height"`
		AvgFrameRate string            `json:"avg_frame_rate"`
		RFrameRate   string            `json:"r_frame_rate"`
		SampleRate   string            `json:"sample_rate"`
		Channels     int               `json:"channels"`
		Duration     string            `json:"duration"`
		Tags         map[string]string `json:"tags"`
		SideDataList []ffprobeSideData `json:"side_data_list"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
}

func parseFrac(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "0/0" {
		return 0
	}
	if i := strings.IndexByte(s, '/'); i >= 0 {
		num, err1 := strconv.ParseFloat(s[:i], 64)
		den, err2 := strconv.ParseFloat(s[i+1:], 64)
		if err1 == nil && err2 == nil && den > 0 {
			return num / den
		}
		return 0
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func (m *Module) runFFprobe(ctx context.Context, input string) (AssetProbeUpdate, error) {
	if m.ffprobePath == "" {
		return AssetProbeUpdate{}, errors.New("ffprobe 不可用")
	}
	pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, m.ffprobePath,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		input,
	)
	out, err := cmd.Output()
	if err != nil {
		return AssetProbeUpdate{}, fmt.Errorf("ffprobe 失败: %w", err)
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return AssetProbeUpdate{}, err
	}
	var upd AssetProbeUpdate
	extra := map[string]any{}
	if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && d > 0 {
		upd.DurationMs = int64(math.Round(d * 1000))
	}
	if br, err := strconv.ParseInt(parsed.Format.BitRate, 10, 64); err == nil && br > 0 {
		upd.Bitrate = br
	}
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if upd.Width == 0 && st.Width > 0 {
				w, h := st.Width, st.Height
				if rot := parseFFprobeRotation(st.Tags, st.SideDataList); rot != 0 {
					extra["rotation"] = rot
					if rot == 90 || rot == 270 {
						w, h = h, w
					}
				}
				upd.Width = w
				upd.Height = h
				upd.VideoCodec = st.CodecName
				fps := parseFrac(st.AvgFrameRate)
				if fps <= 0 || fps > 240 {
					fps = parseFrac(st.RFrameRate)
				}
				if fps > 0 && fps <= 240 {
					upd.FPS = math.Round(fps*100) / 100
				}
				if upd.DurationMs == 0 {
					if d, err := strconv.ParseFloat(st.Duration, 64); err == nil && d > 0 {
						upd.DurationMs = int64(math.Round(d * 1000))
					}
				}
			}
		case "audio":
			if upd.AudioCodec == "" {
				upd.AudioCodec = st.CodecName
				if st.SampleRate != "" {
					extra["sample_rate"] = st.SampleRate
				}
				if st.Channels > 0 {
					extra["channels"] = st.Channels
				}
				if upd.DurationMs == 0 {
					if d, err := strconv.ParseFloat(st.Duration, 64); err == nil && d > 0 {
						upd.DurationMs = int64(math.Round(d * 1000))
					}
				}
			}
		}
	}
	if upd.Width > 0 && upd.Height > 0 {
		upd.AspectRatio = ClassifyAspectRatio(upd.Width, upd.Height)
	}
	if len(extra) > 0 {
		upd.MetaMerge = extra
	}
	upd.MetaStatus = AssetMetaReady
	return upd, nil
}

func encodeResizedJPEG(img image.Image, maxEdge int, quality int) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("invalid image bounds")
	}
	tw, th := w, h
	if maxEdge > 0 && (w > maxEdge || h > maxEdge) {
		if w >= h {
			tw = maxEdge
			th = maxInt(1, int(math.Round(float64(h)*float64(maxEdge)/float64(w))))
		} else {
			th = maxEdge
			tw = maxInt(1, int(math.Round(float64(w)*float64(maxEdge)/float64(h))))
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	// Fill white background so transparent TIFF/PNG areas don't turn black in JPEG output.
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	if tw == w && th == h {
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Over)
	} else {
		xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// extractImageInfo decodes standard raster images (JPEG/PNG/GIF/TIFF/WebP/BMP) to compute
// dimensions, dominant color, and a resized JPEG thumbnail.
func extractImageInfo(data []byte) (w, h int, domColor string, thumbJPEG []byte, ok bool) {
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxDecodeImagePixels {
		return 0, 0, "", nil, false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, 0, "", nil, false
	}
	if orient := readJPEGExifOrientation(data); orient > 1 {
		img = applyExifOrientation(img, orient)
	}
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0, 0, "", nil, false
	}
	// Sample grid for dominant/average vibrant color.
	var rSum, gSum, bSum, count int64
	stepX := maxInt(1, w/24)
	stepY := maxInt(1, h/24)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, a := img.At(x, y).RGBA()
			if a < 0x4000 {
				continue
			}
			rSum += int64(r >> 8)
			gSum += int64(g >> 8)
			bSum += int64(bl >> 8)
			count++
		}
	}
	if count > 0 {
		domColor = fmt.Sprintf("#%02x%02x%02x", rSum/count, gSum/count, bSum/count)
	}
	if tj, err := encodeResizedJPEG(img, 480, 82); err == nil {
		thumbJPEG = tj
	}
	return w, h, domColor, thumbJPEG, true
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (m *Module) generateVideoPreview(ctx context.Context, assetID, input string, durationMs int64) (thumbRel, spriteRel, spriteMeta, domColor string, totalBytes int64, err error) {
	if m.ffmpegPath == "" {
		return "", "", "", "", 0, errors.New("ffmpeg 不可用")
	}
	thumbDir := filepath.Join(m.cacheRoot(), "thumbs")
	spriteDir := filepath.Join(m.cacheRoot(), "sprites")
	_ = os.MkdirAll(thumbDir, 0o700)
	_ = os.MkdirAll(spriteDir, 0o700)

	thumbRel = filepath.Join("thumbs", assetID+".jpg")
	thumbAbs := filepath.Join(m.cacheRoot(), thumbRel)

	seekSec := 1.0
	if durationMs > 0 {
		dSec := float64(durationMs) / 1000.0
		seekSec = math.Min(math.Max(dSec*0.15, 0.2), math.Max(0.2, dSec-0.5))
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// 1. Poster thumbnail (480px wide)
	cmd := exec.CommandContext(pctx, m.ffmpegPath,
		"-y", "-hide_banner", "-loglevel", "error",
		"-ss", fmt.Sprintf("%.2f", seekSec),
		"-i", input,
		"-frames:v", "1",
		"-vf", "scale=480:-2",
		"-q:v", "4",
		thumbAbs,
	)
	if err := cmd.Run(); err != nil {
		// Retry at t=0 for very short videos
		cmd2 := exec.CommandContext(pctx, m.ffmpegPath,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", input, "-frames:v", "1", "-vf", "scale=480:-2", "-q:v", "4", thumbAbs)
		if err2 := cmd2.Run(); err2 != nil {
			return "", "", "", "", 0, fmt.Errorf("生成视频封面失败: %w", err2)
		}
	}
	if data, rErr := os.ReadFile(thumbAbs); rErr == nil {
		totalBytes += int64(len(data))
		_, _, domColor, _, _ = extractImageInfo(data)
	}

	// 2. Hover sprite sheet (4x3 = 12 frames) for videos >= 1.5s: seek directly to 12 timestamps
	// instead of decoding the entire video stream.
	if durationMs >= 1500 {
		spriteRel = filepath.Join("sprites", assetID+".jpg")
		spriteAbs := filepath.Join(m.cacheRoot(), spriteRel)
		if sm, sBytes, sErr := m.generateSeekSpriteSheet(ctx, input, durationMs, spriteAbs); sErr == nil && sBytes > 0 {
			totalBytes += sBytes
			spriteMeta = sm
		} else {
			spriteRel = ""
		}
	}
	return thumbRel, spriteRel, spriteMeta, domColor, totalBytes, nil
}

// generateSeekSpriteSheet extracts up to 12 frames by input-seeking (-ss before -i) at evenly spaced
// timestamps and stitches them into a 4x3 JPEG sprite sheet in Go, avoiding full-video decoding.
func (m *Module) generateSeekSpriteSheet(ctx context.Context, input string, durationMs int64, dstAbs string) (spriteMeta string, byteSize int64, err error) {
	const cols, rows = 4, 3
	const count = cols * rows
	dSec := float64(durationMs) / 1000.0
	if dSec <= 0 {
		return "", 0, errors.New("invalid video duration")
	}

	sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	frames := make([]image.Image, 0, count)
	var tileW, tileH int
	for i := 0; i < count; i++ {
		if sctx.Err() != nil {
			return "", 0, sctx.Err()
		}
		// Spread sample points across [5%, 95%] of the video to avoid black head/tail frames.
		frac := 0.05 + (0.90 * float64(i) / float64(count-1))
		ts := dSec * frac
		if ts >= dSec {
			ts = math.Max(0, dSec-0.1)
		}
		fctx, fcancel := context.WithTimeout(sctx, 8*time.Second)
		cmd := exec.CommandContext(fctx, m.ffmpegPath,
			"-hide_banner", "-loglevel", "error",
			"-ss", fmt.Sprintf("%.3f", ts),
			"-i", input,
			"-frames:v", "1",
			"-vf", "scale='min(320,iw)':'min(320,ih)':force_original_aspect_ratio=decrease",
			"-f", "image2pipe",
			"-vcodec", "mjpeg",
			"-q:v", "6",
			"pipe:1",
		)
		out, runErr := cmd.Output()
		fcancel()
		if runErr != nil || len(out) == 0 {
			continue
		}
		img, _, decErr := image.Decode(bytes.NewReader(out))
		if decErr != nil {
			continue
		}
		if tileW == 0 {
			b := img.Bounds()
			tileW, tileH = b.Dx(), b.Dy()
		}
		frames = append(frames, img)
	}
	if len(frames) == 0 || tileW <= 0 || tileH <= 0 {
		return "", 0, errors.New("无法抽帧生成雪碧图")
	}
	// Pad to 12 tiles if a few edge seeks failed so frontend 4x3 indexing always lands on a valid frame.
	for len(frames) < count {
		frames = append(frames, frames[len(frames)-1])
	}

	sheet := image.NewRGBA(image.Rect(0, 0, tileW*cols, tileH*rows))
	for i := 0; i < count; i++ {
		c := i % cols
		r := i / cols
		dstRect := image.Rect(c*tileW, r*tileH, (c+1)*tileW, (r+1)*tileH)
		src := frames[i]
		sb := src.Bounds()
		if sb.Dx() == tileW && sb.Dy() == tileH {
			draw.Draw(sheet, dstRect, src, sb.Min, draw.Src)
		} else {
			xdraw.BiLinear.Scale(sheet, dstRect, src, sb, xdraw.Src, nil)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, sheet, &jpeg.Options{Quality: 78}); err != nil {
		return "", 0, err
	}
	if err := writeFileAtomic(dstAbs, buf.Bytes()); err != nil {
		return "", 0, err
	}
	metaRaw, _ := json.Marshal(map[string]int{
		"cols": cols, "rows": rows, "count": count,
		"tile_w": tileW, "tile_h": tileH,
	})
	return string(metaRaw), int64(buf.Len()), nil
}

func (m *Module) generateAudioWaveform(ctx context.Context, input string) (string, error) {
	if m.ffmpegPath == "" {
		return "[]", errors.New("ffmpeg 不可用")
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Downsample to mono 4000 Hz signed 16-bit PCM (capped at 1h / 64 MiB) to compute 120 RMS buckets fast.
	cmd := exec.CommandContext(pctx, m.ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-i", input,
		"-t", "3600",
		"-ac", "1",
		"-ar", "4000",
		"-f", "s16le",
		"pipe:1",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "[]", err
	}
	if err := cmd.Start(); err != nil {
		return "[]", fmt.Errorf("提取音频波形失败: %w", err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxWaveformPCMBytes))
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if (readErr != nil && len(out) < 4) || (waitErr != nil && len(out) < 4) || len(out) < 4 {
		if waitErr != nil {
			return "[]", fmt.Errorf("提取音频波形失败: %w", waitErr)
		}
		return "[]", fmt.Errorf("提取音频波形失败: %v", readErr)
	}
	samples := len(out) / 2
	buckets := 120
	if samples < buckets {
		buckets = samples
	}
	step := float64(samples) / float64(buckets)
	peaks := make([]float64, buckets)
	var maxPeak float64
	for i := 0; i < buckets; i++ {
		start := int(float64(i) * step)
		end := int(float64(i+1) * step)
		if end > samples {
			end = samples
		}
		if end <= start {
			end = start + 1
		}
		var sumSq float64
		for j := start; j < end; j++ {
			v := int16(binary.LittleEndian.Uint16(out[j*2 : j*2+2]))
			f := float64(v) / 32768.0
			sumSq += f * f
		}
		rms := math.Sqrt(sumSq / float64(end-start))
		peaks[i] = rms
		if rms > maxPeak {
			maxPeak = rms
		}
	}
	if maxPeak > 0 {
		for i := range peaks {
			peaks[i] = math.Round((peaks[i]/maxPeak)*1000) / 1000
		}
	}
	raw, _ := json.Marshal(peaks)
	return string(raw), nil
}

func writeFileAtomic(dstPath string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", dstPath, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dstPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// transcodeLocalImageToJPEG converts a local raster image (including exotic TIFF/CMYK/16-bit/multi-page/HEIC)
// into a browser-compatible JPEG file at dstPath with maxEdge constraint.
func (m *Module) transcodeLocalImageToJPEG(ctx context.Context, localPath, dstPath string, maxEdge, quality int) (origW, origH int, err error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return 0, 0, err
	}
	// 1. Fast pure-Go path (supports JPEG, PNG, GIF, TIFF, WebP, BMP with zero subprocess overhead).
	if st, sErr := os.Stat(localPath); sErr == nil && st.Size() > 0 && st.Size() <= 80<<20 {
		safePixels := false
		if cf, cErr := os.Open(localPath); cErr == nil {
			if cfg, _, cfgErr := image.DecodeConfig(cf); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= maxDecodeImagePixels {
				safePixels = true
			}
			_ = cf.Close()
		}
		if safePixels {
			orient := 1
			if hf, hErr := os.Open(localPath); hErr == nil {
				hdr := make([]byte, 128<<10)
				n, _ := io.ReadFull(hf, hdr)
				_ = hf.Close()
				orient = readJPEGExifOrientation(hdr[:n])
			}
			if f, oErr := os.Open(localPath); oErr == nil {
				img, _, dErr := image.Decode(f)
				_ = f.Close()
				if dErr == nil {
					if orient > 1 {
						img = applyExifOrientation(img, orient)
					}
					b := img.Bounds()
					if out, eErr := encodeResizedJPEG(img, maxEdge, quality); eErr == nil && len(out) > 0 {
						if wErr := writeFileAtomic(dstPath, out); wErr == nil {
							return b.Dx(), b.Dy(), nil
						}
					}
				}
			}
		}
	}

	tmpOut := fmt.Sprintf("%s.tmp.%d.jpg", dstPath, time.Now().UnixNano())
	defer os.Remove(tmpOut)

	// 2. ImageMagick fallback (handles 16/32-bit TIFF, CMYK, multi-page [0], BigTIFF, JPEG-in-TIFF, HEIC).
	if m.magickPath != "" {
		pctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		args := []string{
			localPath + "[0]",
			"-auto-orient",
			"-colorspace", "sRGB",
			"-background", "white",
			"-alpha", "remove",
			"-alpha", "off",
		}
		if maxEdge > 0 {
			args = append(args, "-resize", fmt.Sprintf("%dx%d>", maxEdge, maxEdge))
		}
		args = append(args, "-quality", strconv.Itoa(quality), "-strip", "jpeg:"+tmpOut)
		if exec.CommandContext(pctx, m.magickPath, args...).Run() == nil {
			if st, sErr := os.Stat(tmpOut); sErr == nil && st.Size() > 0 {
				if rErr := os.Rename(tmpOut, dstPath); rErr == nil {
					probe, _ := m.runFFprobe(ctx, localPath)
					return probe.Width, probe.Height, nil
				}
			}
		}
	}

	// 3. FFmpeg fallback (with explicit yuvj420p conversion so 16-bit/RGBA/gray16 TIFFs encode cleanly).
	if m.ffmpegPath != "" {
		pctx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		vf := fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease,format=yuvj420p", maxEdge, maxEdge)
		qFF := "4"
		if quality >= 88 {
			qFF = "2"
		}
		cmd := exec.CommandContext(pctx, m.ffmpegPath,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", localPath,
			"-frames:v", "1",
			"-vf", vf,
			"-q:v", qFF,
			tmpOut,
		)
		if cmd.Run() == nil {
			if st, sErr := os.Stat(tmpOut); sErr == nil && st.Size() > 0 {
				if rErr := os.Rename(tmpOut, dstPath); rErr == nil {
					probe, _ := m.runFFprobe(ctx, localPath)
					return probe.Width, probe.Height, nil
				}
			}
		}
	}

	// 4. macOS sips fallback.
	if m.sipsPath != "" {
		pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		args := []string{"-s", "format", "jpeg", "-s", "formatOptions", strconv.Itoa(quality)}
		if maxEdge > 0 {
			args = append(args, "-Z", strconv.Itoa(maxEdge))
		}
		args = append(args, localPath, "--out", tmpOut)
		if exec.CommandContext(pctx, m.sipsPath, args...).Run() == nil {
			if st, sErr := os.Stat(tmpOut); sErr == nil && st.Size() > 0 {
				if rErr := os.Rename(tmpOut, dstPath); rErr == nil {
					return 0, 0, nil
				}
			}
		}
	}

	return 0, 0, errors.New("无法转码该图片格式")
}

func (m *Module) downloadToTempImage(ctx context.Context, rawURL, filename string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	cli := &http.Client{Timeout: 60 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}
	ext := strings.ToLower(path.Ext(filename))
	if ext == "" || len(ext) > 8 {
		ext = ".img"
	}
	tmp, err := os.CreateTemp("", "dashbord-img-*"+ext)
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, limit+1))
	_ = tmp.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if n > limit {
		_ = os.Remove(tmpPath)
		return "", errors.New("图片体积超过预览转码上限")
	}
	return tmpPath, nil
}

func (m *Module) generateImageThumbFromFile(ctx context.Context, assetID, input, filename string) (w, h int, domColor, thumbRel string, sz int64, err error) {
	thumbDir := filepath.Join(m.cacheRoot(), "thumbs")
	_ = os.MkdirAll(thumbDir, 0o700)
	thumbRel = filepath.Join("thumbs", assetID+".jpg")
	thumbAbs := filepath.Join(m.cacheRoot(), thumbRel)

	isHTTP := strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://")
	if !isHTTP {
		iw, ih, tErr := m.transcodeLocalImageToJPEG(ctx, input, thumbAbs, 480, 82)
		if tErr == nil {
			if data, rErr := os.ReadFile(thumbAbs); rErr == nil {
				tw, th, dc, _, _ := extractImageInfo(data)
				if iw == 0 {
					iw, ih = tw, th
				}
				return iw, ih, dc, thumbRel, int64(len(data)), nil
			}
		}
		return 0, 0, "", "", 0, errors.New("无法生成图片缩略图")
	}

	// HTTP(S) input: try ffmpeg directly first, or spool to temp file for pure-Go/ImageMagick (critical for TIFF/HEIC).
	if tmpPath, dErr := m.downloadToTempImage(ctx, input, filename, 150<<20); dErr == nil {
		defer os.Remove(tmpPath)
		iw, ih, tErr := m.transcodeLocalImageToJPEG(ctx, tmpPath, thumbAbs, 480, 82)
		if tErr == nil {
			if data, rErr := os.ReadFile(thumbAbs); rErr == nil {
				tw, th, dc, _, _ := extractImageInfo(data)
				if iw == 0 {
					iw, ih = tw, th
				}
				return iw, ih, dc, thumbRel, int64(len(data)), nil
			}
		}
	}
	if m.ffmpegPath != "" {
		pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(pctx, m.ffmpegPath,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", input,
			"-frames:v", "1",
			"-vf", "scale='min(480,iw)':'min(480,ih)':force_original_aspect_ratio=decrease,format=yuvj420p",
			"-q:v", "4",
			thumbAbs,
		)
		if runErr := cmd.Run(); runErr == nil {
			if data, rErr := os.ReadFile(thumbAbs); rErr == nil {
				_, _, dc, _, _ := extractImageInfo(data)
				probe, _ := m.runFFprobe(ctx, input)
				return probe.Width, probe.Height, dc, thumbRel, int64(len(data)), nil
			}
		}
	}
	return 0, 0, "", "", 0, errors.New("无法生成图片缩略图")
}

// previewCachePath returns a fingerprint-keyed disk cache path for high-res web preview JPEGs.
func (m *Module) previewCachePath(a Asset) string {
	return filepath.Join(m.cacheRoot(), "previews", a.ID+"-"+mediaCacheVersionTag(a)+".jpg")
}

func (m *Module) removePreviewCacheFiles(assetID string) {
	matches, _ := filepath.Glob(filepath.Join(m.cacheRoot(), "previews", assetID+"-*.jpg"))
	for _, p := range matches {
		_ = os.Remove(p)
	}
}

// getOrBuildImagePreview returns a cached high-resolution JPEG (max 2400px) for browser-incompatible
// image formats such as TIFF/HEIC/HEIF. Concurrent requests for the same asset are deduplicated and bounded.
func (m *Module) getOrBuildImagePreview(ctx context.Context, a Asset, src AssetSource) ([]byte, error) {
	cachePath := m.previewCachePath(a)
	if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
		return data, nil
	}
	key := a.ID + ":" + mediaCacheFingerprint(a)
	return m.previewFlight.Do(ctx, key, func() ([]byte, error) {
		if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
			return data, nil
		}
		workCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		release, err := m.acquireMediaSlot(workCtx)
		if err != nil {
			return nil, err
		}
		defer release()
		return m.buildImagePreviewLocked(workCtx, a, src, cachePath)
	})
}

func (m *Module) buildImagePreviewLocked(ctx context.Context, a Asset, src AssetSource, cachePath string) ([]byte, error) {
	// Clean any stale preview files for this asset before writing the current fingerprint.
	m.removePreviewCacheFiles(a.ID)

	var localPath string
	var cleanup func()
	switch src.Kind {
	case AssetSourceLocal:
		if !m.localAllowed() {
			return nil, errors.New("local volume unavailable")
		}
		abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
		if err != nil {
			return nil, err
		}
		localPath = abs
	case AssetSourceS3:
		cli, err := s3ClientFromSource(src)
		if err != nil {
			return nil, err
		}
		u, err := cli.PresignGet(a.ObjectKey, 15*time.Minute, "")
		if err != nil {
			return nil, err
		}
		tmp, err := m.downloadToTempImage(ctx, u, a.Filename, 200<<20)
		if err != nil {
			return nil, err
		}
		localPath = tmp
		cleanup = func() { _ = os.Remove(tmp) }
	default:
		return nil, errors.New("unsupported source kind")
	}
	if cleanup != nil {
		defer cleanup()
	}

	iw, ih, err := m.transcodeLocalImageToJPEG(ctx, localPath, cachePath, 2400, 90)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, err
	}
	m.evictPreviewCacheIfNeeded()

	// Opportunistically backfill dimensions / dominant color / 480px thumb if missing.
	if a.Width == 0 || !a.HasThumb {
		_, _, dc, thumbJPEG, ok := extractImageInfo(data)
		var upd AssetProbeUpdate
		if a.Width == 0 && iw > 0 && ih > 0 {
			upd.Width, upd.Height = iw, ih
			upd.AspectRatio = ClassifyAspectRatio(iw, ih)
			upd.MetaStatus = AssetMetaReady
		}
		if a.DominantColor == "" && dc != "" {
			upd.DominantColor = dc
		}
		if upd.Width > 0 || upd.DominantColor != "" {
			_, _ = m.st.UpdateAssetProbe(a.ID, upd)
		}
		if ok && len(thumbJPEG) > 0 && !a.HasThumb {
			thumbRel := filepath.Join("thumbs", a.ID+".jpg")
			if writeFileAtomic(filepath.Join(m.cacheRoot(), thumbRel), thumbJPEG) == nil {
				_ = m.st.UpsertAssetMediaCache(AssetMediaCache{
					AssetID:     a.ID,
					Fingerprint: mediaCacheFingerprint(a),
					ThumbRel:    thumbRel,
					ByteSize:    int64(len(thumbJPEG)),
				})
				m.evictCacheIfNeeded()
			}
		}
	}
	return data, nil
}

// probeAndCacheAsset extracts metadata + preview artifacts for one asset (local path or S3 presigned URL).
// Concurrent probes for the same asset are deduplicated and globally concurrency-limited.
func (m *Module) probeAndCacheAsset(ctx context.Context, a Asset, localFileOverride string) (Asset, error) {
	key := a.ID + ":" + mediaCacheFingerprint(a) + ":" + localFileOverride
	return m.probeFlight.Do(ctx, key, func() (Asset, error) {
		workCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		release, err := m.acquireMediaSlot(workCtx)
		if err != nil {
			return a, err
		}
		defer release()
		return m.probeAndCacheAssetLocked(workCtx, a, localFileOverride)
	})
}

func (m *Module) probeAndCacheAssetLocked(ctx context.Context, a Asset, localFileOverride string) (Asset, error) {
	src, err := m.st.GetAssetSource(a.SourceID, true)
	if err != nil {
		return a, err
	}
	input := localFileOverride
	if input == "" {
		switch src.Kind {
		case AssetSourceLocal:
			abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
			if err != nil {
				return a, err
			}
			input = abs
		case AssetSourceS3:
			cli, err := s3ClientFromSource(src)
			if err != nil {
				return a, err
			}
			u, err := cli.PresignGet(a.ObjectKey, 15*time.Minute, "")
			if err != nil {
				return a, err
			}
			input = u
		}
	}

	fp := mediaCacheFingerprint(a)

	var upd AssetProbeUpdate
	cacheEntry := AssetMediaCache{AssetID: a.ID, Fingerprint: fp}

	switch a.Kind {
	case AssetKindImage:
		if strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://") {
			// Fast path for small/medium images (<= 25 MB): decode directly via Go (JPEG/PNG/GIF/TIFF/WebP/BMP).
			extracted := false
			if data, err := fetchBounded(ctx, input, 25<<20); err == nil {
				if w, h, dc, tj, ok := extractImageInfo(data); ok {
					upd.Width, upd.Height, upd.DominantColor, upd.MetaStatus = w, h, dc, AssetMetaReady
					sum := sha256.Sum256(data)
					upd.SHA256 = hex.EncodeToString(sum[:])
					if len(tj) > 0 {
						rel := filepath.Join("thumbs", a.ID+".jpg")
						if writeFileAtomic(filepath.Join(m.cacheRoot(), rel), tj) == nil {
							cacheEntry.ThumbRel = rel
							cacheEntry.ByteSize = int64(len(tj))
						}
					}
					extracted = true
				}
			}
			// Fallback for large (>25 MB) or exotic TIFF/HEIC/AVIF images via ImageMagick / FFmpeg.
			if !extracted {
				if w, h, dc, rel, sz, ferr := m.generateImageThumbFromFile(ctx, a.ID, input, a.Filename); ferr == nil {
					upd.Width, upd.Height, upd.DominantColor, upd.MetaStatus = w, h, dc, AssetMetaReady
					cacheEntry.ThumbRel = rel
					cacheEntry.ByteSize = sz
				}
			}
		} else {
			if w, h, dc, rel, sz, ferr := m.generateImageThumbFromFile(ctx, a.ID, input, a.Filename); ferr == nil {
				upd.Width, upd.Height, upd.DominantColor, upd.MetaStatus = w, h, dc, AssetMetaReady
				cacheEntry.ThumbRel = rel
				cacheEntry.ByteSize = sz
			}
		}

	case AssetKindVideo:
		if probe, err := m.runFFprobe(ctx, input); err == nil {
			upd = probe
		}
		if tr, sr, sm, dc, sz, err := m.generateVideoPreview(ctx, a.ID, input, upd.DurationMs); err == nil {
			cacheEntry.ThumbRel = tr
			cacheEntry.SpriteRel = sr
			cacheEntry.SpriteMetaJSON = sm
			cacheEntry.ByteSize = sz
			if dc != "" {
				upd.DominantColor = dc
			}
			if upd.MetaStatus == "" {
				upd.MetaStatus = AssetMetaReady
			}
		}

	case AssetKindAudio:
		if probe, err := m.runFFprobe(ctx, input); err == nil {
			upd = probe
		}
		if wf, err := m.generateAudioWaveform(ctx, input); err == nil && wf != "[]" {
			cacheEntry.WaveformJSON = wf
			cacheEntry.ByteSize = int64(len(wf))
			if upd.MetaStatus == "" {
				upd.MetaStatus = AssetMetaReady
			}
		}
	default:
		upd.MetaStatus = AssetMetaReady
	}

	if upd.MetaStatus != "" || upd.Width > 0 || upd.DurationMs > 0 || upd.SHA256 != "" {
		if updated, err := m.st.UpdateAssetProbe(a.ID, upd); err == nil {
			a = updated
		}
	}
	// Refresh fingerprint after UpdateAssetProbe (e.g. if SHA-256 was just populated) so cache lookup hits cleanly.
	cacheEntry.Fingerprint = mediaCacheFingerprint(a)
	if cacheEntry.ThumbRel != "" || cacheEntry.SpriteRel != "" || (cacheEntry.WaveformJSON != "" && cacheEntry.WaveformJSON != "[]") {
		_ = m.st.UpsertAssetMediaCache(cacheEntry)
		if a.Kind == AssetKindImage && cacheEntry.ThumbRel != "" {
			if thumbBytes, rErr := os.ReadFile(filepath.Join(m.cacheRoot(), cacheEntry.ThumbRel)); rErr == nil {
				if dh, ok := computeDHash64FromBytes(thumbBytes); ok {
					_ = m.st.UpsertAssetImageHash(a.ID, cacheEntry.Fingerprint, dh)
				}
			}
		}
		m.evictCacheIfNeeded()
	}
	return a, nil
}

func (m *Module) evictCacheIfNeeded() {
	files, err := m.st.EvictAssetMediaCacheLRU(defaultMediaCacheMaxBytes)
	if err == nil {
		for _, rel := range files {
			_ = os.Remove(filepath.Join(m.cacheRoot(), rel))
		}
	}
	m.evictPreviewCacheIfNeeded()
}

func (m *Module) evictPreviewCacheIfNeeded() {
	dir := filepath.Join(m.cacheRoot(), "previews")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}
	type item struct {
		path    string
		size    int64
		modTime time.Time
	}
	var list []item
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, item{path: filepath.Join(dir, e.Name()), size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
	}
	if total <= defaultPreviewCacheMaxBytes {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].modTime.Before(list[j].modTime) })
	for _, it := range list {
		if total <= defaultPreviewCacheMaxBytes {
			break
		}
		if os.Remove(it.path) == nil {
			total -= it.size
		}
	}
}

func fetchBounded(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	cli := &http.Client{Timeout: 25 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("文件超过缩略图提取体积上限")
	}
	return data, nil
}

func computeFileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
