package assets

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/assets/contract"
	collectcontract "dashbord/modules/collect/contract"
	notescontract "dashbord/modules/notes/contract"
	projectscontract "dashbord/modules/projects/contract"
)

// assetsCapabilitySpecs is the single source of truth for assets' backend capabilities.
// RegisterCapabilities and provideUploads bind handlers via Manifest().MustCapability(...) so
// each capability is declared once and reported identically by GET /api/modules and Broker.
var assetsCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "assets.search.v1",
		Title:           "检索多媒体素材库",
		Description:     "按关键词、媒体类型（image / video / audio / file）、存储源、标签或素材集检索活跃素材及预览地址（绝不返回对象存储密钥）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "检索多媒体素材元数据与预览链接",
	},
	{
		ID:              "assets.collections.v1",
		Title:           "查询素材集与项目关联包",
		Description:     "读取全部素材集或指定项目（project_id）绑定的多媒体素材包列表",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取素材集与项目素材包目录",
	},
	{
		ID:          contract.UploadSourceV1.ID,
		Title:       "读取素材源上传配置",
		Description: "返回素材源的对象存储地址与凭据，供笔记图床直接上传（仅限编译期模块）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.ResolveUploadV1.ID,
		Title:       "解析素材源上传路径",
		Description: "按素材源或自定义前缀模板（{yyyy}/{mm}/{dd}）生成对象键并校验前缀白名单（仅限编译期模块）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.RegisterUploadV1.ID,
		Title:       "登记外部模块上传的素材",
		Description: "把其他模块写入素材源的对象登记为素材（来源为调用模块，版权为自有；仅限编译期模块）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "素材中心",
		Description:     "多 OSS 与本机多媒体素材库：图片、视频、音频标签检索、预览与项目素材包",
		Kind:            module.KindBuiltin,
		Group:           "knowledge",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    assetsCapabilitySpecs,
		Consumes: []module.ConsumedCapability{
			{ID: collectcontract.GetItemV1.ID, Optional: true, Degradation: "禁用从收藏条目转存到素材中心"},
			{ID: collectcontract.LocalFileV1.ID, Optional: true, Degradation: "转存收藏文件时回退为扫描本地缓存目录"},
			{ID: notescontract.ScanContentV1.ID, Optional: true, Degradation: "素材使用追踪不扫描笔记正文引用"},
			{ID: notescontract.MetaV1.ID, Optional: true, Degradation: "素材使用追踪不解析引用笔记的标题"},
			{ID: notescontract.ListV1.ID, Optional: true, Degradation: "素材使用追踪不枚举活跃笔记"},
			{ID: projectscontract.LocalRefsV1.ID, Optional: true, Degradation: "素材使用追踪不扫描本地项目仓库引用"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭图片与素材 AI 自动打标功能"},
			{Kind: "capability", Name: "net.private", Optional: true, Degradation: "从收藏转存远程链接时拦截内网地址以防 SSRF"},
		},
	}
}
