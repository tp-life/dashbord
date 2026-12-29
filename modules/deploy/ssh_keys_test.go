package deploy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"golang.org/x/crypto/ssh"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/deploytest"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
)

func TestSSHKeysCRUDAndSecretRedaction(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := deploytest.OpenE(t, filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv := NewServer(st, &deployer.Engine{Store: st, ArtifactsDir: dir})
	r := chi.NewRouter()
	srv.Mount(r)

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "vault-test")
	if err != nil {
		t.Fatal(err)
	}
	pemText := string(pem.EncodeToMemory(block))

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Create managed SSH key -> private key MUST NOT appear in JSON response!
	rec := doReq(http.MethodPost, "/deploy/ssh-keys", map[string]any{
		"name":        "Prod Shared Key",
		"private_key": pemText,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /deploy/ssh-keys: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("private key leaked in POST response: %s", rec.Body.String())
	}
	var created model.SSHKey
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID == "" || !strings.HasPrefix(created.Fingerprint, "SHA256:") || !created.HasPrivateKey {
		t.Fatalf("unexpected created ssh key: %+v", created)
	}

	// List must also redact private key.
	rec = doReq(http.MethodGet, "/deploy/ssh-keys", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("GET /deploy/ssh-keys: %d %s", rec.Code, rec.Body.String())
	}

	// Bind a host to this managed key -> deleting the key while in use must be rejected!
	h, err := st.CreateHost(deploymodel.HostInput{
		Name: "Web-1", Host: "10.0.0.9", Port: 22, Username: "ubuntu",
		AuthType: "managed_key", SSHKeyID: created.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doReq(http.MethodDelete, "/deploy/ssh-keys/"+created.ID, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when deleting ssh key in use, got %d %s", rec.Code, rec.Body.String())
	}

	// Set local key_file override via API.
	rec = doReq(http.MethodPut, "/hosts/"+h.ID+"/local-key-path", map[string]string{"local_key_path": "~/.ssh/local_override"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `~/.ssh/local_override`) {
		t.Fatalf("PUT /hosts/{id}/local-key-path: %d %s", rec.Code, rec.Body.String())
	}

	// Delete host, then delete ssh key succeeds.
	if err := st.DeleteHost(h.ID); err != nil {
		t.Fatal(err)
	}
	rec = doReq(http.MethodDelete, "/deploy/ssh-keys/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /deploy/ssh-keys after host removal: %d %s", rec.Code, rec.Body.String())
	}
}
