package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	modrss "github.com/tp-life/dashbord/modules/rss"
)

// AI companion conversations about an article ("rss:<article id>") or a shelf book ("book:<id>").
//
// NOT synced (AGENTS.md §1.1, option 3): they are large, the article IDs are local to this device, and
// two devices appending to one conversation cannot be merged sensibly. What is worth having
// everywhere is saved to a note, which syncs. They are part of dashbord.db backups.

const (
	maxChatTurns = 200
	maxChatBytes = 4 << 20
)

// ReadingChatTurn is one message.
type ReadingChatTurn struct {
	Role    string `json:"role"` // user | assistant
	Content string `json:"content"`
	// Quote is the passage the question was about.
	Quote string `json:"quote,omitempty"`
}

// RSSChatSubject and BookChatSubject name a conversation.
func RSSChatSubject(articleID string) string { return "rss:" + articleID }
func BookChatSubject(bookID string) string   { return "book:" + bookID }

// GetReadingChat returns a conversation (empty when there is none).
func (s *Store) GetReadingChat(subject string) ([]ReadingChatTurn, error) {
	out := []ReadingChatTurn{}
	var raw string
	err := s.db.QueryRow(`SELECT turns FROM reading_chats WHERE subject=?`, subject).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal([]byte(raw), &out)
}

// SaveReadingChat replaces a conversation, keeping its latest turns; an empty one is deleted.
func (s *Store) SaveReadingChat(subject string, turns []ReadingChatTurn) error {
	if len(turns) > maxChatTurns {
		turns = turns[len(turns)-maxChatTurns:]
	}
	for len(turns) > 0 && turns[0].Role != "user" {
		turns = turns[1:]
	}
	if len(turns) == 0 {
		return s.DeleteReadingChat(subject)
	}
	for _, t := range turns {
		if t.Role != "user" && t.Role != "assistant" {
			return modrss.RSSInputError{Msg: "对话格式错误"}
		}
	}
	raw, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	if len(raw) > maxChatBytes {
		return modrss.RSSInputError{Msg: "对话过长，无法保存"}
	}
	_, err = s.db.Exec(`INSERT INTO reading_chats (subject, turns, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(subject) DO UPDATE SET turns=excluded.turns, updated_at=excluded.updated_at`, subject, string(raw), time.Now().UTC())
	return err
}

// DeleteReadingChat clears a conversation.
func (s *Store) DeleteReadingChat(subject string) error {
	_, err := s.db.Exec(`DELETE FROM reading_chats WHERE subject=?`, subject)
	return err
}
