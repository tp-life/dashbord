// 项目脚本双设备回归。通过项目公开接口读写，主机不解析模块密文。
package adapters_test

import (
	"testing"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectScriptIdentitySync 接收 t（*testing.T，管理两台独立设备），无返回值。
// 关闭凭据同步时改名丢失变量、同名重建继承变量、身份漂移或收敛后再次上传均失败。
func TestProjectScriptIdentitySync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	// device 接收 name（设备名），返回仅开启项目同步的测试设备，读写设置失败时终止。
	device := func(name string) *testDevice {
		d := newProjectsTestDevice(t, be, name, map[string]bool{store.SyncModProjects: true})
		d.eng.UseDatasetBackend(be)
		d.eng.Register(modprojects.NewWithStore(d.st.ProjectsStore()).SyncAdapter())
		cfg, err := d.st.GetSyncSettings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.SyncCredentials = false
		if _, err = d.st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
		return d
	}
	// run 按序同步 devices（设备列表），无返回值，传输失败或模块报错时终止。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			report, err := d.eng.RunSync(t.Context(), []string{store.SyncModProjects})
			if err != nil {
				t.Fatal(err)
			}
			if report.Error != "" {
				t.Fatal(report.Error)
			}
		}
	}
	a, b := device("甲"), device("乙")
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "自定义命令"})
	if err != nil {
		t.Fatal(err)
	}
	// save 接收 d（目标设备）和 items（完整命令列表），返回写入后身份，保存失败时终止。
	save := func(d *testDevice, items ...modprojects.ProjectScript) []modprojects.ProjectScript {
		t.Helper()
		out, err := d.st.ProjectsStore().SetProjectScripts(p.ID, items)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// read 无参数，返回乙端收到的唯一命令，读取失败或数量不符时终止。
	read := func() modprojects.ProjectScript {
		t.Helper()
		items, err := b.st.ProjectsStore().GetProjectScripts(p.ID)
		if err != nil || len(items) != 1 {
			t.Fatal("乙端缺少命令", err)
		}
		return items[0]
	}
	first := save(a, modprojects.ProjectScript{Name: "构建", Command: "make", Env: []modprojects.EnvVar{{Key: "MODE", Value: "A"}}})[0]
	run(a, b)
	local := read()
	if local.ID == "" || local.ID != first.ID || len(local.Env) != 0 {
		t.Fatal("命令身份或凭据范围错误")
	}
	local.Env = []modprojects.EnvVar{{Key: "MODE", Value: "B"}}
	save(b, local)
	run(b, a)
	first.Name = "发布"
	save(a, first)
	run(a, b)
	local = read()
	if local.Name != first.Name || local.ID != first.ID || len(local.Env) != 1 || local.Env[0].Value != "B" {
		t.Fatal("改名后未按身份保留本机变量")
	}
	// 删除与新增之间不进行同步，使乙端直接从旧命令切换到同名新命令。
	save(a)
	next := save(a, modprojects.ProjectScript{Name: first.Name, Command: "make"})[0]
	run(a, b)
	if got := read(); got.ID == first.ID || got.ID != next.ID || len(got.Env) != 0 {
		t.Fatal("同名新命令继承了旧命令身份或凭据")
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("收敛后重复上传 %d 字节", be.UploadedBytes)
	}
}
