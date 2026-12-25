package store

import wbai "github.com/tp-life/workbench/ai"

// GetAISettings returns the saved AI settings (kernel ai.Settings in encrypted app_settings["ai"])
// merged over defaults.
func (s *Store) GetAISettings() (wbai.Settings, error) {
	out := wbai.DefaultSettings()
	if _, err := s.getEncryptedSetting(wbai.SettingsKey, &out); err != nil {
		return wbai.DefaultSettings(), err
	}
	out.HasKey = out.APIKey != ""
	out.HasASRKey = out.ASRAPIKey != ""
	out.HasTTSKey = out.TTSAPIKey != ""
	return out, nil
}

// SaveAISettings stores the settings (validated by the kernel's ai.PrepareSave); an empty APIKey
// keeps the saved key unless clearKey is set.
func (s *Store) SaveAISettings(in wbai.Settings, clearKey bool) (wbai.Settings, error) {
	cur, err := s.GetAISettings()
	if err != nil {
		return cur, err
	}
	in, err = wbai.PrepareSave(cur, in, clearKey)
	if err != nil {
		return cur, err
	}
	in.HasKey = false
	if err := s.saveEncryptedSetting(wbai.SettingsKey, in); err != nil {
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
func (s *Store) SyncSaveAISettings(in wbai.Settings, includeSecrets bool) error {
	cur, _ := s.GetAISettings()
	in = wbai.PrepareSync(cur, in, includeSecrets)
	return s.saveEncryptedSetting(wbai.SettingsKey, in)
}
