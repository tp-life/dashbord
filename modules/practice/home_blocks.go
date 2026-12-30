// 学习模块声明工作台布局项，排序、宽度、侧栏与隐藏偏好由宿主统一合并和同步。
package practice

import "github.com/tp-life/workbench/module"

// HomeBlocks 无参数，返回今日摘要、快速复习和六个可选组件的默认布局。仅提供初始值，不改写用户已保存的布局，无错误。
func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "practice-today", Title: "今日学习", FeatureID: "practice", Priority: 140, DefaultSpan: 6},
		{ID: "practice-goals", Title: "学习目标", FeatureID: "practice", Priority: 141, DefaultSpan: 6},
		{ID: "practice-daily", Title: "每日一题", FeatureID: "practice", Priority: 142, DefaultSpan: 6},
		{ID: "practice-knowledge", Title: "知识回顾", FeatureID: "practice", Priority: 143, DefaultSpan: 6},
		{ID: "practice-quick-review", Title: "快速复习", FeatureID: "practice", Priority: 145, DefaultSpan: 6},
		{ID: "practice-advice", Title: "导师建议", FeatureID: "practice", Priority: 146, DefaultSpan: 6},
		{ID: "practice-heatmap", Title: "学习热力图", FeatureID: "practice", Priority: 147, DefaultSpan: 6},
		{ID: "practice-reports", Title: "学习报告", FeatureID: "practice", Priority: 148, DefaultSpan: 6},
	}
}

// OptionalHomeBlocksV1 无参数，返回只在用户添加后显示的学习组件标识。布局沿用 preferences 同步，组件摘要由学习模块既有记录重算，无错误。
func (*Module) OptionalHomeBlocksV1() []string {
	return []string{"practice-advice", "practice-goals", "practice-daily", "practice-knowledge", "practice-heatmap", "practice-reports"}
}
