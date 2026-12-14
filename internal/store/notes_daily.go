package store

import (
	"strings"
	"time"
)

// Daily notes (docs/plans/clipper.md §2.2): the folder page and each day's note have deterministic
// IDs, so two devices appending flash notes offline on the same day write to one note after sync.

// DefaultDailyFolderTitle names the daily notes parent page when the settings leave it empty.
const DefaultDailyFolderTitle = "每日笔记"

// DefaultClipTemplate renders one flash note; empty variables collapse.
const DefaultClipTemplate = "### {{time}} · [{{title}}]({{url}})\n{{quote}}\n{{note}}"

// DailyNotesRootID is the ID of the daily notes parent page.
func DailyNotesRootID() string { return SyncDeterministicUUID5("notes", "daily-root") }

// DailyNoteID is the ID of the note for date (YYYY-MM-DD).
func DailyNoteID(date string) string { return SyncDeterministicUUID5("notes", "daily", date) }

// ValidDailyDate reports whether date is a real YYYY-MM-DD calendar date.
func ValidDailyDate(date string) bool {
	t, err := time.Parse("2006-01-02", date)
	return err == nil && t.Format("2006-01-02") == date
}

// DailyFolderTitleOr returns the configured folder title or the default.
func (ns NotesSettings) DailyFolderTitleOr() string {
	if t := strings.TrimSpace(ns.DailyFolderTitle); t != "" {
		return t
	}
	return DefaultDailyFolderTitle
}

// ClipTemplateOr returns the configured flash-note template or the default.
func (ns NotesSettings) ClipTemplateOr() string {
	if t := strings.TrimSpace(ns.ClipTemplate); t != "" {
		return t
	}
	return DefaultClipTemplate
}
