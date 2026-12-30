-- 可选的 v1 合成记录，全部为虚构输入。只在隔离的新副本执行，事务失败时整批放弃。
BEGIN;
INSERT INTO practice_drafts VALUES ('two-sum','旧版未提交草稿',1704067200);
INSERT INTO practice_answers(slug,approach_md,created_at) VALUES ('two-sum','样例说明',1704067200);
INSERT INTO practice_problem_flags(slug,mastered,updated_at) VALUES ('two-sum',1,1704067200);
INSERT INTO practice_attempts(id,slug,started_at,finished_at,grade,passed) VALUES ('legacy-a','two-sum','2024-01-01T00:00:00Z','2024-01-01T00:01:00Z','good',1);
INSERT INTO practice_lists(id,name,slugs,updated_at) VALUES ('legacy-list','示例题单','["two-sum"]',1704067200);
INSERT INTO practice_cards(id,front,back,source_kind,source_id,created_at,updated_at) VALUES ('legacy-card','示例正面','示例背面','problem','removed-example',1704067200,1704067200);
INSERT INTO practice_card_reviews VALUES ('b','legacy-card',0,'good','2024-01-01T00:00:00Z'),('a','legacy-card',0,'again','2024-01-01T00:00:00Z');
INSERT INTO practice_interviews(id,kind,topic,started_at,updated_at) VALUES ('legacy-interview','design','隐私样本','2024-01-01T00:00:00Z',1704067200);
INSERT INTO practice_interview_messages VALUES ('m2','legacy-interview','user','第二条','2024-01-01T00:00:00Z'),('m1','legacy-interview','assistant','第一条','2024-01-01T00:00:00Z');
COMMIT;
