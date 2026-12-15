package store

import (
	"errors"
	"strings"
)

// AI providers.
const (
	AIProviderAnthropic = "anthropic" // Claude through the Anthropic API
	AIProviderOpenAI    = "openai"    // any OpenAI-compatible chat completions endpoint (DeepSeek, Qwen, …)
)

// AISettings configure the language model used by the reader and notes (one encrypted
// app_settings row). APIKey is never sent to the browser.
type AISettings struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key,omitempty"`
	// Effort is the Claude effort level (low | medium | high); ignored by OpenAI-compatible APIs.
	Effort string `json:"effort"`
	// ViaProxy routes AI requests through proxyd's mixed proxy when enabled.
	ViaProxy bool `json:"via_proxy"`
	// HasKey is set in responses instead of the key itself.
	HasKey bool `json:"has_key"`

	// Optional speech-to-text (docs/plans/clipper.md §3.4-4): an OpenAI-compatible
	// /audio/transcriptions endpoint (Whisper and alike). Empty ASRBaseURL = not configured;
	// an empty ASRAPIKey reuses APIKey. Only ever called when the user clicks 转写.
	ASRBaseURL string `json:"asr_base_url,omitempty"`
	ASRModel   string `json:"asr_model,omitempty"`
	ASRAPIKey  string `json:"asr_api_key,omitempty"`
	HasASRKey  bool   `json:"has_asr_key,omitempty"`
	// ClearASRKey is a request flag (never stored): drop the saved ASR key.
	ClearASRKey bool `json:"clear_asr_key,omitempty"`

	// Optional text-to-speech for 听书: an OpenAI-compatible /audio/speech endpoint (OpenAI
	// gpt-4o-mini-tts, SiliconFlow CosyVoice, a local Kokoro server, …). Empty TTSBaseURL = not
	// configured (the reader falls back to the browser's voices); an empty TTSAPIKey reuses
	// APIKey. TTSInstructions is the speaking-style prompt for models that take one.
	TTSBaseURL      string `json:"tts_base_url,omitempty"`
	TTSModel        string `json:"tts_model,omitempty"`
	TTSVoice        string `json:"tts_voice,omitempty"`
	TTSInstructions string `json:"tts_instructions,omitempty"`
	TTSAPIKey       string `json:"tts_api_key,omitempty"`
	HasTTSKey       bool   `json:"has_tts_key,omitempty"`
	// ClearTTSKey is a request flag (never stored): drop the saved TTS key.
	ClearTTSKey bool `json:"clear_tts_key,omitempty"`
}

// TTSConfigured reports whether text-to-speech can be called. Local servers often need no key.
func (c AISettings) TTSConfigured() bool {
	return c.TTSBaseURL != "" && c.TTSModel != "" && c.TTSVoice != ""
}

// TTSKey is the key used for text-to-speech.
func (c AISettings) TTSKey() string {
	if c.TTSAPIKey != "" {
		return c.TTSAPIKey
	}
	return c.APIKey
}

const maxTTSInstructions = 1000

// DefaultGeminiTTSModel is the speech model used when a Gemini endpoint is set without one.
const DefaultGeminiTTSModel = "gemini-3.8-flash-lite-tts"

// GeminiNativeTTS reports whether a TTS base URL is the Gemini API itself (native
// models/{model}:generateContent with an AUDIO response) rather than an OpenAI-compatible
// /audio/speech endpoint: the Google host, or a reverse proxy of it ending in /v1beta or
// /v1alpha. Gemini's own OpenAI-compatibility path (…/openai) has no speech route, so it is
// treated as native too.
func GeminiNativeTTS(base string) bool {
	b := strings.TrimRight(strings.ToLower(strings.TrimSpace(base)), "/")
	if b == "" {
		return false
	}
	return strings.Contains(b, "generativelanguage.googleapis.com") ||
		strings.HasSuffix(b, "/v1beta") || strings.HasSuffix(b, "/v1alpha")
}

func normalizeTTS(in *AISettings) error {
	in.TTSBaseURL = strings.TrimRight(strings.TrimSpace(in.TTSBaseURL), "/")
	in.TTSModel = strings.TrimSpace(in.TTSModel)
	in.TTSVoice = strings.TrimSpace(in.TTSVoice)
	in.TTSInstructions = strings.TrimSpace(in.TTSInstructions)
	if r := []rune(in.TTSInstructions); len(r) > maxTTSInstructions {
		in.TTSInstructions = string(r[:maxTTSInstructions])
	}
	if in.TTSBaseURL != "" && !strings.HasPrefix(in.TTSBaseURL, "https://") && !strings.HasPrefix(in.TTSBaseURL, "http://") {
		return errors.New("朗读接口地址必须以 http:// 或 https:// 开头")
	}
	gemini := GeminiNativeTTS(in.TTSBaseURL)
	if in.TTSBaseURL != "" && in.TTSModel == "" {
		in.TTSModel = "gpt-4o-mini-tts"
		if gemini {
			in.TTSModel = DefaultGeminiTTSModel
		}
	}
	if in.TTSBaseURL != "" && in.TTSVoice == "" {
		in.TTSVoice = "coral"
		if gemini {
			in.TTSVoice = "Kore"
		}
	}
	in.ClearTTSKey = false
	in.HasTTSKey = false
	return nil
}

// ASRConfigured reports whether speech-to-text can be called.
func (c AISettings) ASRConfigured() bool {
	return c.ASRBaseURL != "" && c.ASRModel != "" && (c.ASRAPIKey != "" || c.APIKey != "")
}

// ASRKey is the key used for speech-to-text.
func (c AISettings) ASRKey() string {
	if c.ASRAPIKey != "" {
		return c.ASRAPIKey
	}
	return c.APIKey
}

func normalizeASR(in *AISettings) error {
	in.ASRBaseURL = strings.TrimRight(strings.TrimSpace(in.ASRBaseURL), "/")
	in.ASRModel = strings.TrimSpace(in.ASRModel)
	if in.ASRBaseURL != "" && !strings.HasPrefix(in.ASRBaseURL, "https://") && !strings.HasPrefix(in.ASRBaseURL, "http://") {
		return errors.New("语音转写接口地址必须以 http:// 或 https:// 开头")
	}
	if in.ASRBaseURL != "" && in.ASRModel == "" {
		in.ASRModel = "whisper-1"
	}
	in.ClearASRKey = false
	in.HasASRKey = false
	return nil
}

const aiSettingsKey = "ai"

// DefaultAISettings is used until the user saves settings.
func DefaultAISettings() AISettings {
	return AISettings{Provider: AIProviderAnthropic, Model: "claude-opus-5-5", Effort: "medium"}
}

// GetAISettings returns the saved settings (with the key) merged over the defaults.
func (s *Store) GetAISettings() (AISettings, error) {
	out := DefaultAISettings()
	if _, err := s.getEncryptedSetting(aiSettingsKey, &out); err != nil {
		return DefaultAISettings(), err
	}
	out.HasKey = out.APIKey != ""
	out.HasASRKey = out.ASRAPIKey != ""
	out.HasTTSKey = out.TTSAPIKey != ""
	return out, nil
}

// SaveAISettings stores the settings; an empty APIKey keeps the saved key unless clearKey is set.
func (s *Store) SaveAISettings(in AISettings, clearKey bool) (AISettings, error) {
	cur, err := s.GetAISettings()
	if err != nil {
		return cur, err
	}
	in.Provider = strings.TrimSpace(in.Provider)
	if in.Provider != AIProviderAnthropic && in.Provider != AIProviderOpenAI {
		return cur, errors.New("未知的模型服务类型")
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.BaseURL != "" && !strings.HasPrefix(in.BaseURL, "https://") && !strings.HasPrefix(in.BaseURL, "http://") {
		return cur, errors.New("接口地址必须以 http:// 或 https:// 开头")
	}
	if in.Provider == AIProviderOpenAI && in.BaseURL == "" {
		return cur, errors.New("OpenAI 兼容接口需要填写接口地址，例如 https://api.deepseek.com/v1")
	}
	in.Model = strings.TrimSpace(in.Model)
	if in.Model == "" {
		return cur, errors.New("请填写模型名称")
	}
	switch in.Effort {
	case "low", "medium", "high":
	default:
		in.Effort = "medium"
	}
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.APIKey == "" && !clearKey {
		in.APIKey = cur.APIKey
	}
	in.ASRAPIKey = strings.TrimSpace(in.ASRAPIKey)
	if in.ASRAPIKey == "" && !in.ClearASRKey {
		in.ASRAPIKey = cur.ASRAPIKey
	}
	if err := normalizeASR(&in); err != nil {
		return cur, err
	}
	in.TTSAPIKey = strings.TrimSpace(in.TTSAPIKey)
	if in.TTSAPIKey == "" && !in.ClearTTSKey {
		in.TTSAPIKey = cur.TTSAPIKey
	}
	if err := normalizeTTS(&in); err != nil {
		return cur, err
	}
	in.HasKey = false
	if err := s.saveEncryptedSetting(aiSettingsKey, in); err != nil {
		return cur, err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "ai", false)
	in.HasKey = in.APIKey != ""
	in.HasASRKey = in.ASRAPIKey != ""
	in.HasTTSKey = in.TTSAPIKey != ""
	return in, nil
}

// SyncSaveAISettings persists AI settings from sync/restore without emitting to outbox.
// When includeSecrets is false, any existing local API key is preserved untouched.
func (s *Store) SyncSaveAISettings(in AISettings, includeSecrets bool) error {
	cur, _ := s.GetAISettings()
	if in.Provider != AIProviderAnthropic && in.Provider != AIProviderOpenAI {
		in.Provider = AIProviderAnthropic
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Model = strings.TrimSpace(in.Model)
	switch in.Effort {
	case "low", "medium", "high":
	default:
		in.Effort = "medium"
	}
	if includeSecrets {
		in.APIKey = strings.TrimSpace(in.APIKey)
		in.ASRAPIKey = strings.TrimSpace(in.ASRAPIKey)
		in.TTSAPIKey = strings.TrimSpace(in.TTSAPIKey)
	} else {
		in.APIKey = cur.APIKey
		in.ASRAPIKey = cur.ASRAPIKey
		in.TTSAPIKey = cur.TTSAPIKey
	}
	if normalizeASR(&in) != nil {
		in.ASRBaseURL, in.ASRModel = "", ""
	}
	if normalizeTTS(&in) != nil {
		in.TTSBaseURL, in.TTSModel, in.TTSVoice, in.TTSInstructions = "", "", "", ""
	}
	in.HasKey = false
	return s.saveEncryptedSetting(aiSettingsKey, in)
}
