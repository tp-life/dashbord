// 旧端不认识新增字段，不能把整条快照中的空值理解为主动删除。只有独立文本可以按前序版本补入。
package changes

// LegacyText 接收 present（字段在原消息中明确出现且类型正确）、sameParent（直接基于当前基线）和
// unchanged（本机仍保留该字段的基线值），返回是否允许旧端自动修改本组，无错误。
// 状态与完成依据、关联、提醒、凭据和集合必须通过新协议或人工决议修改。
func (g Group) LegacyText(present, sameParent, unchanged bool) bool {
	return g.Editable() && present && sameParent && unchanged
}
