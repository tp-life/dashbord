// 项目外发规则只决定能否申请逐次复核，不授予读取资料、运行工具或直接发送的权限。
package disclosure

// Reviewable 根据 policy（项目策略字符串）返回能否进入预览，无异常。
// 旧项目的空值沿用逐次复核。未知规则可能来自更严格的新版本，故按禁止处理。
func Reviewable(policy string) bool { return policy == "" || policy == "review" }
