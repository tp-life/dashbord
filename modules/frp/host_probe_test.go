// 穿透巡检使用固定样本，不读取本机配置，不访问远程主机。
package frp

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// TestHostProbe 接收 t（测试上下文），无返回值。脚本语法、降级判定或状态解析不符合协议时失败。
func TestHostProbe(t *testing.T) {
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(hostProbeScript)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	const server = "COMP_FRPS=1|1|0|0.61|:7000\n"
	const peer = "COMP_FRPC=0|0|0||\n"
	raw, err := parseHostProbe("login greeting\n" + server + peer)
	var got map[string]probeStatus
	if err != nil || json.Unmarshal(raw, &got) != nil || len(got) != 2 || !got["frps"].Running || got["frps"].Summary != ":7000" || got["frpc"].Installed {
		t.Fatal("双端状态解析失败")
	}
	for _, bad := range []string{server, server + server + peer, server + "COMP_FRPC=0|0", server + "COMP_FRPC=0|x|0||"} {
		if _, err := parseHostProbe(bad); err == nil {
			t.Fatal("接受了不完整或重复的巡检数据")
		}
	}
}
