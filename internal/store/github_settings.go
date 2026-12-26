package store

import "strings"

// GitHubSettings hold the personal access token used when `gh` is not logged in (one encrypted
// app_settings row). The token is never sent to the browser.
type GitHubSettings struct {
	Token string `json:"token,omitempty"`
	// PreferToken uses the saved token even when `gh` is logged in.
	PreferToken bool `json:"prefer_token"`
}

const githubSettingsKey = "github"

func (s *Store) GetGitHubSettings() (GitHubSettings, error) {
	var out GitHubSettings
	_, err := s.getEncryptedSetting(githubSettingsKey, &out)
	out.Token = strings.TrimSpace(out.Token)
	return out, err
}

// SaveGitHubSettings stores the settings; an empty token keeps the saved one unless clearToken is set.
func (s *Store) SaveGitHubSettings(in GitHubSettings, clearToken bool) error {
	cur, err := s.GetGitHubSettings()
	if err != nil {
		return err
	}
	in.Token = strings.TrimSpace(in.Token)
	if in.Token == "" && !clearToken {
		in.Token = cur.Token
	}
	if err := s.saveEncryptedSetting(githubSettingsKey, in); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPreferences, "pref", "github", false)
	return nil
}

// SyncSaveGitHubSettings persists GitHub token settings from sync/restore without emitting to outbox.
// When includeSecrets is false, any existing local token is preserved untouched.
func (s *Store) SyncSaveGitHubSettings(in GitHubSettings, includeSecrets bool) error {
	cur, _ := s.GetGitHubSettings()
	if includeSecrets {
		in.Token = strings.TrimSpace(in.Token)
	} else {
		in.Token = cur.Token
	}
	return s.saveEncryptedSetting(githubSettingsKey, in)
}
