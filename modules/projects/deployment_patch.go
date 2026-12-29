// 历史项目表单和版本化部署配置共用的输入投影。保留请求没有声明的本机字段和凭据。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

var errLegacyProjectForm = errors.New("旧接口只接受带版本的名称和说明，请升级客户端后再修改其他配置")

// deploymentPatch 接收 current（已核对版本的项目快照）、raw（原请求）与 v1（是否为新版部署表单）。
// 返回仅叠加已提交字段的项目或格式、旧协议权限错误。不写库，不接收请求指定的项目版本作为当前值。
func deploymentPatch(current Project, raw json.RawMessage, v1 bool) (Project, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return Project{}, errors.New("项目配置格式错误")
	}
	delete(fields, "id")
	delete(fields, "updated_at")
	if !v1 {
		// 旧客户端可能把所有不认识的字段都写成零值。整份旧表单必须明确拒绝，不能只保存其中一部分。
		for name := range fields {
			if name != "name" && name != "description" {
				return Project{}, errLegacyProjectForm
			}
		}
		// 只返回实际写入的两列，其他已解密配置不参与旧协议的序列化。
		patch := Project{ID: current.ID, UpdatedAt: current.UpdatedAt, Name: current.Name, Description: current.Description}
		for _, value := range fields {
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return Project{}, errors.New("名称和说明不能为 null")
			}
		}
		if json.Unmarshal(raw, &patch) != nil || strings.TrimSpace(patch.Name) == "" {
			return Project{}, errors.New("项目名称或说明无效")
		}
		if len(fields) == 0 {
			return Project{}, errors.New("请提供要修改的名称或说明")
		}
		return patch, nil
	}
	// 从当前版本的可写配置构造全新的值。直接向旧切片反序列化时会复用底层数组，
	// 新变量只有名称时可能错误继承同下标的旧变量值，因此嵌套集合必须整体替换。
	allowed := deploymentForm(&current)
	delete(allowed, "id")
	delete(allowed, "created_at")
	delete(allowed, "updated_at")
	for name, value := range fields {
		if _, ok := allowed[name]; !ok {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			// 历史表单会将未加载的数组写作 null。主动清空要求提交空数组或空字符串。
			continue
		}
		if name == "default_docker_config" {
			cfg, err := patchDockerConfig(current.DefaultDockerConfig, value)
			if err != nil {
				return Project{}, err
			}
			allowed[name] = cfg
			continue
		}
		allowed[name] = value
	}
	var out Project
	body, err := json.Marshal(allowed)
	if err != nil || json.Unmarshal(body, &out) != nil || strings.TrimSpace(out.Name) == "" {
		return Project{}, errors.New("项目名称或部署配置无效")
	}
	out.ID, out.UpdatedAt = current.ID, current.UpdatedAt
	return out, nil
}

// patchDockerConfig 接收 current（当前容器配置）和 raw（提交的嵌套对象），返回合并配置或格式错误。
// 仅替换请求提供的字段，旧表单缺少构建参数时沿用本机值。显式空数组仍表示清空。
func patchDockerConfig(current DockerConfig, raw json.RawMessage) (DockerConfig, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return DockerConfig{}, errors.New("容器配置格式无效")
	}
	// 先编码现有值再逐项覆盖，避免合并两个不同位置的构建参数或复用底层切片。
	body, err := json.Marshal(current)
	if err != nil {
		return DockerConfig{}, err
	}
	var merged map[string]json.RawMessage
	if err = json.Unmarshal(body, &merged); err != nil {
		return DockerConfig{}, err
	}
	for name, value := range fields {
		if _, ok := merged[name]; ok && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			merged[name] = value
		}
	}
	body, err = json.Marshal(merged)
	var result DockerConfig
	if err != nil || json.Unmarshal(body, &result) != nil {
		return DockerConfig{}, errors.New("容器配置格式无效")
	}
	return result, nil
}
