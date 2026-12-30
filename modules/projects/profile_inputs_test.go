// 本机输入和授权的往返用例。只使用临时数据库和仓库，不启动配置命令。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/script"
)

// TestProfileLocalConsent 接收 t（测试上下文），无返回值。核对密文归属、乐观并发、工作树隔离及临时输入变化导致的授权失效。
func TestProfileLocalConsent(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	dir := filepath.Join(root, "main")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "init", "-b", "main")
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "first")
	fixtureGit(t, dir, "worktree", "add", "-b", "topic", filepath.Join(root, "topic"))
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "本机输入", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	v := script.Revision{ProjectID: p.ID, ProfileID: "f61b1f9c-628c-408b-bf4c-bdf2e157f240", Definition: &script.Profile{Name: "本机", Program: "sh", Kind: "task", Dir: ".", Timeout: 5, Success: []int{0}, Env: []string{"TEST_VALUE"}}}
	if err := st.saveRunProfile(v); err != nil {
		t.Fatal(err)
	}
	loc, err := resolveProfileLocation(t.Context(), p, "")
	if err != nil || len(loc.Choices) != 2 {
		t.Fatal("未读到两棵工作树", err)
	}
	local, err := st.loadProfileInputs(st.db, p.ID, v.ProfileID, loc.scope)
	if err != nil {
		t.Fatal(err)
	}
	base, err := local.stamp(v.ID(), loc)
	if err != nil {
		t.Fatal(err)
	}
	device, empty := "private-device-value", ""
	patch := profileInputRequest{ID: v.ProfileID, Version: v.ID(), Base: base, Device: map[string]*string{"TEST_VALUE": &device}, Tree: map[string]*string{"TEST_VALUE": &empty}}
	if err := st.saveProfileInputs(p, loc, patch); err != nil {
		t.Fatal(err)
	}
	if err := st.saveProfileInputs(p, loc, patch); err == nil {
		t.Fatal("接受过期编辑")
	}
	// 独立只读快照检查设备列，所有写入均已提交，不需要加锁。
	var raw string
	if err := st.db.QueryRow("SELECT sealed FROM projects_profile_inputs WHERE project_id=? AND scope='device'", p.ID).Scan(&raw); err != nil || !strings.HasPrefix(raw, "enc:v1:") || strings.Contains(raw, device) {
		t.Fatal("本机覆盖未加密")
	}
	// prepare 接收 options（目标工作树与本次输入），返回本机批准范围。预览失败或泄漏实际值时终止。
	prepare := func(options profileRuntime) profilePermit {
		t.Helper()
		view, permit, _, err := m.resolveProfile(t.Context(), p, v.ProfileID, v.ID(), options, false)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(view)
		if err != nil || strings.Contains(string(data), device) || strings.Contains(string(data), "temporary-value") {
			t.Fatal("审批包含敏感值")
		}
		if options.Root == "" && options.Temporary == nil && !view.Variables[0].Empty {
			t.Fatal("主树空值丢失")
		}
		if options.Root != "" && view.Sources["TEST_VALUE"] != "设备" {
			t.Fatal("覆盖串到另一棵树")
		}
		return permit
	}
	original := prepare(profileRuntime{})
	token, err := m.profilePermits.authorize("", original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.profilePermits.authorize(token, original); err != nil {
		t.Fatal(err)
	}
	var other string
	for _, tree := range loc.Choices {
		if tree.Branch == "topic" {
			other = tree.Path
		}
	}
	if other == "" {
		t.Fatal("缺少目标工作树")
	}
	for _, option := range []profileRuntime{{Root: other}, {Temporary: map[string]string{"TEST_VALUE": "temporary-value"}}} {
		token, err = m.profilePermits.authorize("", original)
		if err != nil {
			t.Fatal(err)
		}
		changed := prepare(option)
		if !slices.Contains(m.profilePermits.differences(changed), "变量来源、值或端口") {
			t.Fatal("缺少变更提示")
		}
		if _, err = m.profilePermits.authorize(token, changed); err == nil {
			t.Fatal("变更后仍可消费旧批准")
		}
	}
	if _, err := resolveProfileLocation(t.Context(), p, t.TempDir()); err == nil {
		t.Fatal("接受未登记路径")
	}
	// 目录、分支和提交都不变，只替换附属工作树的私有登记目录。原设备密文键保留，旧编辑和运行授权同时失效。
	before, err := resolveProfileLocation(t.Context(), p, other)
	if err != nil {
		t.Fatal(err)
	}
	linked, err := st.loadProfileInputs(st.db, p.ID, v.ProfileID, before.scope)
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := linked.stamp(v.ID(), before)
	if err != nil {
		t.Fatal(err)
	}
	previous := prepare(profileRuntime{Root: other})
	token, err = m.profilePermits.authorize("", previous)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := workspacePath(t.Context(), other, "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	replaceFixtureDirectory(t, meta)
	after, err := resolveProfileLocation(t.Context(), p, other)
	if err != nil || before.scope != after.scope || before.binding.current() || !after.binding.current() {
		t.Fatal("未区分密文范围与登记目录身份", err)
	}
	if next, err := linked.stamp(v.ID(), after); err != nil || next == stamp {
		t.Fatal("工作树重新登记后仍使用旧编辑基线", err)
	}
	patch.Base, patch.Root = stamp, other
	if err := st.saveProfileInputs(p, before, patch); err == nil {
		t.Fatal("允许等待写锁期间已经失效的工作树修改本机变量")
	}
	if _, err := m.profilePermits.authorize(token, prepare(profileRuntime{Root: other})); err == nil {
		t.Fatal("同路径替换工作树登记后仍接受旧批准")
	}
}
