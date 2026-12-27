package notes

import (
	"github.com/tp-life/workbench/module"

	assetscontract "dashbord/modules/assets/contract"
	collectcontract "dashbord/modules/collect/contract"
	deploycontract "dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/hostcaps"
	marketcontract "dashbord/modules/market/contract"
	"dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
	schedulecontract "dashbord/modules/schedule/contract"
	warningscontract "dashbord/modules/warnings/contract"
)

// notesCapabilitySpecs is the single source of truth for notes' backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var notesCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              contract.CreateV1.ID,
		Title:           "从 Markdown 或 HTML 新建笔记",
		Description:     "将文章、摘录或外部摘要保存为新笔记（支持服务端 HTML 转 Markdown、父目录加密校验与多端幂等 ID）",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "新建笔记（无法读取既有加密笔记）",
	},
	{
		ID:              contract.AppendV1.ID,
		Title:           "向既有笔记追加段落",
		Description:     "向未加锁且上级目录未加密的目标笔记末尾安全追加 Markdown 或净化后的 HTML 段落（串行防并发覆盖，自动记录修订快照）",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "向未加锁笔记末尾追加内容（不返回既有正文）",
	},
	{
		ID:              contract.AppendDailyV1.ID,
		Title:           "向每日笔记追加闪记或摘录",
		Description:     "按闪记模板将摘抄（Markdown 或 HTML）、来源链接、时间戳与个人批注追加至指定日期的每日笔记，多端离线自动合并至同一篇笔记",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "向每日笔记追加闪记或摘录（多端自动合并）",
	},
	{
		ID:              contract.SearchV1.ID,
		Title:           "按标题或标签检索笔记目录",
		Description:     "按关键词、父页面或标签检索活跃笔记元信息（自动过滤回收站，加锁笔记不暴露标签且绝不返回任何笔记正文）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按标题或标签搜索笔记列表（不含正文）",
	},
	{
		ID:          contract.ListV1.ID,
		Title:       "列出活跃笔记元信息（内部）",
		Description: "供编译期同进程模块（如日程 AI 记忆、项目文档树）枚举活跃笔记元数据（含 ai_exclude 继承与加锁状态）；include_content 时附带未加锁且未排除 AI 的正文",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.GetMarkdownV1.ID,
		Title:       "获取单篇未加锁笔记正文（内部）",
		Description: "供编译期同进程模块读取未加锁且未开启 AI 排除的笔记正文",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.MetaV1.ID,
		Title:       "按 ID 读取笔记元信息（内部）",
		Description: "供编译期同进程模块（收藏、预警、行情）解析弱引用的笔记标题、是否存在与关联笔记列表；不含正文",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.ScanContentV1.ID,
		Title:       "扫描含指定标记的笔记正文（内部）",
		Description: "供编译期同进程模块（如收藏）重建自己在笔记中的引用索引：返回正文包含标记的未加锁笔记",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.DecryptLockV1.ID,
		Title:       "用密码解密加锁笔记正文（内部）",
		Description: "供编译期同进程模块（如日程 AI 记忆）用用户保存的通用解锁密码读取加锁笔记正文；密码错误时返回错误",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
}

// notesSlots are the frontend extension slots notes owns (contributed to by other modules' web
// packages or runtime plugins).
var notesSlots = []module.SlotSpec{
	{ID: contract.SlotToolbarActions, Title: "笔记编辑器工具栏操作", Kind: "action", Description: "在当前打开笔记的顶部操作栏注入跨模块或自定义插件动作"},
	{ID: contract.SlotEditorSlash, Title: "笔记斜杠命令菜单", Kind: "slash-command", Description: "在 Markdown 编辑器输入 / 时注入动态引用块或结构化模板"},
	{ID: contract.SlotContentBlock, Title: "笔记内嵌区块", Kind: "block", Description: "其他模块在笔记正文中渲染的引用块（文章、收藏、行情、预警等），模块关闭时原样保留"},
	{ID: contract.SlotEditorSelection, Title: "笔记选区动作", Kind: "selection-action", Description: "选中正文后浮出的跨模块动作"},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "笔记",
		Description:     "树状 Markdown 知识库、双链图谱、Excalidraw/Mermaid 图表、每日闪记、端到端密码锁与历史修订",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Icon:            "FileText",
		Group:           "knowledge",
		Enabled:         true,
		State:           "ok",
		MobileReady:     true,
		Page: &module.PageSpec{
			Title: "笔记",
			Icon:  "FileText",
			Sub:   "知识库与每日闪记",
			Group: "knowledge",
		},
		HomeBlocks:   m.HomeBlocks(),
		Capabilities: notesCapabilitySpecs,
		Slots:        notesSlots,
		Consumes: []module.ConsumedCapability{
			{ID: rsscontract.HTMLToMarkdownV1.ID, Optional: true, Degradation: "新建笔记传入 HTML 时降级为纯文本保留"},
			{ID: schedulecontract.OccurrencesV1.ID, Optional: true, Degradation: "笔记内嵌日程卡片不渲染日程列表"},
			{ID: schedulecontract.NextOccurrenceV1.ID, Optional: true, Degradation: "笔记内嵌日程卡片不显示下次触发时间"},
			{ID: marketcontract.NoteSnapshotV1.ID, Optional: true, Degradation: "笔记内嵌行情卡片降级为静态占位"},
			{ID: warningscontract.GetSummaryV1.ID, Optional: true, Degradation: "笔记内嵌警示卡片降级为静态占位"},
			{ID: collectcontract.GetCardV1.ID, Optional: true, Degradation: "笔记内嵌收藏卡片降级为静态占位"},
			{ID: assetscontract.UploadSourceV1.ID, Optional: true, Degradation: "禁用素材中心图床上传"},
			{ID: assetscontract.ResolveUploadV1.ID, Optional: true, Degradation: "禁用素材中心图床路径解析"},
			{ID: assetscontract.RegisterUploadV1.ID, Optional: true, Degradation: "上传附件不自动登记到素材中心"},
			{ID: deploycontract.HostLookupV1.ID, Optional: true, Degradation: "发布目标不校验或解析部署主机名称"},
			{ID: hostcaps.HostDialV1, Optional: true, Degradation: "禁用 SSH/SFTP 一键发布静态站点到远程主机"},
		},
		Emits: []module.EventSpec{
			{Type: contract.EventPurged, Title: "笔记已永久删除", Description: "彻底删除、回收站清理或远端墓碑删除笔记后逐条发出（payload: note_id, from_sync）"},
			{Type: contract.EventRefsChanged, Title: "笔记内嵌引用变化", Description: "未加锁笔记正文写入（本机或同步）后发出，供收藏 / 预警重建本机内嵌索引（payload: note_id, refs, from_sync）"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 AI 图表生成功能"},
			{Kind: "service", Name: "objstore", Optional: true, Degradation: "禁用外部 S3 兼容对象存储图床，仅使用本地附件存储"},
			{Kind: "capability", Name: "net.private", Optional: true, Degradation: "导入或抓取外部链接时拦截内网地址以防 SSRF"},
		},
	}
}
