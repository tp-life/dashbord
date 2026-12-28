package store

import (
	"sort"
	"strings"
)

const (
	appSettingBriefingLocal = "briefing_local"
	appSettingBriefingPrefs = "briefing_prefs"
)

// BriefingLocalSettings holds machine-local scheduled pre-generation settings (never synced).
type BriefingLocalSettings struct {
	AutoEnabled bool   `json:"auto_enabled"`
	Time        string `json:"time"` // "07:50"
}

// BriefingPrefs holds portable morning briefing content/voice preferences synced via `preferences`.
type BriefingPrefs struct {
	Sections []string `json:"sections"`
	Voice    string   `json:"voice,omitempty"`
}

func DefaultBriefingPrefs() BriefingPrefs {
	return BriefingPrefs{
		Sections: []string{"github", "hot", "market", "practice", "schedule", "warnings"},
	}
}

func NormalizeBriefingPrefs(p BriefingPrefs) BriefingPrefs {
	if len(p.Sections) == 0 {
		p.Sections = DefaultBriefingPrefs().Sections
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(p.Sections))
	for _, s := range p.Sections {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return BriefingPrefs{Sections: out, Voice: strings.TrimSpace(p.Voice)}
}

func (s *Store) GetBriefingLocalSettings() (BriefingLocalSettings, error) {
	out := BriefingLocalSettings{AutoEnabled: false, Time: "07:50"}
	ok, err := s.GetAppSettingJSON(appSettingBriefingLocal, &out)
	if err != nil || !ok {
		return BriefingLocalSettings{AutoEnabled: false, Time: "07:50"}, err
	}
	return out, nil
}

// SaveBriefingLocalSettings persists machine-local auto-generation settings without sync outbox.
func (s *Store) SaveBriefingLocalSettings(in BriefingLocalSettings) error {
	return s.SaveAppSettingJSON(appSettingBriefingLocal, in)
}

func (s *Store) GetBriefingPrefs() (BriefingPrefs, error) {
	var out BriefingPrefs
	ok, err := s.GetAppSettingJSON(appSettingBriefingPrefs, &out)
	if err != nil || !ok {
		return DefaultBriefingPrefs(), err
	}
	return NormalizeBriefingPrefs(out), nil
}

func (s *Store) SaveBriefingPrefs(in BriefingPrefs) error {
	norm := NormalizeBriefingPrefs(in)
	if err := s.SaveAppSettingJSON(appSettingBriefingPrefs, norm); err != nil {
		return err
	}
	s.RecordSyncChange("preferences", "pref", appSettingBriefingPrefs, false)
	return nil
}

func (s *Store) SyncSaveBriefingPrefs(in BriefingPrefs) error {
	norm := NormalizeBriefingPrefs(in)
	return s.SaveAppSettingJSON(appSettingBriefingPrefs, norm)
}
