// 交付计划按目标复用本机不可变包。环境配置不写入摘要材料，构建命令和本机路径仅在内存中参与计算。
package deployer

import (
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

// CheckBatchPackages 接收 project（项目键）、packages（目标平台到归档标识的映射），返回缺包、摘要或平台不匹配错误。
// 在启动第一台实例之前核完所有平台，避免混合目标仅部分发布。实例真正执行时还要按当时的主机重新核对。
func (e *Engine) CheckBatchPackages(project string, packages map[string]string) error {
	verified := make(map[string]*deploymodel.Artifact)
	for platform, id := range packages {
		if id == "" {
			return errors.New("批量发布缺少目标平台的产物")
		}
		a := verified[id]
		if a == nil {
			var err error
			a, err = e.Store.GetArtifact(id)
			if err != nil {
				return errors.New("批量发布找不到所选的本机产物")
			}
			if err = verifyPackage(a, project, platform); err != nil {
				return err
			}
			verified[id] = a
		} else if err := delivery.ValidateArtifact(project, platform, a.ProjectID, a.Arch, a.Version); err != nil {
			return err
		}
	}
	return nil
}
