package store

import (
	"path/filepath"
	"testing"

	modprojects "github.com/tp-life/dashbord/modules/projects"
	"github.com/tp-life/workbench/crypto"
)

func openGitAccountsTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestGitAccountsCRUDAndEncryption(t *testing.T) {
	st := openGitAccountsTestStore(t)

	// Invalid provider
	if _, err := st.CreateGitAccount(GitAccountInput{Name: "Bad", Provider: "bitbucket", BaseURL: "https://bitbucket.org"}); err == nil {
		t.Fatal("expected error for unsupported provider")
	}
	// Missing base_url for gitlab
	if _, err := st.CreateGitAccount(GitAccountInput{Name: "Corp", Provider: GitProviderGitLab}); err == nil {
		t.Fatal("expected error for missing gitlab base_url")
	}

	// Default base_url for github
	gh, err := st.CreateGitAccount(GitAccountInput{
		Name:            "Work GitHub",
		Provider:        GitProviderGitHub,
		Username:        "octocat",
		Token:           "ghp_secret_token_123",
		DefaultProtocol: "ssh",
		ViaProxy:        true,
	})
	if err != nil {
		t.Fatalf("CreateGitAccount github: %v", err)
	}
	if gh.BaseURL != "https://github.com" {
		t.Fatalf("BaseURL = %q, want https://github.com", gh.BaseURL)
	}
	if !gh.HasToken || gh.Token != "ghp_secret_token_123" || !gh.ViaProxy || gh.DefaultProtocol != "ssh" {
		t.Fatalf("unexpected github account: %+v", gh)
	}

	// Verify token_enc is actually encrypted in SQLite (never plaintext)
	var rawEnc string
	if err := st.db.QueryRow(`SELECT token_enc FROM git_accounts WHERE id=?`, gh.ID).Scan(&rawEnc); err != nil {
		t.Fatalf("select token_enc: %v", err)
	}
	if rawEnc == "" || rawEnc == "ghp_secret_token_123" {
		t.Fatalf("token_enc should be encrypted, got %q", rawEnc)
	}

	// Update keeping existing token
	upd, err := st.UpdateGitAccount(gh.ID, GitAccountInput{
		Name:            "Work GitHub Updated",
		Provider:        GitProviderGitHub,
		BaseURL:         "https://github.com/",
		DefaultProtocol: "https",
		ViaProxy:        false,
	})
	if err != nil {
		t.Fatalf("UpdateGitAccount: %v", err)
	}
	if upd.Token != "ghp_secret_token_123" || !upd.HasToken || upd.Username != "octocat" {
		t.Fatalf("expected token & username preserved, got %+v", upd)
	}
	if upd.BaseURL != "https://github.com" || upd.DefaultProtocol != "https" || upd.ViaProxy {
		t.Fatalf("unexpected updated fields: %+v", upd)
	}

	// Link project to account, then delete account -> project.git_account_id cleared
	ps := st.ProjectsStore()
	proj, err := ps.CreateProject(modprojects.Project{Name: "demo", Kind: modprojects.ProjectKindCode, GitAccountID: gh.ID})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if proj.GitAccountID != gh.ID {
		t.Fatalf("project.GitAccountID = %q, want %q", proj.GitAccountID, gh.ID)
	}

	// BindProjectLocal
	bound, err := ps.BindProjectLocal(proj.ID, "/tmp/demo", "binary", "go build ./...")
	if err != nil {
		t.Fatalf("BindProjectLocal: %v", err)
	}
	if bound.LocalDir != "/tmp/demo" || bound.BuildCommand != "go build ./..." {
		t.Fatalf("unexpected bound project: %+v", bound)
	}

	if err := st.DeleteGitAccount(gh.ID); err != nil {
		t.Fatalf("DeleteGitAccount: %v", err)
	}
	after, err := ps.GetProject(proj.ID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if after.GitAccountID != "" {
		t.Fatalf("expected project git_account_id cleared on account delete, got %q", after.GitAccountID)
	}
}
