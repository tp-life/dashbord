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
	in.HasKey = false
	if err := s.saveEncryptedSetting(aiSettingsKey, in); err != nil {
		return cur, err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "ai", false)
	in.HasKey = in.APIKey != ""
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
	} else {
		in.APIKey = cur.APIKey
	}
	in.HasKey = false
	return s.saveEncryptedSetting(aiSettingsKey, in)
}
