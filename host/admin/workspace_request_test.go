package admin

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cathome5/host/config"
)

// seedWorkspaceRoots 经保存面写入七固定根（申请面以磁盘 workspace.json 为源）。
func seedWorkspaceRoots(t *testing.T, deps *Deps, root string) string {
	t.Helper()
	rec := do(t, deps, http.MethodPost, "/api/v1/workspace", workspaceRootsPayload(t, root, nil))
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("预置七固定根失败: %s", rec.Body.String())
	}
	return rec.Body.String()
}

// requestBody 组装受控根外地址申请体。
func requestBody(t *testing.T, fields map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("组装申请体失败: %v", err)
	}
	return string(raw)
}

// TestWorkspacePostAppliesImmediately 保存面立即生效——内存快照替换 + 热更新回调触发。
func TestWorkspacePostAppliesImmediately(t *testing.T) {
	deps, root := newTestDeps(t)
	var applied [][]config.RootEntry
	deps.ApplyWorkspace = func(entries []config.RootEntry) {
		applied = append(applied, entries)
	}
	seedWorkspaceRoots(t, deps, root)
	if len(applied) != 1 {
		t.Fatalf("保存面应触发热更新回调 1 次: %d", len(applied))
	}
	if got := len(applied[0]); got != 7 {
		t.Fatalf("回调根数 = %d，期望 7", got)
	}
	if got := deps.Workspace.RootsSnapshot(); len(got) != 7 {
		t.Fatalf("内存快照未替换为 7 根: %d", len(got))
	}
}

// TestWorkspaceRequestRegistersAndApplies 申请登记——ok + 派生 id + 目录创建 + 立即生效 + 填进配置页读面。
func TestWorkspaceRequestRegistersAndApplies(t *testing.T) {
	deps, root := newTestDeps(t)
	var applied int
	deps.ApplyWorkspace = func(entries []config.RootEntry) { applied++ }
	seedWorkspaceRoots(t, deps, root)
	before := applied

	ext := filepath.Join(t.TempDir(), "MyDir")
	rec := do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, map[string]any{
		"path": ext,
		"note": "外部资料",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		OK     bool   `json:"ok"`
		Notice string `json:"notice"`
		Root   struct {
			ID       string `json:"id"`
			Path     string `json:"path"`
			Writable bool   `json:"writable"`
			Note     string `json:"note"`
		} `json:"root"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("回执解析失败: %v (%s)", err, rec.Body.String())
	}
	if !payload.OK {
		t.Fatalf("申请应受理: %s", rec.Body.String())
	}
	if payload.Root.ID != "mydir" {
		t.Fatalf("派生 id = %q，期望 mydir", payload.Root.ID)
	}
	if !strings.EqualFold(payload.Root.Path, ext) || !payload.Root.Writable || payload.Root.Note != "外部资料" {
		t.Fatalf("回执根条目不符: %+v", payload.Root)
	}
	if !strings.Contains(payload.Notice, "最小化申请") {
		t.Fatalf("申请回执应带最小化申请提示: %q", payload.Notice)
	}
	if applied != before+1 {
		t.Fatalf("申请登记应触发热更新回调: before=%d now=%d", before, applied)
	}
	if info, err := os.Stat(ext); err != nil || !info.IsDir() {
		t.Fatalf("申请目录应已创建: %v", err)
	}

	// 内存快照与配置页读面都应有新根
	snap := deps.Workspace.RootsSnapshot()
	if len(snap) != 8 {
		t.Fatalf("内存快照应 8 根: %d", len(snap))
	}
	get := do(t, deps, http.MethodGet, "/api/v1/workspace", "")
	if !strings.Contains(get.Body.String(), `"id":"mydir"`) {
		t.Fatalf("配置页受控根读面未出现新根: %s", get.Body.String())
	}

	// 再次申请同一地址 → 拒（无需申请）
	again := do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, map[string]any{"path": ext}))
	if !strings.Contains(again.Body.String(), "无需申请") {
		t.Fatalf("重复申请应拒: %s", again.Body.String())
	}
}

// TestWorkspaceRequestDerivesUniqueID 派生 id 冲突 / 保留名时加序号回避。
func TestWorkspaceRequestDerivesUniqueID(t *testing.T) {
	deps, root := newTestDeps(t)
	seedWorkspaceRoots(t, deps, root)
	// 目录名 mau → id 与固定根 mau 冲突 → mau2
	dir := filepath.Join(t.TempDir(), "mau")
	rec := do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, map[string]any{"path": dir}))
	if !strings.Contains(rec.Body.String(), `"id":"mau2"`) {
		t.Fatalf("冲突派生 id 期望 mau2: %s", rec.Body.String())
	}
	// 目录名含非法字符 / 中文 → 兜底 root
	dir2 := filepath.Join(t.TempDir(), "资料")
	rec = do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, map[string]any{"path": dir2}))
	if !strings.Contains(rec.Body.String(), `"id":"root"`) {
		t.Fatalf("无字母目录名期望 root: %s", rec.Body.String())
	}
}

// TestWorkspaceRequestRejects 校验面——相对路径 / 已覆盖范围 / 显式非法 id / 重复 id / 文件路径。
func TestWorkspaceRequestRejects(t *testing.T) {
	deps, root := newTestDeps(t)
	seedWorkspaceRoots(t, deps, root)

	cases := []struct {
		name   string
		fields map[string]any
		want   string
	}{
		{"空路径", map[string]any{"path": "  "}, "path 为空"},
		{"相对路径", map[string]any{"path": "relative/dir"}, "path 非绝对路径"},
		{"已在根内", map[string]any{"path": filepath.Join(root, "roots", "mau", "sub")}, "无需申请"},
		{"显式 id 非法", map[string]any{"path": filepath.Join(t.TempDir(), "okdir"), "id": "Bad_ID"}, "id 非法"},
		{"显式 id 保留名", map[string]any{"path": filepath.Join(t.TempDir(), "okdir2"), "id": "env"}, "与 PowerShell 内置驱动器同名"},
		{"显式 id 重复", map[string]any{"path": filepath.Join(t.TempDir(), "okdir3"), "id": "mau"}, "id 重复"},
	}
	for _, item := range cases {
		rec := do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, item.fields))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: 状态码 %d（失败应为 200 + ok:false）", item.name, rec.Code)
		}
		var payload struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s: 解析失败: %v", item.name, err)
		}
		if payload.OK || !strings.Contains(payload.Error, item.want) {
			t.Fatalf("%s: 期望拒绝（%s），实得 ok=%v error=%q", item.name, item.want, payload.OK, payload.Error)
		}
	}

	// 已存在文件 → 拒（受控根需目录）
	file := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, map[string]any{"path": file}))
	if !strings.Contains(rec.Body.String(), "该路径是文件") {
		t.Fatalf("文件路径应拒: %s", rec.Body.String())
	}
}

// TestWorkspaceRequestGrantsCat 申请带 cat → 新根追加进该猫 enabledRoots 并立即 Apply。
func TestWorkspaceRequestGrantsCat(t *testing.T) {
	deps, root := newTestDeps(t)
	var appliedCats []string
	deps.Apply = func(catKey string, cfg *config.CatCfg) {
		appliedCats = append(appliedCats, catKey)
	}
	seedWorkspaceRoots(t, deps, root)

	ext := filepath.Join(t.TempDir(), "ExtRoot")
	rec := do(t, deps, http.MethodPost, "/api/v1/workspace/request", requestBody(t, map[string]any{
		"path": ext,
		"cat":  "majordomo",
	}))
	var payload struct {
		OK         bool   `json:"ok"`
		GrantedCat string `json:"grantedCat"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("回执解析失败: %v (%s)", err, rec.Body.String())
	}
	if !payload.OK || payload.GrantedCat != "majordomo" {
		t.Fatalf("申请应授权给 majordomo: %s", rec.Body.String())
	}
	cfg, err := config.LoadCatCfg(filepath.Join(root, "sessions", "majordomo", "cat.cfg"))
	if err != nil {
		t.Fatalf("读回 cat.cfg 失败: %v", err)
	}
	found := false
	for _, id := range cfg.EnabledRoots {
		if id == "extroot" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cat.cfg enabledRoots 未追加新根: %+v", cfg.EnabledRoots)
	}
	if len(appliedCats) != 1 || appliedCats[0] != "majordomo" {
		t.Fatalf("应触发 Apply(majordomo) 一次: %+v", appliedCats)
	}
}
