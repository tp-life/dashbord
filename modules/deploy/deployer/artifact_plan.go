// 交付计划按目标复用本机不可变包。环境配置不写入摘要材料，构建命令和本机路径仅在内存中参与计算。
package deployer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// buildConfigDigest 接收项目、打包参数、目标平台、最终映射与排除规则，返回构建输入摘要。
// 输入均为可序列化的值，编码失败时返回空串。摘要用于核对来源，不能替代压缩包本身的内容校验。
func buildConfigDigest(p *records.Project, opts BuildOptions, platform string, mappings []deploymodel.ArtifactMapping, ignores []string) string {
	command := ""
	if !opts.SkipBuild && strings.TrimSpace(opts.OverridePath) == "" {
		command = p.BuildCommand
	}
	raw, err := json.Marshal(struct {
		Schema, Service, Platform, Command string
		Mappings                           []deploymodel.ArtifactMapping
		Ignores                            []string
	}{"deploy.build.v1", p.ServiceType, platform, command, mappings, ignores})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// UsesPackage 接收 p（项目）、d（部署目标）及 action（本次动作），返回是否使用本机包，无异常。
// 纯镜像、配置同步和存量服务不参与构建及选包校验，不能为它们虚构本地版本。
func UsesPackage(p *records.Project, d *deploymodel.Deployment, action string) bool {
	if action == "config_sync" || d.ProcessMode == "legacy" {
		return false
	}
	mode := d.DockerConfig.DeployMode
	return d.ProcessMode != "docker" || !(mode == "image" || mode == "" && strings.TrimSpace(d.DockerConfig.Image) != "" && strings.TrimSpace(p.LocalDir) == "")
}

// CheckBatchPackages 接收 ctx（取消与已确认来源）、project（项目键）、packages（目标平台到归档标识的映射）。
// 返回按归档标识冻结的来源或错误。每个包只读取一次记录并校验一次文件，复用时仍逐个平台核对兼容性。
// 批量构建后先核完整批，任何缺包或身份漂移都阻止首台发布。此处不持有数据库事务跨越文件读取。
func (e *Engine) CheckBatchPackages(ctx context.Context, project string, packages map[string]string) (map[string]ReviewedSource, error) {
	verified := make(map[string]ReviewedSource)
	for platform, id := range packages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if id == "" || platform == "" {
			return nil, errors.New("批量发布缺少目标平台或产物")
		}
		if known, ok := verified[id]; ok {
			if err := delivery.ValidateArtifact(project, platform, project, known.Arch, known.Version); err != nil {
				return nil, err
			}
			continue
		}
		a, err := e.Store.GetArtifact(id)
		if err != nil || a == nil || a.ID != id {
			return nil, errors.New("批量发布找不到所选的本机产物")
		}
		if err = verifyReviewedPackage(ctx, a); err != nil {
			return nil, err
		}
		if err = verifyPackage(ctx, a, project, platform); err != nil {
			return nil, err
		}
		verified[id], err = reviewedArchive(a)
		if err != nil {
			return nil, err
		}
	}
	return verified, ctx.Err()
}
