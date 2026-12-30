// 内置起点诊断在离线且无模型时可用。发布过的版本不可更改，内容更新需分配新标识并保留旧记录。
package domain

// ChannelQuestions 无参数，返回内置题的全新切片。每个版本由固定标识及发布时间保证跨端摘要一致，无外部错误。
func ChannelQuestions() []DrillEvent {
	rows := []DrillEvent{}
	// add 接收版本号 id 和题目 q，追加可同步的确定性消息，无返回值或错误，避免两端首次选用时产生冲突副本。
	add := func(id string, q Exercise) {
		rows = append(rows, DrillEvent{DrillCommand: DrillCommand{ID: id, Action: "exercise", Exercise: &q}, At: 1767225600, Seq: 1})
	}
	add("ff2317d1-53cc-45f7-8b7e-f1ab9f780101", Exercise{Kind: "single", Prompt: "ch := make(chan int, 1)\nch <- 7\nclose(ch)\nv, ok := <-ch\n\nv 和 ok 的值是什么？", Options: []string{"0, false", "7, true", "7, false", "触发 panic"}, Key: "B", Hint: "关闭前还剩几项没有被接收？", Reason: "关闭后仍可接收队列中的 7，收到真实发送的值时 ok 为 true。"})
	add("ff2317d1-53cc-45f7-8b7e-f1ab9f780102", Exercise{Kind: "judge", Prompt: "select 中从 nil 通道接收的分支会立即就绪。", Key: "错", Hint: "想想如何暂时禁用 select 的一个分支。", Reason: "nil 通道永远无法就绪。若没有其他就绪分支，select 会走 default 或等待。"})
	add("ff2317d1-53cc-45f7-8b7e-f1ab9f780103", Exercise{Kind: "blank", Prompt: "从已关闭且已排空的通道执行 v, ok := <-ch，ok 的 Go 布尔字面量是？", Key: "false", Hint: "需要区分收到真实零值与再也没有数据。", Reason: "排空后接收返回元素零值与 false，发送的真实零值仍会伴随 true。"})
	add("ff2317d1-53cc-45f7-8b7e-f1ab9f780104", Exercise{Kind: "teach", Prompt: "向新同事解释，多个生产者共用一个通道时，谁应负责关闭它？说明风险并举例。", Key: "用 WaitGroup 等待所有生产者退出，由协调者执行一次 close，消费者用 range 读到结束。", Hint: "必须先证明不会再有人发送。", Reason: "向已关闭通道发送和重复关闭都会触发 panic。消费者提前退出时还需用取消信号解除阻塞的发送。"})
	return rows
}

// IsDrillEntity 接收同步实体名 kind，返回是否属于训练事件流，未知类型返回否，无错误。
func IsDrillEntity(kind string) bool {
	return kind == "exercise" || kind == "drill" || kind == "submission" || kind == "drill_cause"
}
