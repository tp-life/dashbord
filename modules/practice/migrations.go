package practice

import (
	"database/sql"
	"time"

	"github.com/tp-life/workbench/module"
)

// Migrations 无参数，按版本返回学习模块迁移声明，不在此执行 SQL。实际升级失败由内核事务回滚。
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS practice_problems (
	slug        TEXT PRIMARY KEY,
	frontend_id TEXT NOT NULL DEFAULT '',
	title       TEXT NOT NULL DEFAULT '',
	title_cn    TEXT NOT NULL DEFAULT '',
	difficulty  TEXT NOT NULL DEFAULT 'Medium',
	tags        TEXT NOT NULL DEFAULT '[]',
	paid_only   INTEGER NOT NULL DEFAULT 0,
	meta        TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS practice_attempts (
	id          TEXT PRIMARY KEY,
	slug        TEXT NOT NULL,
	mode        TEXT NOT NULL DEFAULT 'free',
	started_at  DATETIME NOT NULL,
	finished_at DATETIME NOT NULL,
	grade       TEXT NOT NULL,
	hints_used  INTEGER NOT NULL DEFAULT 0,
	used_answer INTEGER NOT NULL DEFAULT 0,
	passed      INTEGER NOT NULL DEFAULT 0,
	code        TEXT NOT NULL DEFAULT '',
	duration_s  INTEGER NOT NULL DEFAULT 0,
	notes       TEXT NOT NULL DEFAULT '',
	ai_review   TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_practice_attempts_slug ON practice_attempts(slug, finished_at);
CREATE TABLE IF NOT EXISTS practice_drafts (
	slug       TEXT PRIMARY KEY,
	code       TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_answers (
	slug        TEXT PRIMARY KEY,
	approach_md TEXT NOT NULL DEFAULT '',
	code        TEXT NOT NULL DEFAULT '',
	verified    INTEGER NOT NULL DEFAULT 0,
	verify_note TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_problem_flags (
	slug          TEXT PRIMARY KEY,
	suspended     INTEGER NOT NULL DEFAULT 0,
	mastered      INTEGER NOT NULL DEFAULT 0,
	unordered_cmp INTEGER NOT NULL DEFAULT 0,
	updated_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_lists (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'custom',
	slugs      TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_interviews (
	id          TEXT PRIMARY KEY,
	kind        TEXT NOT NULL,
	topic       TEXT NOT NULL,
	status      TEXT NOT NULL DEFAULT 'active',
	stage       TEXT NOT NULL DEFAULT '',
	started_at  DATETIME NOT NULL,
	finished_at DATETIME,
	report      TEXT NOT NULL DEFAULT '',
	scores_json TEXT NOT NULL DEFAULT '{}',
	weak_tags   TEXT NOT NULL DEFAULT '[]',
	updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_interview_messages (
	id           TEXT PRIMARY KEY,
	interview_id TEXT NOT NULL,
	role         TEXT NOT NULL,
	content      TEXT NOT NULL,
	created_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_imsg_iid ON practice_interview_messages(interview_id, created_at);
CREATE TABLE IF NOT EXISTS practice_decks (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	suspended  INTEGER NOT NULL DEFAULT 0,
	sort       INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_cards (
	id          TEXT PRIMARY KEY,
	deck_id     TEXT NOT NULL DEFAULT 'default',
	kind        TEXT NOT NULL DEFAULT 'qa',
	front       TEXT NOT NULL,
	back        TEXT NOT NULL,
	tags        TEXT NOT NULL DEFAULT '[]',
	source_kind TEXT NOT NULL DEFAULT 'manual',
	source_id   TEXT NOT NULL DEFAULT '',
	source_url  TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'active',
	field_ts    TEXT NOT NULL DEFAULT '{}',
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_cards_deck ON practice_cards(deck_id, status);
CREATE TABLE IF NOT EXISTS practice_card_reviews (
	id          TEXT PRIMARY KEY,
	card_id     TEXT NOT NULL,
	cloze       INTEGER NOT NULL DEFAULT 0,
	grade       TEXT NOT NULL,
	reviewed_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_crev_card ON practice_card_reviews(card_id, cloze, reviewed_at);
`,
			// Regenerable caches (cache.db in the flagship; see module.Migration.CacheUpSQL).
			CacheUpSQL: `
CREATE TABLE IF NOT EXISTS practice_content (
	slug          TEXT PRIMARY KEY,
	html          TEXT NOT NULL DEFAULT '',
	samples_json  TEXT NOT NULL DEFAULT '[]',
	meta_json     TEXT NOT NULL DEFAULT '',
	code_template TEXT NOT NULL DEFAULT '',
	fetched_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_solutions (
	slug       TEXT PRIMARY KEY,
	items_json TEXT NOT NULL DEFAULT '[]',
	fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_daily (
	date       TEXT PRIMARY KEY,
	slug       TEXT NOT NULL,
	paid_only  INTEGER NOT NULL DEFAULT 0,
	fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_runs (
	slug        TEXT PRIMARY KEY,
	result_json TEXT NOT NULL DEFAULT '{}',
	ran_at      INTEGER NOT NULL
);
`,
			UpFunc: func(tx *sql.Tx) error {
				_, err := tx.Exec(`INSERT OR IGNORE INTO practice_decks (id, name, suspended, sort, updated_at) VALUES ('default', '默认牌组', 0, 0, ?)`, time.Now().UTC().Unix())
				return err
			},
		},
		// 待登记意图和草稿密钥只属于当前设备，不能随业务快照恢复。偏好继续使用 settings/practice 的旧同步键。
		{Version: 2, UpSQL: `
CREATE TABLE practice_goals (id TEXT PRIMARY KEY, goal_id TEXT NOT NULL, seq INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX idx_practice_goals_order ON practice_goals(goal_id,seq,id);
CREATE TABLE practice_pending (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, entity_id TEXT NOT NULL,
 deleted INTEGER NOT NULL, UNIQUE(kind,entity_id)
);
CREATE TABLE practice_preferences (id INTEGER PRIMARY KEY CHECK(id=1), body TEXT NOT NULL);
CREATE TABLE practice_device_keys (owner TEXT PRIMARY KEY, wrapped TEXT NOT NULL);
`},
	}
}
