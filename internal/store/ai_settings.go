package store

import wbai "github.com/tp-life/workbench/ai"

// AI settings are the kernel's ai.Settings (github.com/tp-life/workbench/ai), kept in the flagship's
// encrypted app_settings["ai"] row (byte-compatible with existing databases and synced R2 data).
type AISettings = wbai.Settings

const (
	AIProviderAnthropic   = wbai.ProviderAnthropic
	AIProviderOpenAI      = wbai.ProviderOpenAI
	DefaultGeminiTTSModel = wbai.DefaultGeminiTTSModel
	aiSettingsKey         = wbai.SettingsKey
)

var (
	DefaultAISettings = wbai.DefaultSettings
	GeminiNativeTTS   = wbai.GeminiNativeTTS
)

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

// SaveAISettings stores the settings (validated by the kernel's ai.PrepareSave); an empty APIKey
// keeps the saved key unless clearKey is set.
func (s *Store) SaveAISettings(in AISettings, clearKey bool) (AISettings, error) {
	cur, err := s.GetAISettings()
	if err != nil {
		return cur, err
	}
	in, err = wbai.PrepareSave(cur, in, clearKey)
	if err != nil {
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
	in = wbai.PrepareSync(cur, in, includeSecrets)
	return s.saveEncryptedSetting(aiSettingsKey, in)
}
