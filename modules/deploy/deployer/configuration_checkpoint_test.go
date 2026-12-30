// 真实临时目录模拟目标端文件，覆盖原有空文件、首次创建和发布期间的人工改动。无需 SSH 或网络。
package deployer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// TestConfigCheckpointRestore 接收 t（*testing.T，临时目录上下文），无返回值。
// 恢复覆盖外部编辑、丢失原文件权限、错误删除已有文件或未识别新建文件均报告失败。
func TestConfigCheckpointRestore(t *testing.T) {
	for _, drift := range []bool{false, true} {
		root := t.TempDir()
		shared := filepath.Join(root, "shared")
		if err := os.Mkdir(shared, 0700); err != nil {
			t.Fatal(err)
		}
		env := filepath.Join(shared, ".env")
		if err := os.WriteFile(env, nil, 0640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(env, 0640); err != nil {
			t.Fatal(err)
		}
		client := sshkit.NewLocalClient(&model.Host{ID: model.LocalHostID})
		c, err := startConfigCheckpoint(client, root)
		if err != nil {
			t.Fatal(err)
		}
		// 清理回调不接收参数，无返回值。即使中途断言失败也回收本次独占的测试现场。
		t.Cleanup(func() {
			if err := c.cleanup(); err != nil {
				t.Error(err)
			}
		})
		if err := c.write(".env", "candidate", "0600"); err != nil {
			t.Fatal(err)
		}
		if err := c.write("conf/site.conf", "created", "0644"); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(shared, "conf", "site.conf")
		if drift {
			if err := os.WriteFile(file, []byte("manual"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := c.restore(); err == nil {
				t.Fatal("外部编辑必须阻止整组恢复")
			}
			if value, err := os.ReadFile(env); err != nil || string(value) != "candidate" {
				t.Fatal("在核对全组前改写了环境文件")
			}
			if value, err := os.ReadFile(file); err != nil || string(value) != "manual" {
				t.Fatal("外部编辑丢失")
			}
			continue
		}
		if err := c.restore(); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(env); err != nil || info.Size() != 0 || info.Mode().Perm() != 0640 {
			t.Fatal("空文件或原权限未恢复", err)
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("未清理本次首次生成的文件", err)
		}
		if err := c.restore(); err == nil {
			t.Fatal("禁止重放恢复操作")
		}
	}
}

// TestConfigTargetOwnership 接收 t（*testing.T，测试上下文），无返回值。双重归属漏判或正常共享子文件被误拒时失败。
func TestConfigTargetOwnership(t *testing.T) {
	files := []deploymodel.ConfigFile{{Path: "conf/site.conf"}}
	rules := []deploymodel.SharedPathRule{{Path: "conf", Mode: deploymodel.SharedModeSeedOnce}}
	if err := validateConfigTargets(files, rules, SharedSyncOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := validateConfigTargets(files, rules, SharedSyncOptions{ReinitPaths: []string{"conf"}}); err == nil {
		t.Fatal("不能同时重置父目录和写子文件")
	}
	rules[0].Mode = deploymodel.SharedModeProtectedConfig
	if err := validateConfigTargets(files, rules, SharedSyncOptions{}); err == nil {
		t.Fatal("内联文件不能绕过保护")
	}
	if err := validateConfigTargets([]deploymodel.ConfigFile{{Path: "./.env"}}, nil, SharedSyncOptions{}); err == nil {
		t.Fatal("环境文件不能重复写入")
	}
}
