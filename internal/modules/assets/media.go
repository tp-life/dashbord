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
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/store"
)

const defaultMediaCacheMaxBytes int64 = 2 << 30 // 2 GB

func (m *Module) cacheRoot() string {
	return filepath.Join(m.DataDir, "cache", "assets")
}

func detectFFTools() (ffmpegPath, ffprobePath string) {
	ffmpegPath, _ = exec.LookPath("ffmpeg")
	ffprobePath, _ = exec.LookPath("ffprobe")
	return ffmpegPath, ffprobePath
}

type ffprobeOutput struct {
	Streams []struct {
		CodecType    string `json:"codec_type"`
		CodecName    string `json:"codec_name"`
		Width        int    `json:"width"`
		Height       int    `json:"height"`
		AvgFrameRate string `json:"avg_frame_rate"`
		RFrameRate   string `json:"r_frame_rate"`
		SampleRate   string `json:"sample_rate"`
		Channels     int    `json:"channels"`
		Duration     string `json:"duration"`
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

func (m *Module) runFFprobe(ctx context.Context, input string) (store.AssetProbeUpdate, error) {
	if m.ffprobePath == "" {
		return store.AssetProbeUpdate{}, errors.New("ffprobe 不可用")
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
		return store.AssetProbeUpdate{}, fmt.Errorf("ffprobe 失败: %w", err)
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return store.AssetProbeUpdate{}, err
	}
	var upd store.AssetProbeUpdate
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
				upd.Width = st.Width
				upd.Height = st.Height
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
		upd.AspectRatio = store.ClassifyAspectRatio(upd.Width, upd.Height)
	}
	if len(extra) > 0 {
		upd.MetaMerge = extra
	}
	upd.MetaStatus = store.AssetMetaReady
	return upd, nil
}

// extractImageInfo decodes standard raster images to compute dimensions, dominant color, and a resized JPEG thumbnail.
func extractImageInfo(data []byte) (w, h int, domColor string, thumbJPEG []byte, ok bool) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, 0, "", nil, false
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
	// Downscale thumbnail to max 480px width using simple nearest/box sampling (zero extra deps).
	tw, th := w, h
	if tw > 480 {
		th = maxInt(1, h*480/w)
		tw = 480
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := b.Min.Y + y*h/th
		for x := 0; x < tw; x++ {
			sx := b.Min.X + x*w/tw
			dst.Set(x, y, img.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}); err == nil {
		thumbJPEG = buf.Bytes()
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

	// 2. Hover sprite sheet (4x3 = 12 frames, 320x180 tiles) for videos >= 1.5s
	if durationMs >= 1500 {
		spriteRel = filepath.Join("sprites", assetID+".jpg")
		spriteAbs := filepath.Join(m.cacheRoot(), spriteRel)
		fpsVal := 12.0 / (float64(durationMs) / 1000.0)
		if fpsVal <= 0 {
			fpsVal = 0.5
		}
		vf := fmt.Sprintf("fps=%.6f,scale=320:-2,tile=4x3", fpsVal)
		sctx, scancel := context.WithTimeout(ctx, 45*time.Second)
		defer scancel()
		scmd := exec.CommandContext(sctx, m.ffmpegPath,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", input,
			"-vf", vf,
			"-frames:v", "1",
			"-q:v", "6",
			spriteAbs,
		)
		if err := scmd.Run(); err == nil {
			if st, statErr := os.Stat(spriteAbs); statErr == nil && st.Size() > 0 {
				totalBytes += st.Size()
				metaRaw, _ := json.Marshal(map[string]int{"cols": 4, "rows": 3, "count": 12})
				spriteMeta = string(metaRaw)
			} else {
				spriteRel = ""
			}
		} else {
			spriteRel = ""
		}
	}
	return thumbRel, spriteRel, spriteMeta, domColor, totalBytes, nil
}

func (m *Module) generateAudioWaveform(ctx context.Context, input string) (string, error) {
	if m.ffmpegPath == "" {
		return "[]", errors.New("ffmpeg 不可用")
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Downsample to mono 4000 Hz signed 16-bit PCM to compute 120 RMS buckets fast.
	cmd := exec.CommandContext(pctx, m.ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-i", input,
		"-ac", "1",
		"-ar", "4000",
		"-f", "s16le",
		"pipe:1",
	)
	out, err := cmd.Output()
	if err != nil || len(out) < 4 {
		return "[]", fmt.Errorf("提取音频波形失败: %w", err)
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

func (m *Module) generateImageThumbFromFile(ctx context.Context, assetID, input string) (w, h int, domColor, thumbRel string, sz int64, err error) {
	thumbDir := filepath.Join(m.cacheRoot(), "thumbs")
	_ = os.MkdirAll(thumbDir, 0o700)
	thumbRel = filepath.Join("thumbs", assetID+".jpg")
	thumbAbs := filepath.Join(m.cacheRoot(), thumbRel)

	// Fast path for local files supported by Go stdlib image decoder.
	if !strings.HasPrefix(input, "http://") && !strings.HasPrefix(input, "https://") {
		if data, rErr := os.ReadFile(input); rErr == nil {
			if iw, ih, dc, tj, ok := extractImageInfo(data); ok && len(tj) > 0 {
				if wErr := os.WriteFile(thumbAbs, tj, 0o600); wErr == nil {
					return iw, ih, dc, thumbRel, int64(len(tj)), nil
				}
			}
		}
	}
	// Fallback to ffmpeg (supports WebP/AVIF/HEIC and HTTP presigned URLs).
	if m.ffmpegPath != "" {
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(pctx, m.ffmpegPath,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", input,
			"-frames:v", "1",
			"-vf", "scale='min(480,iw)':-2",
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

// probeAndCacheAsset extracts metadata + preview artifacts for one asset (local path or S3 presigned URL).
func (m *Module) probeAndCacheAsset(ctx context.Context, a store.Asset, localFileOverride string) (store.Asset, error) {
	src, err := m.st.GetAssetSource(a.SourceID, true)
	if err != nil {
		return a, err
	}
	input := localFileOverride
	if input == "" {
		switch src.Kind {
		case store.AssetSourceLocal:
			abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
			if err != nil {
				return a, err
			}
			input = abs
		case store.AssetSourceS3:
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

	fp := a.ETag
	if fp == "" {
		fp = fmt.Sprintf("%d", a.SizeBytes)
	}

	var upd store.AssetProbeUpdate
	cacheEntry := store.AssetMediaCache{AssetID: a.ID, Fingerprint: fp}

	switch a.Kind {
	case store.AssetKindImage:
		if strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://") {
			// Download small/medium image (<= 25 MB) via HTTP to extract dimensions + color + thumb cleanly.
			if data, err := fetchBounded(ctx, input, 25<<20); err == nil {
				if w, h, dc, tj, ok := extractImageInfo(data); ok {
					upd.Width, upd.Height, upd.DominantColor, upd.MetaStatus = w, h, dc, store.AssetMetaReady
					sum := sha256.Sum256(data)
					upd.SHA256 = hex.EncodeToString(sum[:])
					if len(tj) > 0 {
						thumbDir := filepath.Join(m.cacheRoot(), "thumbs")
						_ = os.MkdirAll(thumbDir, 0o700)
						rel := filepath.Join("thumbs", a.ID+".jpg")
						if os.WriteFile(filepath.Join(m.cacheRoot(), rel), tj, 0o600) == nil {
							cacheEntry.ThumbRel = rel
							cacheEntry.ByteSize = int64(len(tj))
						}
					}
				} else if w, h, dc, rel, sz, ferr := m.generateImageThumbFromFile(ctx, a.ID, input); ferr == nil {
					upd.Width, upd.Height, upd.DominantColor, upd.MetaStatus = w, h, dc, store.AssetMetaReady
					cacheEntry.ThumbRel = rel
					cacheEntry.ByteSize = sz
				}
			}
		} else {
			if w, h, dc, rel, sz, ferr := m.generateImageThumbFromFile(ctx, a.ID, input); ferr == nil {
				upd.Width, upd.Height, upd.DominantColor, upd.MetaStatus = w, h, dc, store.AssetMetaReady
				cacheEntry.ThumbRel = rel
				cacheEntry.ByteSize = sz
			}
		}

	case store.AssetKindVideo:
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
				upd.MetaStatus = store.AssetMetaReady
			}
		}

	case store.AssetKindAudio:
		if probe, err := m.runFFprobe(ctx, input); err == nil {
			upd = probe
		}
		if wf, err := m.generateAudioWaveform(ctx, input); err == nil && wf != "[]" {
			cacheEntry.WaveformJSON = wf
			cacheEntry.ByteSize = int64(len(wf))
			if upd.MetaStatus == "" {
				upd.MetaStatus = store.AssetMetaReady
			}
		}
	default:
		upd.MetaStatus = store.AssetMetaReady
	}

	if cacheEntry.ThumbRel != "" || cacheEntry.SpriteRel != "" || (cacheEntry.WaveformJSON != "" && cacheEntry.WaveformJSON != "[]") {
		_ = m.st.UpsertAssetMediaCache(cacheEntry)
		m.evictCacheIfNeeded()
	}
	if upd.MetaStatus != "" || upd.Width > 0 || upd.DurationMs > 0 || upd.SHA256 != "" {
		if updated, err := m.st.UpdateAssetProbe(a.ID, upd); err == nil {
			a = updated
		}
	}
	return a, nil
}

func (m *Module) evictCacheIfNeeded() {
	files, err := m.st.EvictAssetMediaCacheLRU(defaultMediaCacheMaxBytes)
	if err != nil {
		return
	}
	for _, rel := range files {
		_ = os.Remove(filepath.Join(m.cacheRoot(), rel))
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
