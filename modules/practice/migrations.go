// 学习模块数据库版本由宿主按序执行，已发布的迁移保持不变。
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
		// 学习日、计划、会话和停点随学习模块同步。事件允许乱序到达，不使用会导致级联丢失的硬外键。
		{Version: 3, UpSQL: `
CREATE TABLE practice_study_events (id TEXT PRIMARY KEY, seq INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX idx_practice_study_order ON practice_study_events(seq,id);
`},
		// 评估事实和归因修订随原作答一起同步、回滚。旧记录留空，不能从旧版通过标志伪造验证。
		// 由内核在模块迁移事务内串行执行一次，既有字段和原评分排期保持不变。
		{Version: 4, UpSQL: `ALTER TABLE practice_attempts ADD COLUMN assessment TEXT NOT NULL DEFAULT '';`},
		// 全局策略按不可变操作号同步。索引用逻辑版本和稳定键解决离线并发，历史保护参数与新策略同一事务提交。
		// 迁移不改写旧评分，也不依据空表直接判新用户，首次读写还要检查旧设置及宿主同步状态。
		{Version: 5, UpSQL: `
CREATE TABLE practice_review_policies (id TEXT PRIMARY KEY, seq INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX idx_practice_review_order ON practice_review_policies(seq,id);
-- 远端协议探测是当前同步空间的设备运行状态，不能同步或从别的设备备份中恢复。
CREATE TABLE practice_review_peers (device TEXT PRIMARY KEY, hlc TEXT NOT NULL, compatible INTEGER NOT NULL);
`},
		// 证据与复核按操作号同步、备份。迁移由内核串行执行，题卡和目标为可失效的弱引用，删除它们不会删掉申诉历史。
		{Version: 6, UpSQL: `
CREATE TABLE practice_evidence (id TEXT PRIMARY KEY, concept TEXT NOT NULL, seq INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX idx_practice_evidence_order ON practice_evidence(concept,seq,id);
`},
		// 内核串行执行迁移。休假与恢复均按不可变操作同步和备份，不改变已有评分、题卡状态或算法参数。
		{Version: 7, UpSQL: `
CREATE TABLE practice_review_breaks (id TEXT PRIMARY KEY,seq INTEGER NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_break_order ON practice_review_breaks(seq,id);
`},
		// 由内核在模块迁移事务内串行建表。携带撤销随学习同步，旧端墓碑的本机防重缓存不外发。
		{Version: 8, UpSQL: `
CREATE TABLE practice_review_voids (id TEXT PRIMARY KEY,card_id TEXT NOT NULL,portable INTEGER NOT NULL);
CREATE INDEX idx_practice_void_card ON practice_review_voids(card_id);
`},
		// 内核在升级事务内串行建表。训练版本、保存的回答、辅助和错因按同一事件流同步备份，乱序到达禁止级联删除。
		{Version: 9, UpSQL: `
CREATE TABLE practice_drills(id TEXT PRIMARY KEY, seq INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX idx_practice_drill_order ON practice_drills(seq,id);
`},
		// 内核升级事务内串行建表。仅记录本机服务运行流水与未知回执，防重启盲重发。不同步、不从备份恢复，避免复活授权。
		// 不持久化请求、个人输入或未确认输出。用户确认后的目标及试题沿用各自的同步与备份通道。
		{Version: 10, UpSQL: `
CREATE TABLE practice_tutor_calls(
 id TEXT PRIMARY KEY,owner TEXT NOT NULL,purpose TEXT NOT NULL,provider TEXT NOT NULL,
 model TEXT NOT NULL,started INTEGER NOT NULL,state TEXT NOT NULL,
 duration INTEGER NOT NULL DEFAULT 0,input_tokens INTEGER NOT NULL DEFAULT 0,output_tokens INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_practice_tutor_calls_owner ON practice_tutor_calls(owner,started DESC,id DESC);
`},
		// 内核迁移事务中建立长期记忆与设备许可。正文按独立编号同步；许可仅代表本机授权，不参与备份或同步。
		// 使用索引属于本机调用流水，不保留正文或目标名称。删除记忆不会级联改写原始学习记录。
		{Version: 11, UpSQL: `
CREATE TABLE practice_memories(id TEXT PRIMARY KEY,body TEXT NOT NULL);
CREATE TABLE practice_memory_access(id INTEGER PRIMARY KEY CHECK(id=1),owner TEXT NOT NULL,revision TEXT NOT NULL,enabled INTEGER NOT NULL,exchange INTEGER NOT NULL,backup INTEGER NOT NULL);
CREATE TABLE practice_memory_uses(call_id TEXT NOT NULL,memory_id TEXT NOT NULL,version TEXT NOT NULL,PRIMARY KEY(call_id,memory_id));
CREATE INDEX idx_practice_memory_uses ON practice_memory_uses(memory_id,call_id);
`},
		// 内核串行执行升级。只有偏好修订需要同步和恢复。许可绑定本机与所选修订，投递流水仅用于本机限频，
		// 两者均不传输。按发生时间建立索引，避免定时检查扫描历史通知。
		{Version: 12, UpSQL: `
CREATE TABLE practice_advice_rules(id TEXT PRIMARY KEY,body TEXT NOT NULL);
CREATE TABLE practice_advice_grant(id INTEGER PRIMARY KEY CHECK(id=1),revision TEXT NOT NULL);
CREATE TABLE practice_advice_log(reason TEXT NOT NULL,delivered INTEGER NOT NULL,PRIMARY KEY(reason,delivered));
CREATE INDEX idx_practice_advice_time ON practice_advice_log(delivered);
`},
		// 内核升级事务串行建表。正式报告和批注、回收状态、自动周期均随学习同步与备份。
		// 编辑可能先于成果到达，按稳定编号弱关联；不设置级联删除，避免回收时丢失独立的批注分支。
		{Version: 13, UpSQL: `
CREATE TABLE practice_reports(id TEXT PRIMARY KEY,kind TEXT NOT NULL,day TEXT NOT NULL,zone TEXT NOT NULL,through TEXT NOT NULL,title TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_report_period ON practice_reports(kind,day,zone,through);
CREATE TABLE practice_report_edits(id TEXT PRIMARY KEY,report_id TEXT NOT NULL,field TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_report_edits ON practice_report_edits(report_id,field,id);
`},
		// 版本 14 由模块注册事务串行执行。重练与正式评分分别同步，允许恢复时先写进度再补齐评分或撤销，不使用级联外键。
		{Version: 14, UpSQL: `
CREATE TABLE practice_relearn(id TEXT PRIMARY KEY,review_id TEXT NOT NULL,card_id TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_relearn_review ON practice_relearn(review_id);
CREATE INDEX idx_practice_relearn_card ON practice_relearn(card_id);
`},
		// 升级事务串行建立预算规则和本机记账身份。只有预算修订随学习同步，预留与计费估算属于设备运行流水。
		// 老流水没有预留值，仍按已取得的用量统计。跨身份共享账户按起始时间检索，不依赖本机登录名称。
		{Version: 15, UpSQL: `
CREATE TABLE practice_tutor_budgets(id TEXT PRIMARY KEY,body TEXT NOT NULL);
CREATE TABLE practice_tutor_service(id INTEGER PRIMARY KEY CHECK(id=1),service TEXT NOT NULL);
ALTER TABLE practice_tutor_calls ADD COLUMN reserved INTEGER NOT NULL DEFAULT 0;
ALTER TABLE practice_tutor_calls ADD COLUMN cost_micros INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_practice_tutor_started ON practice_tutor_calls(started);
`},
		// 模块注册事务串行建立本机任务检查点。执行许可与进度不跨设备复制，报告实体和同步意图在同一分段事务中写入。
		{Version: 16, UpSQL: `
CREATE TABLE practice_report_jobs(id TEXT PRIMARY KEY, owner TEXT NOT NULL, body TEXT NOT NULL);
CREATE INDEX idx_practice_report_jobs_owner ON practice_report_jobs(owner);
CREATE INDEX idx_practice_report_jobs_state ON practice_report_jobs(json_extract(body,'$.state'));
`},
		// 设备授权只对单条记忆的指定版本和依据摘要生效，恢复或关闭时清空。内核升级事务串行建表，不同步、不备份。
		{Version: 17, UpSQL: `
CREATE TABLE practice_memory_grants(memory_id TEXT NOT NULL,revision TEXT NOT NULL,stamp TEXT NOT NULL,PRIMARY KEY(memory_id,revision,stamp));
`},
		// 导航偏好归学习所有。注册时由内核迁移事务串行建表，稳定操作号避免重复同步；不引用其他模块的数据表。
		{Version: 18, UpSQL: `
CREATE TABLE practice_navigation(id TEXT PRIMARY KEY,body TEXT NOT NULL);
`},
		// 概念关系按操作号追加，父版本可晚到。迁移事务串行建表，不给可回收的目标和步骤添加硬外键。
		{Version: 19, UpSQL: `
CREATE TABLE practice_relations(id TEXT PRIMARY KEY,edge TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_relations_edge ON practice_relations(edge);
`},
		// 注册时由内核迁移事务串行建表。资料号和操作号分别用于版本聚合与同步，不使用会随目标删除的外键。
		{Version: 20, UpSQL: `
CREATE TABLE practice_materials(id TEXT PRIMARY KEY,material TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_materials_ref ON practice_materials(material);
`},
		// 资料分章任务只保存本机执行所需的输入、规则版本和可重建检查点。授权仅限本次设备，七日到期清理，
		// 不进入同步或备份。内核升级事务串行建表，已确认的目标和卡片仍按原有实体独立保存。
		{Version: 21, UpSQL: `
CREATE TABLE practice_chapter_jobs(id TEXT PRIMARY KEY,owner TEXT NOT NULL,material TEXT NOT NULL,expires INTEGER NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_chapter_jobs_owner ON practice_chapter_jobs(owner,material);
CREATE INDEX idx_practice_chapter_jobs_expiry ON practice_chapter_jobs(expires);
CREATE INDEX idx_practice_chapter_jobs_state ON practice_chapter_jobs(json_extract(body,'$.state'));
`},
		// 保护点先于书目写入并同事务提交。跨设备消息可能乱序，不添加会阻止先到记录或级联销毁保护点的外键。
		// 内核注册迁移已串行化。只有确认后的增量清单随学习同步和备份，临时文件和字段授权不入库。
		{Version: 22, UpSQL: `
CREATE TABLE practice_material_batches(id TEXT PRIMARY KEY,body TEXT NOT NULL);
`},
		// 内核在模块迁移事务中串行建表。卡包保护点及撤销回执随学习模块同步和备份。
		// 卡片可以单独删除，回执必须保留以抵御旧请求重放，故不设置级联外键。
		{Version: 23, UpSQL: `
CREATE TABLE practice_card_receipts(id TEXT PRIMARY KEY,body TEXT NOT NULL);
`},
		// 内核迁移事务串行建表。并发保存点按操作号追加，父项允许乱序抵达，不用硬外键或级联删除。
		// 正式版本进入学习同步和备份，临时运行输出、运行许可与本机环境检测结果不落主库。
		{Version: 24, UpSQL: `
CREATE TABLE practice_lab(id TEXT PRIMARY KEY,project TEXT NOT NULL,seq INTEGER NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_lab_project ON practice_lab(project,seq,id);
`},
		// 模块迁移事务内串行创建。研究任务、笔记、复述和归档随学习同步，跨端允许先收作答。
		// 仓库与目标均为弱引用，绝不使用级联删除或读取外部表。临时解析和工作区权限仅在本机有效。
		{Version: 25, UpSQL: `
CREATE TABLE practice_research(id TEXT PRIMARY KEY,root TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_research_root ON practice_research(root,id);
`},
		// 模块注册时由内核事务串行迁移。生词及各次练习采用操作号去重，乱序同步允许先收子项，不加级联外键。
		{Version: 26, UpSQL: `
CREATE TABLE practice_language(id TEXT PRIMARY KEY,root TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_language_root ON practice_language(root,id);
`},
		// 模块注册时由迁移事务串行创建。模板版本单独同步，乱序分支允许父项后到，不使用外键或删除级联。
		{Version: 27, UpSQL: `
CREATE TABLE practice_subject(id TEXT PRIMARY KEY,parent TEXT NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_subject_parent ON practice_subject(parent,id);
`},
		// 模块迁移事务串行创建。版本、开练和作答只追加，允许子项先到，按敏感性选择恢复范围，不设级联外键。
		{Version: 28, UpSQL: `
CREATE TABLE practice_library(id TEXT PRIMARY KEY,parent TEXT NOT NULL,sensitive INTEGER NOT NULL,body TEXT NOT NULL);
CREATE INDEX idx_practice_library_parent ON practice_library(parent,id);
`},
		// 档案移除记录独占摘要主键。内核迁移事务串行建表，无外键，原始学习记录的生命周期保持独立。
		{Version: 29, UpSQL: `
CREATE TABLE practice_growth_removed(id TEXT PRIMARY KEY);
`},
		// 仅保存跨类型保护点，既有内容仍由各自实体管理。迁移事务串行建表，允许保护点先于引用同步，不建级联外键。
		{Version: 30, UpSQL: `
CREATE TABLE practice_share_receipts(id TEXT PRIMARY KEY,body TEXT NOT NULL);
`},
		// 恢复中断标志绑定本机加密副本，不能随业务同步或备份。单行随覆盖事务提交，旧请求不能解除新请求的暂停。
		{Version: 31, UpSQL: `
CREATE TABLE practice_restore_guard(id INTEGER PRIMARY KEY CHECK(id=1),checkpoint TEXT NOT NULL,attempt TEXT NOT NULL);
`},
		// 仅保存可丢弃的本机加密基线，不进入同步、快照或整机备份。无独立缓存库时由内核在主库幂等建表。
		{Version: 32, CacheUpSQL: `CREATE TABLE IF NOT EXISTS practice_draft_ancestor(slug TEXT PRIMARY KEY,wrapped TEXT NOT NULL);`},
		// 更正与原始评分同生命周期，旧评分默认无修订。迁移由内核串行执行，不改写旧分数、时间或复习单元。
		{Version: 33, UpSQL: `ALTER TABLE practice_card_reviews ADD COLUMN original_grade TEXT;
ALTER TABLE practice_card_reviews ADD COLUMN changes_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE practice_review_peers ADD COLUMN rating_changes INTEGER NOT NULL DEFAULT 0;`},
		// 本机执行检查点与调用流水不参与同步或快照。主键防止重放同一操作，不保存输入、回答或可跨进程恢复的许可。
		{Version: 34, UpSQL: `CREATE TABLE IF NOT EXISTS practice_tutor_queue(
 id TEXT PRIMARY KEY, owner TEXT NOT NULL, purpose TEXT NOT NULL, expires INTEGER NOT NULL,
 micros INTEGER NOT NULL, state TEXT NOT NULL, priority INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS practice_tutor_queue_pending ON practice_tutor_queue(state,priority,expires);`},
		// 疑问归学习模块所有，与评分独立。迁移事务串行建表，按卡清理由仓储与原卡同事务处理。
		// 设备声明仅限本机，避免旧设备把未识别的疑问当作已删除记录。
		{Version: 35, UpSQL: `CREATE TABLE practice_review_doubts(
 id TEXT PRIMARY KEY,card_id TEXT NOT NULL,cloze INTEGER NOT NULL,version TEXT NOT NULL,
 reason TEXT NOT NULL,marked_ms INTEGER NOT NULL,solved INTEGER NOT NULL);
 CREATE INDEX practice_doubts_card ON practice_review_doubts(card_id);
 ALTER TABLE practice_review_peers ADD COLUMN doubts INTEGER NOT NULL DEFAULT 0;`},
	}
}
