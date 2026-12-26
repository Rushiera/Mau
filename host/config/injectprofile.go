package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// InjectProfile 前文方案（基础挂载）——「加载包 + 前文 List」的命名方案。
//
// 运行模式的基础挂载（LlmModeConfig.BaseMountId）选择其中一个；新猫默认模板的
// 「默认加载包 + 默认前文 List」即内置方案「Mau默认」（内容来自 cat-default.cfg，
// 不落 inject-profiles.json——单一真相源）。自建方案落 data:config/inject-profiles.json。
type InjectProfile struct {
	// ID 方案身份（"mau-default" = 内置 Mau默认；其余为自建方案 id）
	ID string `json:"id"`
	// Name 方案显示名（内置 = "Mau默认"）
	Name string `json:"name"`
	// Packs 加载包挂载清单（加载包池 key）
	Packs []string `json:"packs"`
	// InjectList 前文注入清单（完整路径或 id: 命名空间）
	InjectList []string `json:"injectList"`
	// InjectDisabled 前文停用清单（留在 List 里可再勾回，不参与注入）
	InjectDisabled []string `json:"injectDisabled"`
	// Builtin 内置方案标记（Mau默认——不可删；内容跟 cat-default.cfg 走）
	Builtin bool `json:"builtin,omitempty"`
}

const (
	// MauDefaultProfileID 内置前文方案「Mau默认」身份
	MauDefaultProfileID = "mau-default"
	// MauDefaultProfileName 内置前文方案「Mau默认」显示名
	MauDefaultProfileName = "Mau默认"
	// injectProfilesFileName 自建前文方案文件名（config/ 下）
	injectProfilesFileName = "inject-profiles.json"
)

// injectProfilesPath 自建前文方案文件路径。
func injectProfilesPath(dataRoot string) string {
	return filepath.Join(dataRoot, "config", injectProfilesFileName)
}

// MauDefaultProfile 内置前文方案「Mau默认」——内容 = cat-default.cfg 的默认加载包 / 前文 List / 停用清单。
func MauDefaultProfile(dataRoot string) InjectProfile {
	p := InjectProfile{
		ID:             MauDefaultProfileID,
		Name:           MauDefaultProfileName,
		Packs:          []string{},
		InjectList:     []string{},
		InjectDisabled: []string{},
		Builtin:        true,
	}
	if tpl, err := LoadCatDefault(filepath.Join(dataRoot, "config", "cat-default.cfg")); err == nil && tpl != nil {
		if tpl.DefaultPacks != nil {
			p.Packs = append([]string{}, tpl.DefaultPacks...)
		}
		if tpl.DefaultInjectList != nil {
			p.InjectList = append([]string{}, tpl.DefaultInjectList...)
		}
		if tpl.DefaultInjectDisabled != nil {
			p.InjectDisabled = append([]string{}, tpl.DefaultInjectDisabled...)
		}
	}
	return p
}

// LoadCustomInjectProfiles 读自建前文方案（inject-profiles.json）——文件不存在 = 空（nil, nil）；损坏出声。
func LoadCustomInjectProfiles(dataRoot string) ([]InjectProfile, error) {
	raw, err := os.ReadFile(injectProfilesPath(dataRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(StripBOM(raw)))) == 0 {
		return nil, nil
	}
	var list []InjectProfile
	if err := json.Unmarshal(StripBOM(raw), &list); err != nil {
		return nil, err
	}
	for i := range list {
		normalizeInjectProfile(&list[i])
	}
	return list, nil
}

// normalizeInjectProfile 归一前文方案字段（trim 去空）。
func normalizeInjectProfile(p *InjectProfile) {
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.Packs = trimProfileItems(p.Packs)
	p.InjectList = trimProfileItems(p.InjectList)
	p.InjectDisabled = trimProfileItems(p.InjectDisabled)
	p.Builtin = false
}

// trimProfileItems 去空白归一（保序、去空项）。
func trimProfileItems(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// SaveCustomInjectProfiles 原子写自建前文方案清单（inject-profiles.json）。
func SaveCustomInjectProfiles(dataRoot string, list []InjectProfile) error {
	normalized := make([]InjectProfile, 0, len(list))
	for _, p := range list {
		normalizeInjectProfile(&p)
		if p.ID == "" || p.ID == MauDefaultProfileID {
			return errors.New("自建前文方案 id 非法：" + p.ID)
		}
		if p.Name == "" {
			return errors.New("前文方案名不能为空")
		}
		normalized = append(normalized, p)
	}
	body, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(injectProfilesPath(dataRoot), body)
}

// LoadInjectProfiles 全量前文方案池——第一项恒为内置「Mau默认」，其后为自建方案（文件序）。
func LoadInjectProfiles(dataRoot string) []InjectProfile {
	out := []InjectProfile{MauDefaultProfile(dataRoot)}
	if custom, err := LoadCustomInjectProfiles(dataRoot); err == nil {
		out = append(out, custom...)
	}
	return out
}

// FindInjectProfile 按身份取前文方案——空 / "mau-default" = 内置 Mau默认。
func FindInjectProfile(dataRoot, id string) (InjectProfile, bool) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed == MauDefaultProfileID {
		return MauDefaultProfile(dataRoot), true
	}
	custom, err := LoadCustomInjectProfiles(dataRoot)
	if err != nil {
		return InjectProfile{}, false
	}
	for _, p := range custom {
		if p.ID == trimmed {
			return p, true
		}
	}
	return InjectProfile{}, false
}

// EnabledProfileInject 前文方案「启用集」——InjectList 排除 InjectDisabled，并剔除挂载段开关位。
func EnabledProfileInject(p InjectProfile) []string {
	return enabledInjectList(p.InjectList, p.InjectDisabled)
}

// enabledInjectList 前文启用集计算——ResolveTplEnabledInject / EnabledProfileInject 共用单点。
func enabledInjectList(list, disabledList []string) []string {
	if len(list) == 0 {
		return []string{}
	}
	disabled := make(map[string]bool, len(disabledList))
	for _, path := range disabledList {
		if path != "" {
			disabled[path] = true
		}
	}
	enabled := make([]string, 0, len(list))
	for _, path := range list {
		if path == "" || disabled[path] {
			continue
		}
		// 挂载段开关位只服务项目挂载过滤，不是基线前文——继承时剔除
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(path)), MountSwitchPrefix) {
			continue
		}
		enabled = append(enabled, path)
	}
	return enabled
}
