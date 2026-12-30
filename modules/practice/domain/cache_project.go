// 缓存实战是实验修订上的一份分阶段作业。验收入口、需求和公开用例固定在首版课程中；升级课程时保留旧版，避免改写历史。
package domain

import (
	_ "embed"
	"errors"
	"slices"
	"strings"
)

// CacheDriver 是在隔离环境运行的只读验收入口，浏览器只能编辑同包的实现文件。
//
//go:embed cachev1/driver.go.txt
var CacheDriver string

// CacheScaffold 提供无答案的接口约定，供所有难度开始练习。
//
//go:embed cachev1/scaffold.go.txt
var CacheScaffold string

// CacheMilestone 描述阶段交付与教学材料。验收按顺序累积，后续优化必须继续满足旧契约。
type CacheMilestone struct {
	Title       string  `json:"title"`
	Goal        string  `json:"goal"`
	Before      string  `json:"before"`
	Reading     string  `json:"reading"`
	Requirement string  `json:"requirement"`
	Hint        string  `json:"hint"`
	Steps       string  `json:"steps"`
	Example     string  `json:"example"`
	Review      string  `json:"review"`
	Case        LabCase `json:"test"`
}

// CacheCourse 无参数，返回独立的首版课程内容，不读外部文件或用户项目。每项用例均须比对实际输出。
func CacheCourse() []CacheMilestone {
	return []CacheMilestone{
		{"KV 存储", "处理空值、覆盖和幂等删除", "Go 方法、映射、零值", "映射查询的第二个返回值表示存在性。只有值无法区分空串与缺失。",
			"实现 NewCache、Set、Get、Delete。实例互相独立。保留空值，覆盖后只读到新值，重复删除安全。",
			"分开记录值和存在性。", "先初始化每个实例的映射，再实现覆盖和删除，最后验证空值。", "v, ok := entries[key]", "删除后是否还会读到旧值？",
			LabCase{"空值、覆盖与删除", "kv\n", "HIT: MISS\nHIT:new\nMISS", true}},
		{"过期", "精确定义过期边界", "结构体、逻辑时间", "到期时刻是排他的右端点，读取时惰性清理不需要后台定时器。",
			"expires 为绝对逻辑秒，0 表示永久。now ≥ expires 时非永久键失效。新写入完全替换旧期限。",
			"不要依赖机器时钟。", "把期限和值放在同一记录。先检查是否过期，再更新访问记录。", "expired := deadline != 0 && now >= deadline", "覆盖和到期发生在同一秒时如何决定结果？",
			LabCase{"到期边界与取消期限", "ttl\n", "HIT:v MISS MISS\nHIT:new", true}},
		{"LRU 淘汰", "保持固定容量", "双向链表、索引", "索引保存节点地址，链表保存新旧顺序。删除和过期必须同时清理两者。",
			"达到容量时淘汰最久未使用的键。命中与覆盖都刷新顺序，覆盖不额外占用容量。",
			"避免逐次扫描全表。", "把最近访问放在表头，超限时摘除表尾，检查映射和链表数量。", "order.MoveToFront(node)", "删除、覆盖、过期时索引和节点是否一致？",
			LabCase{"命中和覆盖刷新顺序", "lru\n", "HIT:1 MISS HIT:3\nHIT:4 MISS HIT:5", true}},
		{"并发计数", "防止丢失更新", "互斥、临界区", "命中也会移动节点，所以读取可能修改共享状态。读改写要在同一个临界区内完成。",
			"实现 Increment。缺失键从 0 开始，按十进制保存。16 个协程各加 500 次，最终值必须为 8000。",
			"分别锁住 Get 和 Set 不能保护一次完整递增。", "先区分带锁入口和内部操作，再把计数和 LRU 更新放到同一个锁内。", "mu.Lock(); defer mu.Unlock()", "是否重复加锁？通过计数用例仍需检查其他并发路径。",
			LabCase{"并发增量不丢失", "parallel\n", "HIT:8000", true}},
		{"快照持久化", "跨实例恢复值与期限", "序列化、复制语义", "快照由调用者持有。独立字节串可作为持久化边界，不应包含互斥锁和内部指针。",
			"Dump 返回独立快照字节，Restore 恢复到新实例。保留键、值、过期时间，不访问宿主文件。",
			"区分可序列化记录和运行态索引。", "复制记录，编码成字节，解码后重新建立索引，核对到期行为。", "data, err := json.Marshal(records)", "恢复是否依赖原实例、地址或当前时间？",
			LabCase{"独立实例快照往返", "restore\n", "HIT:one MISS HIT:two", true}},
		{"HTTP 接口", "定义读写边界", "HTTP 方法、状态码", "处理器依赖请求和响应抽象，内存记录器可在不开放端口的情况下复核协议。",
			"实现 ServeHTTP 的 /kv/{key}。PUT 保存正文并返回 204，GET 命中返回 200 与原文，缺失 404，DELETE 返回 204，其他方法 405。非 200 正文为空。",
			"用 WriteHeader 明确表示无正文。", "解析路径与方法，限制请求体，再把 KV 返回值映射为状态码。", "w.WriteHeader(http.StatusNoContent)", "错误状态是否无意中泄露内部信息？",
			LabCase{"内存 HTTP 请求序列", "http\n", "404:\n204:\n200:hello\n204:\n404:\n405:", true}},
		{"性能优化", "检查大批量淘汰的吞吐", "复杂度、热点与锁竞争", "固定负载只适合比较同机同环境版本。容器时间包含进程启动成本，不代表生产吞吐。",
			"容量 8192，连续写入十万个不同键，再读取十万个键。单组限时 3 秒。记录优化取舍、前后用时与环境差异。",
			"检查淘汰时是否存在全表扫描。", "先记录基线，再优化一个热点，在相同环境复跑并核对结果。", "十万次写入后仍保留最近 8192 个键。", "是否用同一输入、同一镜像重复测量？",
			LabCase{"十万次写入与十万次查询", "load\n", "8192 MISS HIT:v", true}},
		{"架构复盘", "验证故障恢复和重放", "失败原子性、恢复目标", "替换前完整校验新状态。能反复恢复同一版本是故障重试的重要条件。",
			"拒绝截断快照且保留原数据，完整快照恢复替换旧状态，反复重放结果一致。复盘中说明一致性、可容忍的数据损失、恢复时限与失败降级。",
			"不要先清空当前状态再尝试解码。", "在临时状态校验格式和容量，通过后一次切换。记录依赖与降级边界。", "先构造候选状态，再交换引用。", "损坏、回退与重复恢复时分别保护了什么？",
			LabCase{"截断保护与幂等恢复", "recovery\n", "HIT:safe\nHIT:safe MISS", true}},
	}
}

// CacheWork 为已保存版本的实战上下文。Target 仅含项目稳定标识，任务摘要和当次读取许可不随版本保存。
type CacheWork struct {
	Version    int    `json:"version"`
	Stage      int    `json:"stage"`
	Mode       string `json:"mode"`
	Reflection string `json:"reflection,omitempty"`
	Target     string `json:"target,omitempty"`
}

// Validate 接收版本源码，返回首版任务绑定错误。运行凭据绑定源码摘要，标题、模式、入口和用例必须与所选阶段完全相同。
func (w CacheWork) Validate(s LabSource) error {
	course := CacheCourse()
	if w.Version != 1 || w.Stage < 1 || w.Stage > len(course) || !slices.Contains([]string{"教程", "挑战", "独立"}, w.Mode) || len(w.Reflection) > 8192 || len(w.Target) > 128 || strings.ContainsAny(w.Target, "\r\n\x00") || strings.TrimSpace(w.Target) != w.Target {
		return errors.New("请核对实战阶段、模式、复盘或项目标识")
	}
	if s.Language != "go" || len(s.Files) < 2 || s.Files[0] != (LabFile{Name: "main.go", Text: CacheDriver}) || len(s.Cases) != w.Stage || s.Title != "缓存服务 · "+course[w.Stage-1].Title+" · "+w.Mode {
		return errors.New("实战必须保留原始验收入口、模式和全部用例")
	}
	var requirements []string
	for i, m := range course[:w.Stage] {
		if s.Cases[i] != m.Case {
			return errors.New("实战验收用例不可替换")
		}
		requirements = append(requirements, m.Requirement)
	}
	if strings.Join(requirements, "\n") != s.Task {
		return errors.New("实战需求与版本不一致")
	}
	return nil
}

// CacheAccepted 无参数，返回此版本是否通过全部累计用例并有人工评阅和复盘。不会据此确认外部交付或提升掌握等级。
func (v LabRevision) CacheAccepted() bool {
	return v.Work != nil && v.Validate() == nil && v.Evidence != nil && v.Evidence.Status == "passed" && strings.TrimSpace(v.Notes) != "" && strings.TrimSpace(v.Work.Reflection) != ""
}
