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
// 首访专用查询只检查用户内容是否存在，不读取正文。单语句使用同一快照，无需写事务或显式锁。
// 新增领域的记录不能参与旧算法选择，故不扩展上方公用查询。内置题库、缓存、设备授权与布局偏好不代表学过。
func (s *Store) firstVisit() bool {
	var known bool
	err := s.db().QueryRow(practiceHistorySQL + `
 OR EXISTS(SELECT 1 FROM practice_materials)
 OR EXISTS(SELECT 1 FROM practice_relations)
 OR EXISTS(SELECT 1 FROM practice_lab)
 OR EXISTS(SELECT 1 FROM practice_research)
 OR EXISTS(SELECT 1 FROM practice_language)
 OR EXISTS(SELECT 1 FROM practice_subject)
 OR EXISTS(SELECT 1 FROM practice_library)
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
