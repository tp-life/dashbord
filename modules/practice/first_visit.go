// 今日学习的首访判断只查询本模块数据。每次从现有记录推导，跨设备恢复后自动更新，无需另设已读标志。
package practice

// practiceHistorySQL 排除内置题库、空白默认牌组和可再生缓存。用户编写的草稿和未评分卡片也应视为已有进度。
// 同一查询供旧排期识别与首访判断使用，避免旧用户因尚未创建目标而被引导覆盖。
const practiceHistorySQL = `SELECT EXISTS(SELECT 1 FROM practice_preferences)
 OR EXISTS(SELECT 1 FROM practice_attempts) OR EXISTS(SELECT 1 FROM practice_cards WHERE status!='withdrawn')
 OR EXISTS(SELECT 1 FROM practice_card_reviews) OR EXISTS(SELECT 1 FROM practice_goals)
 OR EXISTS(SELECT 1 FROM practice_drills) OR EXISTS(SELECT 1 FROM practice_review_breaks) OR EXISTS(SELECT 1 FROM practice_evidence) OR EXISTS(SELECT 1 FROM practice_study_events) OR EXISTS(SELECT 1 FROM practice_problem_flags)
 OR EXISTS(SELECT 1 FROM practice_lists WHERE kind='custom') OR EXISTS(SELECT 1 FROM practice_interviews)
 OR EXISTS(SELECT 1 FROM practice_drafts) OR EXISTS(SELECT 1 FROM practice_answers)
 OR EXISTS(SELECT 1 FROM practice_decks WHERE id!='default' OR name!='默认牌组' OR suspended!=0 OR sort!=0)`

// firstVisit 无参数，返回是否可展示首个目标入口。查询错误保守地隐藏提示，不阻止读取其他计划。
// 本次判断仅影响引导文案，没有写入。旧设置走内核接口，避免在单连接事务内重入数据库。
func (s *Store) firstVisit() bool {
	var known bool
	err := s.db().QueryRow(practiceHistorySQL + `
 OR EXISTS(SELECT 1 FROM practice_reports)
 OR EXISTS(SELECT 1 FROM practice_report_edits)
 OR EXISTS(SELECT 1 FROM practice_memories)
 OR EXISTS(SELECT 1 FROM practice_advice_rules)
 OR EXISTS(SELECT 1 FROM practice_tutor_calls)`).Scan(&known)
	if err != nil || known {
		return false
	}
	_, legacy, err := s.wb.GetSetting(practiceSettingsKey)
	return err == nil && !legacy
}
