// 研发检索是任务聚合的只读投影。只展示已经采纳的引用，不探测仓库、调用平台或从关联状态推断任务完成。
package projects

// developmentActivitySQL 接收 source（来源字符串），返回固定查询片段，未知来源返回空串。
// 范围、日期和游标由 localActivity 在同一个只读事务中追加。查询参数不拼入 SQL，不新增索引副本和同步实体。
func developmentActivitySQL(source string) string {
	// 单独保留评审来源的旧分页身份。手动记录的提交代表任务关联，和本机扫描到的 Git 对象是不同的事实。
	var kinds string
	switch source {
	case "review":
		kinds = "('review')"
	case "development":
		kinds = "('branch','commit','ci')"
	default:
		return ""
	}
	// 只有有效奇数版才对应现存目标。存储键是类别和对象身份，展示值可能带有完整网页地址。
	// 先按身份格式排除异常历史键，再生成事件标识，防止链接、分支名或搜索文本流入响应、游标和导航参数。
	// 显示身份末八位，便于区分同一任务的多个目标。跳转始终匹配完整键，绝不使用短号定位。
	return `SELECT t.id||':'||j.key,p.id,p.name,
 (CASE substr(j.key,1,instr(j.key,':')-1)
  WHEN 'ci' THEN 'CI' WHEN 'review' THEN '评审' WHEN 'branch' THEN '分支' ELSE '提交' END)
 ||' · '||substr(j.key,-8)||' · '||t.title,t.id,t.updated_at AS stamp
 FROM projects_live_tasks t JOIN projects_live_items p ON p.id=t.project_id
 JOIN json_each(t.work_json,'$.development') j
 WHERE substr(j.key,1,instr(j.key,':')-1) IN ` + kinds + `
 AND json_type(j.value,'$.version')='integer'
 AND json_extract(j.value,'$.version') BETWEEN 1 AND 4294967295
 AND json_extract(j.value,'$.version')%2=1
 AND json_type(j.value,'$.value')='text'
 AND substr(json_extract(j.value,'$.value'),1,instr(j.key,':'))=substr(j.key,1,instr(j.key,':'))
 AND length(json_extract(j.value,'$.value'))>instr(j.key,':')
 AND ((length(j.key)-instr(j.key,':')=64 AND substr(j.key,instr(j.key,':')+1) NOT GLOB '*[^0-9a-f]*')
 OR ((j.key GLOB 'ci:*' OR j.key GLOB 'review:*')
 AND substr(j.key,instr(j.key,':')+1) GLOB '????????-????-8???-[89ab]???-????????????'
 AND length(replace(substr(j.key,instr(j.key,':')+1),'-',''))=32
 AND replace(substr(j.key,instr(j.key,':')+1),'-','') NOT GLOB '*[^0-9a-f]*'
 AND instr(json_extract(j.value,'$.value'),j.key||':https://')=1))
 AND (?2='' OR instr(lower(t.title),?2) OR '#'||t.number=?2
 OR instr(lower(json_extract(j.value,'$.value')),?2) OR substr(j.key,-8)=?2)`
}
