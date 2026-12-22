package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/store"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	modprojects "github.com/tp-life/dashbord/modules/projects"
)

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

	// Builtin init scripts seeded
	scripts, err := st.DeployStore().ListInitScripts()
	if err != nil || len(scripts) < 5 {
		t.Fatalf("expected >=5 builtin init scripts, got %d (err=%v)", len(scripts), err)
	}

	// Host CRUD + encrypted secret fallback
	h, err := st.DeployStore().CreateHost(hostmodel.HostInput{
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
	h, err = st.DeployStore().UpdateHostProbe(h.ID, "Ubuntu 24.04", "amd64", "2026-11-20 08:00:00", "up 7 days", 12, 34, 45, hostmodel.InstalledTools{Caddy: true}, "online", "")
	if err != nil {
		t.Fatalf("probe 1: %v", err)
	}
	if h.RebootedRecently {
		t.Fatalf("first probe should not flag reboot")
	}
	h, err = st.DeployStore().UpdateHostProbe(h.ID, "Ubuntu 24.04", "amd64", "2026-11-27 21:00:00", "up 5 minutes", 10, 20, 45, hostmodel.InstalledTools{Caddy: true}, "online", "")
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

	d, err := st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID: p.ID,
		HostID:    h.ID,
		AutoStart: true,
		EnvVars:   []modprojects.EnvVar{{Key: "PORT", Value: "8080"}},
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

	// Create 2-hop jump chain: bastion -> mid -> private
	bastion, err := st.DeployStore().CreateHost(hostmodel.HostInput{
		Name: "Bastion", Host: "1.2.3.4", Port: 22, Username: "ubuntu", AuthType: "password", Password: "p1",
	})
	if err != nil {
		t.Fatal(err)
	}
	mid, err := st.DeployStore().CreateHost(hostmodel.HostInput{
		Name: "MidJump", Host: "10.0.0.2", Port: 22, Username: "ubuntu", AuthType: "password", Password: "p2", JumpHostID: bastion.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	priv, err := st.DeployStore().CreateHost(hostmodel.HostInput{
		Name: "PrivateDB", Host: "10.0.1.9", Port: 22, Username: "ubuntu", AuthType: "password", Password: "p3", JumpHostID: mid.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if priv.JumpHostName != "MidJump" || len(priv.JumpChain) != 2 || priv.JumpChain[0].ID != bastion.ID || priv.JumpChain[1].ID != mid.ID {
		t.Fatalf("expected 2-hop chain [Bastion, MidJump], got name=%q chain=%+v", priv.JumpHostName, priv.JumpChain)
	}

	// Cycle detection: bastion -> priv must fail
	if _, err := st.DeployStore().UpdateHost(bastion.ID, hostmodel.HostInput{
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

	d1, err := st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID:    proj.ID,
		HostID:       priv.ID,
		InstanceName: "node-1",
		EnvVars:      []modprojects.EnvVar{{Key: "PORT", Value: "8081"}},
	})
	if err != nil {
		t.Fatalf("CreateDeployment node-1: %v", err)
	}
	d2, err := st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID:    proj.ID,
		HostID:       priv.ID,
		InstanceName: "node-2",
		EnvVars:      []modprojects.EnvVar{{Key: "PORT", Value: "8082"}},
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

	merged := hostmodel.MergeEnvVars(proj.DefaultEnvVars, d1.EnvVars)
	if len(merged) != 2 || merged[0].Key != "APP_ENV" || merged[0].Value != "prod" || merged[1].Key != "PORT" || merged[1].Value != "8081" {
		t.Fatalf("unexpected merged env vars: %+v", merged)
	}

	// Verify sensitive env vars & caddy basic auth password are encrypted on disk in SQLite (never stored plaintext)
	_, err = st.DeployStore().UpdateDeployment(d1.ID, hostmodel.Deployment{
		InstanceName: d1.InstanceName,
		RemoteDir:    d1.RemoteDir,
		ProcessMode:  d1.ProcessMode,
		ServiceName:  d1.ServiceName,
		EnvVars:      []modprojects.EnvVar{{Key: "DB_PASSWORD", Value: "ultra-secret-db-pass-999"}},
		ConfigFiles:  []hostmodel.ConfigFile{{Path: "secret.yaml", Content: "jwt_key: hidden-jwt-token-888"}},
		CaddyConfig:  hostmodel.CaddyConfig{BasicAuthUser: "admin", BasicAuthPass: "plain-caddy-pass-777"},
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
