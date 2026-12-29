// 本文件定义可激活版本的校验规则。内置固定版本摘要支持完全离线导入，新版本使用同一不可变提交的校验清单。
package localmodels

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// pinnedHashes 返回官方固定提交的文件摘要，无参数和错误。每次构造独立映射，防止下载结果覆盖信任基准。
func pinnedHashes() map[string]string {
	return map[string]string{
		configFile:   "ec547e9ac8d964987062919bbc89c9d5145ca7190f8dd7f517041ec6805ee574",
		backboneFile: "03385d49ed39ff33cb560cb996b4d687c2bd504d9f9cc4bc1e829ee6deb7c119",
		decoderFile:  "3d08dd4dc9ba827b15aa14dc6e3f84bf5fee78d72f4e70ceb204090025bdc72d",
	}
}

// expectedHashes 根据 ctx、客户端 hc、仓库 repo、提交 rev 和可选访问令牌 token 读取权重摘要。
// 返回预期摘要或网络、授权、格式错误。禁止在无法确定提交时退回可变分支，避免下载与校验版本不一致。
func expectedHashes(ctx context.Context, hc *http.Client, repo, rev, token string) (map[string]string, error) {
	if rev == DefaultModelRevision {
		return pinnedHashes(), nil
	}
	if len(rev) != 40 || !isHexString(rev) {
		return nil, errors.New("模型版本不是有效的提交标识")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hfBaseEndpoint()+"/"+repo+"/resolve/"+rev+"/SHA256SUMS", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型校验清单不可用，HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || len(f[0]) != 64 || !isHexString(f[0]) {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(f[1], "*"), "./")
		out[name] = strings.ToLower(f[0])
	}
	if out[backboneFile] == "" || out[decoderFile] == "" {
		return nil, errors.New("模型校验清单缺少必要的权重摘要")
	}
	return out, nil
}

// verifyWeights 比对实际摘要 got 和独立取得的预期值 want。成功返回空，必需权重缺失或不匹配时返回文件名。
func verifyWeights(got, want map[string]string) error {
	for _, name := range []string{backboneFile, decoderFile, configFile} {
		if name == configFile && want[name] == "" {
			continue
		}
		if len(want[name]) != 64 || got[name] != want[name] {
			return fmt.Errorf("模型文件 %s 的 SHA-256 校验失败，请重新下载与指定版本匹配的文件", name)
		}
	}
	return nil
}

// runtimeVersion 将发布版本字符串 v 转成三段数字，返回数字和有效标记。仅接受稳定版本，避免路径字符和预发布版本。
func runtimeVersion(v string) ([3]int, bool) {
	var result [3]int
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return result, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || strconv.Itoa(n) != part {
			return result, false
		}
		result[i] = n
	}
	return result, true
}

// newerRuntime 比较候选版本 next 与当前版本 current，返回是否严格更新，格式异常返回假。
func newerRuntime(next, current string) bool {
	a, ok := runtimeVersion(next)
	b, valid := runtimeVersion(current)
	if !ok || !valid {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
