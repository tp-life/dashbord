package projects

import (
	"encoding/json"
	"strings"
	"testing"

	"dashbord/modules/hostkit/sealjson"
)

func TestProjectEncryptedJSONCanonicalPrefixAndRecovery(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	cip := wb.Cipher()

	wantEnv := []EnvVar{
		{Key: "API_TOKEN", Value: "secret-123"},
		{Key: "DB_URL", Value: "postgres://u:p@localhost/db"},
	}
	wantScripts := []ProjectScript{
		{Name: "build", Command: "go build .", Env: []EnvVar{{Key: "CGO_ENABLED", Value: "0"}}},
	}

	p, err := st.CreateProject(Project{
		Name:           "Crypto Roundtrip",
		Slug:           "crypto-roundtrip",
		ServiceType:    "binary",
		DefaultEnvVars: wantEnv,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := st.SetProjectScripts(p.ID, wantScripts); err != nil {
		t.Fatalf("SetProjectScripts: %v", err)
	}

	// Stored values MUST use canonical "enc:v1:" prefix matching hostkit/sealjson and internal/store.
	var storedEnv, storedScripts string
	if err := st.DB().QueryRow(`SELECT default_env_vars_json, scripts_json FROM projects_items WHERE id=?`, p.ID).Scan(&storedEnv, &storedScripts); err != nil {
		t.Fatalf("query raw columns: %v", err)
	}
	if !strings.HasPrefix(storedEnv, sealjson.Prefix) {
		t.Fatalf("default_env_vars_json must use %q prefix, got %q", sealjson.Prefix, storedEnv)
	}
	if !strings.HasPrefix(storedScripts, sealjson.Prefix) {
		t.Fatalf("scripts_json must use %q prefix, got %q", sealjson.Prefix, storedScripts)
	}

	envJSONBytes, _ := json.Marshal(wantEnv)
	scriptsJSONBytes, _ := json.Marshal(wantScripts)
	envCT, err := cip.Encrypt(string(envJSONBytes))
	if err != nil {
		t.Fatal(err)
	}
	scriptsCT, err := cip.Encrypt(string(scriptsJSONBytes))
	if err != nil {
		t.Fatal(err)
	}
	doubleEnvCT, err := cip.Encrypt("enc:" + envCT)
	if err != nil {
		t.Fatal(err)
	}
	doubleScriptsCT, err := cip.Encrypt("enc:" + scriptsCT)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		envCol      string
		scriptsCol  string
	}{
		{name: "canonical_enc_v1", envCol: "enc:v1:" + envCT, scriptsCol: "enc:v1:" + scriptsCT},
		{name: "legacy_enc_prefix", envCol: "enc:" + envCT, scriptsCol: "enc:" + scriptsCT},
		{name: "double_encrypted_after_restart", envCol: "enc:v1:" + doubleEnvCT, scriptsCol: "enc:v1:" + doubleScriptsCT},
		{name: "plaintext_json", envCol: string(envJSONBytes), scriptsCol: string(scriptsJSONBytes)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := st.DB().Exec(`UPDATE projects_items SET default_env_vars_json=?, scripts_json=? WHERE id=?`, tc.envCol, tc.scriptsCol, p.ID); err != nil {
				t.Fatalf("seed row: %v", err)
			}
			gotProj, err := st.GetProject(p.ID)
			if err != nil {
				t.Fatalf("GetProject: %v", err)
			}
			if len(gotProj.DefaultEnvVars) != len(wantEnv) || gotProj.DefaultEnvVars[0] != wantEnv[0] || gotProj.DefaultEnvVars[1] != wantEnv[1] {
				t.Fatalf("GetProject DefaultEnvVars mismatch: got=%+v want=%+v", gotProj.DefaultEnvVars, wantEnv)
			}
			gotScripts, err := st.GetProjectScripts(p.ID)
			if err != nil {
				t.Fatalf("GetProjectScripts: %v", err)
			}
			if len(gotScripts) != 1 || gotScripts[0].Name != "build" || len(gotScripts[0].Env) != 1 || gotScripts[0].Env[0].Key != "CGO_ENABLED" {
				t.Fatalf("GetProjectScripts mismatch: got=%+v want=%+v", gotScripts, wantScripts)
			}
			gotSync, err := st.GetProjectForSync(p.ID)
			if err != nil {
				t.Fatalf("GetProjectForSync: %v", err)
			}
			if len(gotSync.DefaultEnvVars) != len(wantEnv) || len(gotSync.Scripts) != 1 {
				t.Fatalf("GetProjectForSync mismatch: env=%+v scripts=%+v", gotSync.DefaultEnvVars, gotSync.Scripts)
			}
		})
	}
}
