package config

import (
	"os"
	"path/filepath"
	"testing"
)

// seedCatDefaultForProfile 在临时数据根下写一份 cat-default.cfg（供 Mau默认方案读取）。
func seedCatDefaultForProfile(t *testing.T, dir string, tpl *CatDefault) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatalf("建 config 目录失败：%v", err)
	}
	if err := SaveCatDefault(filepath.Join(dir, "config", "cat-default.cfg"), tpl); err != nil {
		t.Fatalf("写 cat-default.cfg 失败：%v", err)
	}
}

// TestMauDefaultProfile 内置「Mau默认」= cat-default 的默认加载包 / 前文 List / 停用清单；
// 启用集剔除停用项与 @mount: 段开关位。
func TestMauDefaultProfile(t *testing.T) {
	dir := t.TempDir()
	seedCatDefaultForProfile(t, dir, &CatDefault{
		DefaultPacks:          []string{"overwork"},
		DefaultInjectList:     []string{"ccbp:Base/L0", "ccbp:L2/Worker/relic", "@mount:l3@Demo"},
		DefaultInjectDisabled: []string{"ccbp:L2/Worker/relic"},
	})
	p := MauDefaultProfile(dir)
	if !p.Builtin || p.ID != MauDefaultProfileID || p.Name != MauDefaultProfileName {
		t.Fatalf("Mau默认方案身份不符：%+v", p)
	}
	if len(p.Packs) != 1 || p.Packs[0] != "overwork" {
		t.Fatalf("Mau默认 packs 不符：%v", p.Packs)
	}
	enabled := EnabledProfileInject(p)
	if len(enabled) != 1 || enabled[0] != "ccbp:Base/L0" {
		t.Fatalf("启用集应只留 ccbp:Base/L0，实际 %v", enabled)
	}
}

// TestInjectProfileCustomPool 自建方案池——保存 / 读取 / 按身份查找 / 内置空身份回落 Mau默认。
func TestInjectProfileCustomPool(t *testing.T) {
	dir := t.TempDir()
	seedCatDefaultForProfile(t, dir, &CatDefault{})
	if err := SaveCustomInjectProfiles(dir, []InjectProfile{
		{ID: "p-1", Name: "写作方案", Packs: []string{"overwork"}, InjectList: []string{"ccbp:Base/L0"}, InjectDisabled: []string{}},
	}); err != nil {
		t.Fatalf("保存自建方案失败：%v", err)
	}
	list := LoadInjectProfiles(dir)
	if len(list) != 2 || list[0].ID != MauDefaultProfileID || list[1].ID != "p-1" {
		t.Fatalf("方案池序应 [Mau默认, p-1]，实际 %+v", list)
	}
	if p, ok := FindInjectProfile(dir, "p-1"); !ok || p.Name != "写作方案" {
		t.Fatalf("按身份查自建方案失败：%+v ok=%v", p, ok)
	}
	// 空身份 / mau-default 都回落内置 Mau默认
	if p, ok := FindInjectProfile(dir, ""); !ok || p.ID != MauDefaultProfileID {
		t.Fatalf("空身份应回落 Mau默认：%+v ok=%v", p, ok)
	}
	if p, ok := FindInjectProfile(dir, MauDefaultProfileID); !ok || !p.Builtin {
		t.Fatalf("mau-default 应命中内置：%+v ok=%v", p, ok)
	}
	if _, ok := FindInjectProfile(dir, "not-exists"); ok {
		t.Fatal("不存在的身份应返回 false")
	}
	// 非法：空名 / 冒用内置 id 应被拒
	if err := SaveCustomInjectProfiles(dir, []InjectProfile{{ID: "p-x", Name: ""}}); err == nil {
		t.Fatal("空名方案应被拒")
	}
	if err := SaveCustomInjectProfiles(dir, []InjectProfile{{ID: MauDefaultProfileID, Name: "x"}}); err == nil {
		t.Fatal("冒用 mau-default id 应被拒")
	}
}

// TestResolveMountLevelZeroIsNone 生效运行模式 mountLevel=0 = 无：不携带（不回落旧全局 / 兼容位）。
func TestResolveMountLevelZeroIsNone(t *testing.T) {
	store, _ := newTestModeStore(t)
	def := LlmModeConfig{SchemaVersion: 1, ModeID: "11111111-1111-1111-1111-111111111111", EndpointName: "主站", Model: "m1", Thinking: "high", MountLevel: 0}
	if err := store.Save(def); err != nil {
		t.Fatalf("保存默认模式失败：%v", err)
	}
	SetActiveModeStore(store)
	defer SetActiveModeStore(nil)
	SetDefaultMountLevel(MountLevelExpert)
	defer SetDefaultMountLevel(0)
	if got := ResolveMountLevel(nil); got != 0 {
		t.Fatalf("默认模式 mountLevel=0 → 无（0），实际 %d", got)
	}
	// 2026-12-26：生效运行模式档位唯一权威——每猫显式档不再压制模式档（旧显式档忽略）
	cfg := &CatCfg{ProjectMountLevel: MountLevelNormal}
	if got := ResolveMountLevel(cfg); got != 0 {
		t.Fatalf("模式档 0 应压制每猫显式档，实际 %d", got)
	}
	// 无模式池 → 旧全局回落仍生效
	SetActiveModeStore(nil)
	if got := ResolveMountLevel(nil); got != MountLevelExpert {
		t.Fatalf("无模式池应回落旧全局专家，实际 %d", got)
	}
}

// TestResolveBaseMountId 基础挂载（前文方案）按生效运行模式解析——本猫独立选定 → 默认模式；无池 = 空。
func TestResolveBaseMountId(t *testing.T) {
	store, _ := newTestModeStore(t)
	def := LlmModeConfig{SchemaVersion: 1, ModeID: "11111111-1111-1111-1111-111111111111", EndpointName: "主站", Model: "m1", Thinking: "high", BaseMountId: "p-default"}
	alt := LlmModeConfig{SchemaVersion: 1, ModeID: "22222222-2222-2222-2222-222222222222", EndpointName: "主站", Model: "m2", Thinking: "high", BaseMountId: "p-alt"}
	if err := store.Save(def); err != nil {
		t.Fatalf("保存默认模式失败：%v", err)
	}
	if err := store.Save(alt); err != nil {
		t.Fatalf("保存第二模式失败：%v", err)
	}
	SetActiveModeStore(store)
	defer SetActiveModeStore(nil)
	if got := ResolveBaseMountId(nil); got != "p-default" {
		t.Fatalf("默认模式基础挂载应为 p-default，实际 %q", got)
	}
	cfg := &CatCfg{RunModeAdjust: &RunModeAdjust{ModeID: alt.ModeID}}
	if got := ResolveBaseMountId(cfg); got != "p-alt" {
		t.Fatalf("本猫独立选定模式的基础挂载应为 p-alt，实际 %q", got)
	}
	SetActiveModeStore(nil)
	if got := ResolveBaseMountId(cfg); got != "" {
		t.Fatalf("无模式池应返回空，实际 %q", got)
	}
}

// TestResolveForMode 以「已解析的生效运行模式」算 L3挂载 / 基础挂载（会话角色 / 会话选定已由调用方解析）——
// active 直接生效（含 0 档）；每猫显式 projectMountLevel 不再压制 active；nil = 空。
func TestResolveForMode(t *testing.T) {
	active := &LlmModeConfig{MountLevel: MountLevelNormal, BaseMountId: "p-backup"}
	if got := ResolveMountLevelForMode(&CatCfg{}, active); got != MountLevelNormal {
		t.Fatalf("active 普通档应生效，实际 %d", got)
	}
	if got := ResolveMountLevelForMode(&CatCfg{ProjectMountLevel: MountLevelMaster}, active); got != MountLevelNormal {
		t.Fatalf("active 应优先于每猫显式档，实际 %d", got)
	}
	zero := &LlmModeConfig{MountLevel: 0}
	if got := ResolveMountLevelForMode(&CatCfg{}, zero); got != 0 {
		t.Fatalf("active 0 档（无：不携带）应生效，实际 %d", got)
	}
	if got := ResolveBaseMountIdForMode(active); got != "p-backup" {
		t.Fatalf("active 基础挂载应为 p-backup，实际 %q", got)
	}
	if got := ResolveBaseMountIdForMode(nil); got != "" {
		t.Fatalf("active 为 nil 应返回空，实际 %q", got)
	}
}
