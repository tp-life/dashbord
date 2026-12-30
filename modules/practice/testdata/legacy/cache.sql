-- 学习 v1 在 c11ed5f7 的原始表结构，仅供全新隔离副本导入。禁止对用户数据库执行。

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
