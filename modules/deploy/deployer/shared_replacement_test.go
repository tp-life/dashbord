// 用隔离的临时目录复现目标机共享文件替换与目录重置，所有路径均由当前测试独占，不访问真实服务。
package deployer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// sharedFixture 接收 t（*testing.T，测试上下文）和 remote（bool，是否经过模拟远端入口）。
// 返回私有配置现场，初始化或清理失败时报告测试错误。只使用当前用户权限运行目标脚本。
func sharedFixture(t *testing.T, remote bool) *configCheckpoint {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "shared"), 0700); err != nil {
		t.Fatal(err)
	}
	local := sshkit.NewLocalClient(&model.Host{ID: model.LocalHostID})
	var target sshkit.Target = local
	if remote {
		target = &fakeRemoteTarget{LocalClient: local}
	}
	c, err := startConfigCheckpoint(target, root)
	if err != nil {
		t.Fatal(err)
	}
	// 清理回调无参数和返回值。失败用例也要清理独立于测试目录的私有副本，清理错误报告给测试。
	t.Cleanup(func() {
		if err := c.cleanup(); err != nil {
			t.Error(err)
		}
	})
	return c
}

// TestSharedFileRecovery 接收 t（*testing.T，测试上下文），无返回值。
// 备份冲突、外部编辑、原件恢复三种结果在本机与远端必须一致，失败消息不得携带文件名或内容。
func TestSharedFileRecovery(t *testing.T) {
	for _, remote := range []bool{false, true} {
		for _, scenario := range []string{"backup", "drift", "restore"} {
			c := sharedFixture(t, remote)
			const name = "conf/private site's.yaml"
			dest := filepath.Join(c.root, "shared", name)
			src := filepath.Join(c.root, "releases", "v2", name)
			mustWriteFile(t, dest, "original")
			mustWriteFile(t, src, "candidate")
			if scenario == "backup" {
				if err := os.Symlink(src, dest+".bak"); err != nil {
					t.Fatal(err)
				}
			}
			err := c.replaceShared("v2", name, false)
			if scenario == "backup" {
				if err == nil || strings.Contains(err.Error(), "private") {
					t.Fatal("备份路径为链接时仍允许覆盖或泄露了路径")
				}
				assertFileContent(t, dest, "original")
				assertFileContent(t, src, "candidate")
				continue
			}
			if err != nil || !c.sharedFileAttempted {
				t.Fatal("未登记共享文件替换", err)
			}
			assertFileContent(t, dest+".bak", "original")
			assertFileContent(t, dest, "candidate")
			if scenario == "drift" {
				mustWriteFile(t, dest, "manual")
				if err := c.restore(); err == nil {
					t.Fatal("共享文件已经被人工编辑，不能自动恢复")
				}
				assertFileContent(t, dest, "manual")
				continue
			}
			if err := c.restore(); err != nil {
				t.Fatal(err)
			}
			assertFileContent(t, dest, "original")
			assertFileContent(t, src, "original")
		}
	}
}

// TestSharedDirectoryReset 接收 t（*testing.T，测试上下文），无返回值。
// 旧备份不能被删除，重置失败不得移动当前数据，配置补偿不能抹掉重置后新写入的业务文件。
func TestSharedDirectoryReset(t *testing.T) {
	for _, blocked := range []bool{true, false} {
		c := sharedFixture(t, true)
		dest := filepath.Join(c.root, "shared", "data")
		src := filepath.Join(c.root, "releases", "v2", "data")
		mustWriteFile(t, filepath.Join(dest, "old"), "previous")
		mustWriteFile(t, filepath.Join(src, "seed"), "seed")
		if blocked {
			mustWriteFile(t, dest+".bak", "reserved")
			if err := c.replaceShared("v2", "data", true); err == nil {
				t.Fatal("已有普通备份文件时仍允许目录覆盖")
			}
			assertFileContent(t, dest+".bak", "reserved")
			assertFileContent(t, filepath.Join(dest, "old"), "previous")
			continue
		}
		mustWriteFile(t, filepath.Join(dest+".bak", "older"), "archive")
		if err := c.replaceShared("v2", "data", true); err != nil || !c.directoryAttempted {
			t.Fatal("目录重置未登记", err)
		}
		prior, err := filepath.Glob(dest + ".bak-*/older")
		if err != nil || len(prior) != 1 {
			t.Fatal("原有目录备份丢失", err)
		}
		assertFileContent(t, prior[0], "archive")
		assertFileContent(t, filepath.Join(dest+".bak", "old"), "previous")
		if _, err := os.Stat(filepath.Join(dest, "old")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("旧内容混入新目录", err)
		}
		mustWriteFile(t, filepath.Join(src, "runtime"), "live")
		if err := c.restore(); err != nil {
			t.Fatal(err)
		}
		assertFileContent(t, filepath.Join(dest, "runtime"), "live")
	}
}

// TestReleaseLinkConflict 接收 t（*testing.T，测试上下文），无返回值。
// 模拟 Compose 发布目录中存在同名目录。若链接错误被吞掉或原环境文件无法恢复，立即失败。
func TestReleaseLinkConflict(t *testing.T) {
	c := sharedFixture(t, false)
	env := filepath.Join(c.root, "shared", ".env")
	mustWriteFile(t, env, "old")
	if err := os.MkdirAll(filepath.Join(c.root, "releases", "v2", ".env"), 0700); err != nil {
		t.Fatal(err)
	}
	d := &deploymodel.Deployment{RemoteDir: c.root, ProcessMode: "docker"}
	d.DockerConfig.DeployMode = "compose"
	if err := (&Engine{}).syncSharedConfigs(c.client, c, &records.Project{}, d, "v2", true, SharedSyncOptions{}, nil); err == nil {
		t.Fatal("同名目录不能视为链接已建立")
	}
	if err := c.restore(); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, env, "old")
}

// TestSharedBackupConflicts 接收 t（*testing.T，配置预检上下文），无返回值。
// 自动备份位置不得覆盖已声明的其他文件或嵌套挂载，任一冲突被放行时失败。
func TestSharedBackupConflicts(t *testing.T) {
	rules := []deploymodel.SharedPathRule{{Path: "config.yaml", Mode: deploymodel.SharedModeProtectedConfig}}
	opts := SharedSyncOptions{OverrideConfigs: []string{"config.yaml"}}
	if err := validateConfigTargets([]deploymodel.ConfigFile{{Path: "config.yaml.bak"}}, rules, opts); err == nil {
		t.Fatal("备份不应覆盖内联配置")
	}
	rules = append(rules, deploymodel.SharedPathRule{Path: "config.yaml.bak/nested", Mode: deploymodel.SharedModeSeedOnce})
	if err := validateConfigTargets(nil, rules, opts); err == nil {
		t.Fatal("备份不应覆盖其他共享挂载")
	}
}
