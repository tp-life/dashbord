package ai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/internal/httpx"
)

// Text-to-speech for 听书 through an OpenAI-compatible /audio/speech endpoint. The reader sends
// one or two sentences at a time and plays them back to back, prefetching ahead; clips are kept
// in a small in-memory LRU (a regenerable cache — never persisted or synced) so stepping back a
// sentence or re-listening costs nothing.

// MaxSpeechChars bounds one clip (most hosted endpoints accept up to 4096 characters).
const MaxSpeechChars = 1500

// ErrTTSNotConfigured means no text-to-speech endpoint has been set up.
var ErrTTSNotConfigured = errors.New("还没有配置朗读声音：在「面板设置 → AI 模型 → 朗读（听书）」里填写 OpenAI 兼容的 /audio/speech 接口")

// defaultTTSInstructions asks instruction-following voices (gpt-4o-mini-tts and alike) to read
// like a person rather than an announcer.
const defaultTTSInstructions = "像一位温和、有感染力的真人朗读者，在安静的房间里给朋友读书：语速自然从容，句读处有呼吸般的停顿，" +
	"根据内容自然起伏，对话部分带一点角色语气，疑问句自然上扬；不要播音腔，不要机械平直，也不要过度表演。"

// SpeechRequest is one clip to synthesize.
type SpeechRequest struct {
	Text string `json:"text"`
	// Voice overrides the configured voice (optional).
	Voice string `json:"voice,omitempty"`
}

// TTSConfigured reports whether Speak can be called.
func (s *Service) TTSConfigured() bool {
	cfg, err := s.st.GetAISettings()
	return err == nil && cfg.TTSConfigured()
}

// Speak returns MP3 audio of req.Text in the configured voice.
func (s *Service) Speak(ctx context.Context, req SpeechRequest) ([]byte, error) {
	cfg, err := s.st.GetAISettings()
	if err != nil {
		return nil, err
	}
	if !cfg.TTSConfigured() {
		return nil, ErrTTSNotConfigured
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, errors.New("没有可朗读的文字")
	}
	if utf8.RuneCountInString(text) > MaxSpeechChars {
		text = string([]rune(text)[:MaxSpeechChars])
	}
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = cfg.TTSVoice
	}
	instructions := cfg.TTSInstructions
	if instructions == "" && strings.Contains(strings.ToLower(cfg.TTSModel), "gpt-4o") {
		instructions = defaultTTSInstructions
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{cfg.TTSBaseURL, cfg.TTSModel, voice, instructions, text}, "\x00")))
	key := hex.EncodeToString(sum[:16])
	if b, ok := s.speechCache().get(key); ok {
		return b, nil
	}

	body := map[string]any{"model": cfg.TTSModel, "input": text, "voice": voice, "response_format": "mp3"}
	if instructions != "" {
		body["instructions"] = instructions
	}
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TTSBaseURL+"/audio/speech", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Content-Type", "application/json")
	if k := cfg.TTSKey(); k != "" {
		hr.Header.Set("Authorization", "Bearer "+k)
	}
	hc, err := s.httpClientFor(ctx, cfg.ViaProxy)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("连接朗读服务失败: %w", err)
	}
	defer resp.Body.Close()
	audio, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("读取朗读音频失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, errors.New("朗读 API Key 无效或没有权限")
		case http.StatusNotFound:
			return nil, errors.New("朗读模型不存在或接口地址不对（地址应以 /v1 之类的版本路径结尾）")
		case http.StatusTooManyRequests:
			return nil, errors.New("朗读服务限流了，请稍后再试")
		}
		return nil, fmt.Errorf("朗读服务返回错误（HTTP %d）: %s", resp.StatusCode, clip(string(audio), 300))
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "text/") {
		return nil, fmt.Errorf("朗读服务没有返回音频: %s", clip(string(audio), 300))
	}
	if len(audio) == 0 {
		return nil, errors.New("朗读服务返回了空音频")
	}
	s.speechCache().put(key, audio)
	return audio, nil
}

func (s *Service) speechCache() *lru {
	s.speechOnce.Do(func() { s.speech = newLRU(48 << 20) })
	return s.speech
}

func (s *Service) handleSpeech(w http.ResponseWriter, r *http.Request) {
	var in SpeechRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	audio, err := s.Speak(r.Context(), in)
	if err != nil {
		switch {
		case errors.Is(err, ErrTTSNotConfigured):
			httpx.WriteErr(w, http.StatusPreconditionFailed, err)
		case errors.Is(err, context.Canceled):
			return
		default:
			httpx.WriteErr(w, http.StatusBadGateway, err)
		}
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(audio)
}
