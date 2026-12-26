package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cathome5/host/config"
	"cathome5/host/llm"
	"cathome5/host/session"
	"cathome5/host/toolpool"
)

// writeModeInjectFile 写测试文件（自动建父目录）。
func writeModeInjectFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败 %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写文件失败 %s: %v", path, err)
	}
}

// TestBuildInjectSurfaceFollowsActiveRoleMode 点「切备用」后的新会话注入面按备用模式的
// 基础挂载 / L3挂载——注入面与 api-role 同一 ResolveActiveMode（不是 cfg-only 的默认模式）。
//
// 复现（用户 2026-12-26 21:58 报）：点击切备用后建新会话，基础挂载 / L3挂载仍是默认模式的。
func TestBuildInjectSurfaceFollowsActiveRoleMode(t *testing.T) {
	dataRoot := t.TempDir()
	ccbpRoot := t.TempDir()
	configDir := filepath.Join(dataRoot, "config")
	writeModeInjectFile(t, filepath.Join(ccbpRoot, "inject", "default.md"), "默认方案内容")
	writeModeInjectFile(t, filepath.Join(ccbpRoot, "inject", "backup.md"), "备用方案内容")
	// 前文方案池：默认方案 / 备用方案各一条前文
	profiles := []config.InjectProfile{
		{ID: "prof-default", Name: "默认方案", InjectList: []string{"ccbp:inject/default.md"}},
		{ID: "prof-backup", Name: "备用方案", InjectList: []string{"ccbp:inject/backup.md"}},
	}
	if err := config.SaveCustomInjectProfiles(dataRoot, profiles); err != nil {
		t.Fatalf("写前文方案池失败: %v", err)
	}
	// 运行模式池：默认模式 专家(2) + 默认方案 · 备用模式 普通(1) + 备用方案
	modes := []config.LlmModeConfig{
		{SchemaVersion: 1, ModeID: "11111111-1111-1111-1111-111111111111", EndpointName: "e", Model: "m",
			Thinking: "high", MountLevel: config.MountLevelExpert, BaseMountId: "prof-default", IsDefault: true},
		{SchemaVersion: 1, ModeID: "22222222-2222-2222-2222-222222222222", EndpointName: "e", Model: "m",
			Thinking: "high", MountLevel: config.MountLevelNormal, BaseMountId: "prof-backup", IsBackup: true},
	}
	rawModes, err := json.MarshalIndent(modes, "", "  ")
	if err != nil {
		t.Fatalf("序列化模式池失败: %v", err)
	}
	writeModeInjectFile(t, filepath.Join(configDir, "llm-modes.json"), string(rawModes))
	modeStore := config.LoadLlmModeStore(filepath.Join(configDir, "llm-modes.json"))
	if modeStore.LastError() != "" {
		t.Fatalf("模式池加载失败: %s", modeStore.LastError())
	}
	if err := config.SaveCatDefault(filepath.Join(configDir, "cat-default.cfg"), &config.CatDefault{BaseRole: "基础角色"}); err != nil {
		t.Fatalf("写 cat-default.cfg 失败: %v", err)
	}
	cfg := &config.CatCfg{ID: "majordomo", DisplayName: "主干", InjectList: []string{"ccbp:inject/default.md"}}
	if err := config.SaveCatCfg(filepath.Join(dataRoot, "sessions", "majordomo", "cat.cfg"), cfg); err != nil {
		t.Fatalf("写 cat.cfg 失败: %v", err)
	}
	// 会话 + 端点角色面（与生产同构：Session 与 llm.Client 共享同一个 EndpointRole）
	ctx := session.NewContext()
	store := session.NewSessionStore(filepath.Join(dataRoot, "sessions", "majordomo", "majordomo.jsonl"))
	views := session.NewViewStore(filepath.Join(dataRoot, "sessions", "majordomo", "majordomo.view.jsonl"))
	sess := session.NewSession("majordomo", ctx, store, views)
	role := &llm.EndpointRole{}
	sess.SetAPIRole(role)
	router := &commandRouter{
		DataRoot:  dataRoot,
		Workspace: &config.WorkspaceConfig{Roots: []config.RootEntry{{ID: "ccbp", Path: ccbpRoot, Writable: true}}},
		Pool:      &toolpool.Pool{},
		Registry:  &toolpool.Registry{},
		Session:   sess,
		CatID:     "majordomo",
		ModeStore: modeStore,
		Logf:      func(int, string, string) {},
	}

	// 主要角色：默认模式（mountLevel 2 + prof-default）
	prompt, report, _ := router.buildInjectSurface(cfg, sess, nil)
	if !strings.Contains(report, `"mountLevel":2`) {
		t.Fatalf("主要角色应挂专家(2)：%s", report)
	}
	if !strings.Contains(report, `"ccbp:inject/default.md"`) || strings.Contains(report, `"ccbp:inject/backup.md"`) {
		t.Fatalf("主要角色基础挂载应为默认方案：%s", report)
	}
	if !strings.Contains(prompt, "默认方案内容") {
		t.Fatal("主要角色提示词应含默认方案内容")
	}

	// 点「切备用」→ 新会话（sessionNewFor）的注入面按备用模式：mountLevel 1 + prof-backup
	if got := sess.ToggleAPIRole(); got != "备用" {
		t.Fatalf("切备用失败: %q", got)
	}
	if !router.sessionNewFor("majordomo", sess, "", "") {
		t.Fatal("sessionNewFor 未受理")
	}
	report = views.GetInjectReport()
	prompt = ""
	for _, msg := range sess.Context.Messages() {
		if msg.Role == session.RoleSystem {
			prompt = msg.Content
			break
		}
	}
	if !strings.Contains(report, `"mountLevel":1`) {
		t.Fatalf("切备用后新会话应挂普通(1)：%s", report)
	}
	if !strings.Contains(report, `"ccbp:inject/backup.md"`) || strings.Contains(report, `"ccbp:inject/default.md"`) {
		t.Fatalf("切备用后新会话基础挂载应为备用方案：%s", report)
	}
	if !strings.Contains(prompt, "备用方案内容") || strings.Contains(prompt, "默认方案内容") {
		t.Fatal("切备用后新会话提示词应含备用方案内容")
	}
}
