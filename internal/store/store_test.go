// 宿主数据库与业务模块的启动顺序、历史配置及持久化往返场景。
package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/store"
	deploymodel "dashbord/modules/deploy/model"
	deploystore "dashbord/modules/deploy/store"
	modprojects "dashbord/modules/projects"
)

// migrateTestProjects 根据 t（*testing.T）和 st（*store.Store，隔离宿主库）完成项目装配。
// 无返回值，建库或升级错误立即终止测试，关闭后再打开同一文件会保留迁移版本。
func migrateTestProjects(t *testing.T, st *store.Store) {
	t.Helper()
	// 临时宿主没有运行模块注册。串行执行所有者的版本迁移，每个版本的事务由内核管理。
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", (&modprojects.Module{}).Migrations()); err != nil {
		t.Fatal(err)
	}
	// 模拟项目注册的密文升级。只在所有者启动后执行，不能依靠宿主建库隐式处理。
	if err := modprojects.RepairLegacyConfig(wb.DB(), wb.Cipher()); err != nil {
		t.Fatal(err)
	}
	// 只有明确装配项目的夹具才能解析发布配置。使用同一只读能力核对调用者，不在宿主伪造投影。
	b := broker.New(nil, nil)
	if err := st.ProjectsStore().ProvideDeploymentReader(b); err != nil {
		t.Fatal(err)
	}
	st.SetModuleBroker(b)
}

// TestStoreCRUDAndRebootDetection 接收 t（*testing.T）核对主机持久化与重启识别，无返回值，数据异常则失败。
func TestStoreCRUDAndRebootDetection(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	migrateTestProjects(t, st)

	// 仅注册项目时旧表仍在，不能因此写入机器脚本。单次只读查询不需要锁或事务。
	ds := st.DeployStore()
	if scripts, err := ds.ListInitScripts(); err != nil || len(scripts) != 0 {
		t.Fatalf("部署注册前出现内置脚本或读取失败 %v", err)
	}
	// 模拟部署注册的迁移和初始化顺序。每一步都由所有者控制事务，启动期间没有并发请求。
	if err := ds.WB().MigrateModule("deploy", deploystore.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := ds.PrepareDeploymentData(); err != nil {
		t.Fatal(err)
	}
	scripts, err := ds.ListInitScripts()
	if err != nil || len(scripts) < 5 {
		t.Fatalf("expected >=5 builtin init scripts, got %d (err=%v)", len(scripts), err)
	}

	// Host CRUD + encrypted secret fallback
	h, err := st.DeployStore().CreateHost(deploymodel.HostInput{
		Name:              "Ubuntu Prod 1",
		Host:              "10.0.0.10",
		Port:              22,
		Username:          "ubuntu",
		AuthType:          "password",
		Password:          "ssh-secret",
		UseSSHPassForSudo: true,
	})
	if err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if h.EffectiveSudoPassword() != "ssh-secret" {
		t.Fatalf("expected sudo password fallback to ssh password, got %q", h.EffectiveSudoPassword())
	}

	// Reboot detection when boot time changes
	h, err = st.DeployStore().UpdateHostProbe(h.ID, "Ubuntu 24.04", "amd64", "2026-11-20 08:00:00", "up 7 days", 12, 34, 45, deploymodel.InstalledTools{Caddy: true}, "online", "")
	if err != nil {
		t.Fatalf("probe 1: %v", err)
	}
	if h.RebootedRecently {
		t.Fatalf("first probe should not flag reboot")
	}
	h, err = st.DeployStore().UpdateHostProbe(h.ID, "Ubuntu 24.04", "amd64", "2026-11-27 21:00:00", "up 5 minutes", 10, 20, 45, deploymodel.InstalledTools{Caddy: true}, "online", "")
	if err != nil {
		t.Fatalf("probe 2: %v", err)
	}
	if !h.RebootedRecently {
		t.Fatalf("expected rebooted_recently=true after boot_time change")
	}

	// Project + Deployment + Artifact
	p, err := st.ProjectsStore().CreateProject(modprojects.Project{
		Name:        "Order API",
		ServiceType: "binary",
		LocalDir:    "/tmp/order-api",
		ArtifactMappings: []modprojects.ArtifactMapping{
			{Source: "dist/server", Target: "server", Executable: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if p.Slug != "order-api" {
		t.Fatalf("unexpected slug: %s", p.Slug)
	}

	d, err := st.DeployStore().CreateDeployment(deploymodel.Deployment{
		ProjectID: p.ID,
		HostID:    h.ID,
		AutoStart: true,
		EnvVars:   []deploymodel.EnvVar{{Key: "PORT", Value: "8080"}},
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	if d.ServiceName != "dashbord-order-api" || d.RunUser != "ubuntu" {
		t.Fatalf("unexpected deployment defaults: %+v", d)
	}
}

func TestJumpHostChainValidationAndMultiInstance(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	migrateTestProjects(t, st)

	// 多实例写入依赖部署的待登记表，临时宿主需在写入前完成所有者迁移。
	if err := st.DeployStore().WB().MigrateModule("deploy", deploystore.Migrations()); err != nil {
		t.Fatal(err)
	}
	// 两级跳板依次创建，下面检查链路中的失效引用和环。
	bastion, err := st.DeployStore().CreateHost(deploymodel.HostInput{
		Name: "Bastion", Host: "1.2.3.4", Port: 22, Username: "ubuntu", AuthType: "password", Password: "p1",
	})
	if err != nil {
		t.Fatal(err)
	}
	mid, err := st.DeployStore().CreateHost(deploymodel.HostInput{
		Name: "MidJump", Host: "10.0.0.2", Port: 22, Username: "ubuntu", AuthType: "password", Password: "p2", JumpHostID: bastion.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	priv, err := st.DeployStore().CreateHost(deploymodel.HostInput{
		Name: "PrivateDB", Host: "10.0.1.9", Port: 22, Username: "ubuntu", AuthType: "password", Password: "p3", JumpHostID: mid.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if priv.JumpHostName != "MidJump" || len(priv.JumpChain) != 2 || priv.JumpChain[0].ID != bastion.ID || priv.JumpChain[1].ID != mid.ID {
		t.Fatalf("expected 2-hop chain [Bastion, MidJump], got name=%q chain=%+v", priv.JumpHostName, priv.JumpChain)
	}

	// Cycle detection: bastion -> priv must fail
	if _, err := st.DeployStore().UpdateHost(bastion.ID, deploymodel.HostInput{
		Name: "Bastion", Host: "1.2.3.4", Port: 22, Username: "ubuntu", AuthType: "password", JumpHostID: priv.ID,
	}); err == nil {
		t.Fatalf("expected cycle error when setting bastion jump_host_id to priv")
	}

	// Cannot delete host still used as jump host
	if err := st.DeployStore().DeleteHost(mid.ID); err == nil {
		t.Fatalf("expected error deleting jump host still referenced by PrivateDB")
	}

	// Project with DefaultEnvVars + DockerConfig + multiple instances on SAME host
	proj, err := st.ProjectsStore().CreateProject(modprojects.Project{
		Name:        "Worker Service",
		ServiceType: "docker",
		LocalDir:    dir,
		DefaultEnvVars: []modprojects.EnvVar{
			{Key: "APP_ENV", Value: "prod"},
			{Key: "PORT", Value: "8080"},
		},
		DefaultDockerConfig: modprojects.DockerConfig{
			DeployMode: "dockerfile",
			Dockerfile: "Dockerfile",
			Ports:      []string{"127.0.0.1:8080:8080"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	d1, err := st.DeployStore().CreateDeployment(deploymodel.Deployment{
		ProjectID:    proj.ID,
		HostID:       priv.ID,
		InstanceName: "node-1",
		EnvVars:      []deploymodel.EnvVar{{Key: "PORT", Value: "8081"}},
	})
	if err != nil {
		t.Fatalf("CreateDeployment node-1: %v", err)
	}
	d2, err := st.DeployStore().CreateDeployment(deploymodel.Deployment{
		ProjectID:    proj.ID,
		HostID:       priv.ID,
		InstanceName: "node-2",
		EnvVars:      []deploymodel.EnvVar{{Key: "PORT", Value: "8082"}},
	})
	if err != nil {
		t.Fatalf("CreateDeployment node-2 on same host should succeed: %v", err)
	}
	if d1.ServiceName == d2.ServiceName || d1.RemoteDir == d2.RemoteDir || d1.CaddyKey() == d2.CaddyKey() {
		t.Fatalf("expected distinct instance identifiers: d1=%+v d2=%+v", d1, d2)
	}
	if d1.ProcessMode != "docker" || d1.DockerConfig.DeployMode != "dockerfile" {
		t.Fatalf("expected docker inheritance: %+v", d1)
	}

	// 部署通过受权投影取得默认值，项目源记录的结构不能直接传给部署逻辑。
	view, err := st.DeployRecords().GetProject(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	merged := deploymodel.MergeEnvVars(view.DefaultEnvVars, d1.EnvVars)
	if len(merged) != 2 || merged[0].Key != "APP_ENV" || merged[0].Value != "prod" || merged[1].Key != "PORT" || merged[1].Value != "8081" {
		t.Fatalf("unexpected merged env vars: %+v", merged)
	}

	// Verify sensitive env vars & caddy basic auth password are encrypted on disk in SQLite (never stored plaintext)
	_, err = st.DeployStore().UpdateDeployment(d1.ID, deploymodel.Deployment{
		InstanceName: d1.InstanceName,
		RemoteDir:    d1.RemoteDir,
		ProcessMode:  d1.ProcessMode,
		ServiceName:  d1.ServiceName,
		EnvVars:      []deploymodel.EnvVar{{Key: "DB_PASSWORD", Value: "ultra-secret-db-pass-999"}},
		ConfigFiles:  []deploymodel.ConfigFile{{Path: "secret.yaml", Content: "jwt_key: hidden-jwt-token-888"}},
		CaddyConfig:  deploymodel.CaddyConfig{BasicAuthUser: "admin", BasicAuthPass: "plain-caddy-pass-777"},
	})
	if err != nil {
		t.Fatalf("UpdateDeployment with secrets: %v", err)
	}
	rawDBBytes, err := os.ReadFile(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	walBytes, _ := os.ReadFile(filepath.Join(dir, "test.db-wal"))
	combinedRaw := string(rawDBBytes) + string(walBytes)
	for _, secret := range []string{"ultra-secret-db-pass-999", "hidden-jwt-token-888", "plain-caddy-pass-777"} {
		if strings.Contains(combinedRaw, secret) {
			t.Fatalf("secret %q was stored in plaintext in SQLite file!", secret)
		}
	}
	reloaded, err := st.DeployStore().GetDeployment(d1.ID)
	if err != nil || len(reloaded.EnvVars) != 1 || reloaded.EnvVars[0].Value != "ultra-secret-db-pass-999" {
		t.Fatalf("expected decrypted env var on reload, got %+v (err=%v)", reloaded, err)
	}
}

// TestProjectEnvVarsSurviveRestartAndRecoverLegacyEncryption 接收 t（*testing.T），无返回值。
// 检查项目注册后能读取历次重启的环境配置，修复失败、密文叠加或意外出站均终止测试。
func TestProjectEnvVarsSurviveRestartAndRecoverLegacyEncryption(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}

	st, err := store.Open(dbPath, cipher)
	if err != nil {
		t.Fatalf("store.Open 1: %v", err)
	}

	migrateTestProjects(t, st)
	wantEnv := []modprojects.EnvVar{
		{Key: "APP_ENV", Value: "prod"},
		{Key: "JWT_SECRET", Value: "s3cr3t-value"},
	}
	wantScripts := []modprojects.ProjectScript{
		{Name: "deploy", Command: "make deploy", Env: []modprojects.EnvVar{{Key: "DEPLOY_TOKEN", Value: "tok-1"}}},
	}

	p, err := st.ProjectsStore().CreateProject(modprojects.Project{
		Name:           "My App",
		ServiceType:    "binary",
		DefaultEnvVars: wantEnv,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := st.ProjectsStore().SetProjectScripts(p.ID, wantScripts); err != nil {
		t.Fatalf("SetProjectScripts: %v", err)
	}
	_ = st.Close()

	// 重复装配项目时，已经规范化的配置不得被二次加密。
	for i := 0; i < 2; i++ {
		st, err = store.Open(dbPath, cipher)
		if err != nil {
			t.Fatalf("store.Open restart %d: %v", i+1, err)
		}
		migrateTestProjects(t, st)
		got, err := st.ProjectsStore().GetProject(p.ID)
		if err != nil {
			t.Fatalf("GetProject restart %d: %v", i+1, err)
		}
		if len(got.DefaultEnvVars) != len(wantEnv) || got.DefaultEnvVars[0] != wantEnv[0] || got.DefaultEnvVars[1] != wantEnv[1] {
			t.Fatalf("restart %d lost DefaultEnvVars: got=%+v want=%+v", i+1, got.DefaultEnvVars, wantEnv)
		}
		gotScripts, err := st.ProjectsStore().GetProjectScripts(p.ID)
		if err != nil || len(gotScripts) != 1 || len(gotScripts[0].Env) != 1 || gotScripts[0].Env[0].Value != "tok-1" {
			t.Fatalf("restart %d lost scripts env: got=%+v err=%v", i+1, gotScripts, err)
		}
		_ = st.Close()
	}

	// 在隔离的单连接库注入历史前缀和双层密文。两条样本彼此独立，不需要额外的跨行事务。
	st, err = store.Open(dbPath, cipher)
	if err != nil {
		t.Fatal(err)
	}
	pLegacy, err := st.ProjectsStore().CreateProject(modprojects.Project{Name: "Legacy Prefix", ServiceType: "binary"})
	if err != nil {
		t.Fatal(err)
	}
	pDouble, err := st.ProjectsStore().CreateProject(modprojects.Project{Name: "Double Encrypted", ServiceType: "binary"})
	if err != nil {
		t.Fatal(err)
	}
	envCT, err := cipher.Encrypt(`[{"key":"FOO","value":"bar"}]`)
	if err != nil {
		t.Fatal(err)
	}
	scriptsCT, err := cipher.Encrypt(`[{"name":"run","command":"./app","env":[{"key":"RUN_KEY","value":"run-val"}]}]`)
	if err != nil {
		t.Fatal(err)
	}
	doubleEnvCT, err := cipher.Encrypt("enc:" + envCT)
	if err != nil {
		t.Fatal(err)
	}
	doubleScriptsCT, err := cipher.Encrypt("enc:" + scriptsCT)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ProjectsStore().DB().Exec(`UPDATE projects_items SET default_env_vars_json=?, scripts_json=? WHERE id=?`,
		"enc:"+envCT, "enc:"+scriptsCT, pLegacy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ProjectsStore().DB().Exec(`UPDATE projects_items SET default_env_vars_json=?, scripts_json=? WHERE id=?`,
		"enc:v1:"+doubleEnvCT, "enc:v1:"+doubleScriptsCT, pDouble.ID); err != nil {
		t.Fatal(err)
	}
	_ = st.ClearOutbox("projects")
	_ = st.Close()

	// 宿主打开后仍保留旧值。只有装配项目才会修复，修复不能生成出站登记。
	st, err = store.Open(dbPath, cipher)
	if err != nil {
		t.Fatalf("store.Open repair: %v", err)
	}
	defer st.Close()
	var before string
	if err := st.ProjectsStore().DB().QueryRow(`SELECT default_env_vars_json FROM projects_items WHERE id=?`, pLegacy.ID).Scan(&before); err != nil || before != "enc:"+envCT {
		t.Fatalf("项目注册前历史密文发生变化或读取异常 %v", err)
	}
	migrateTestProjects(t, st)

	for _, tc := range []struct {
		label string
		id    string
	}{
		{"legacy_enc_prefix", pLegacy.ID},
		{"double_encrypted", pDouble.ID},
	} {
		got, err := st.ProjectsStore().GetProject(tc.id)
		if err != nil {
			t.Fatalf("%s GetProject: %v", tc.label, err)
		}
		if len(got.DefaultEnvVars) != 1 || got.DefaultEnvVars[0].Key != "FOO" || got.DefaultEnvVars[0].Value != "bar" {
			t.Fatalf("%s failed to recover DefaultEnvVars: %+v", tc.label, got.DefaultEnvVars)
		}
		gotScripts, err := st.ProjectsStore().GetProjectScripts(tc.id)
		if err != nil || len(gotScripts) != 1 || len(gotScripts[0].Env) != 1 || gotScripts[0].Env[0].Value != "run-val" {
			t.Fatalf("%s failed to recover scripts: %+v (err=%v)", tc.label, gotScripts, err)
		}
		// 单键查询核对底层存储格式，避免兼容读取掩盖重复加密。
		var rawEnv, rawScripts string
		if err := st.ProjectsStore().DB().QueryRow(`SELECT default_env_vars_json, scripts_json FROM projects_items WHERE id=?`, tc.id).Scan(&rawEnv, &rawScripts); err != nil {
			t.Fatal(err)
		}
		for _, col := range []string{rawEnv, rawScripts} {
			if !strings.HasPrefix(col, "enc:v1:") {
				t.Fatalf("%s expected canonical enc:v1: prefix after repair, got %q", tc.label, col)
			}
			plain, err := cipher.Decrypt(strings.TrimPrefix(col, "enc:v1:"))
			if err != nil || !strings.HasPrefix(plain, "[") {
				t.Fatalf("%s expected single-layer encrypted JSON after repair, got plain=%q err=%v", tc.label, plain, err)
			}
		}
	}

	if pending, err := st.PendingOutboxCount("projects"); err != nil || pending != 0 {
		t.Fatalf("encryption repair migration must not emit sync outbox entries, got pending=%d err=%v", pending, err)
	}
}
