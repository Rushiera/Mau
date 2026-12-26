package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"cathome5/host/config"
)

// 本文件复现管理端段 5「受控根编辑面」两件——GET / POST /api/v1/workspace。
//
// 契约对齐：
//
//	读面   `mau:CatHome4/CatHome4.Admin/AdminService.Handlers.cs:1046`（HandleWorkspaceGet）
//	写面   `mau:CatHome4/CatHome4.Admin/AdminService.Handlers.cs:1288`（HandleWorkspacePost）
//	校验   `mau:CatHome4/CatHome4.Admin/AdminService.Roots.cs` §段3（ValidateRootsInput / WriteWorkspaceRoots）
//
// 生效语义：落盘 + **立即生效**（热更新——写面成功后更新内存快照并广播 Host 热更新回调，
// 文件服务 / 各执行服务 / 每猫根表 / 注入面按新根表演进，不再需要重启宿主）。
// 读面：每次请求按 workspace.json 重读——保存后读面立即跟随；文件缺失 / 损坏时回落启动快照。

// workspaceGetResponse 是 GET /api/v1/workspace 的响应体（字段序对齐 C# new { ok, roots }）。
type workspaceGetResponse struct {
	// OK 恒 true
	OK bool `json:"ok"`
	// Roots 根条目（固定根三列以固定表为准）
	Roots []rootItem `json:"roots"`
}

// workspacePostResponse 是写面回执（字段序对齐 C# new { ok, roots = N }）。
type workspacePostResponse struct {
	// OK 恒 true
	OK bool `json:"ok"`
	// Roots 本次写入的根条目数
	Roots int `json:"roots"`
}

// workspaceRootInput 是写面提交条目（body roots[] 元素；ID 已归一为小写）。
type workspaceRootInput struct {
	// ID 根标识（小写）
	ID string
	// Path 根路径（原值；路径锁定根会被系统值覆盖）
	Path string
	// Writable 可写标志（固定根取系统定义）
	Writable bool
	// Note 认路注释（固定根取系统定义）
	Note string
}

// workspacePath 受控根配置路径。
func (d *Deps) workspacePath() string {
	return filepath.Join(d.DataRoot, "config", "workspace.json")
}

// workspaceRootsForEdit 编辑面根表——磁盘优先（保存后立即跟随），缺失 / 空 / 损坏回落启动快照。
func (d *Deps) workspaceRootsForEdit() []config.RootEntry {
	if roots, ok := config.LoadWorkspaceRootsForEdit(d.workspacePath()); ok && len(roots) > 0 {
		return roots
	}
	if d.Workspace == nil {
		return []config.RootEntry{}
	}
	return d.Workspace.RootsSnapshot()
}

// handleWorkspaceGet 服务 GET /api/v1/workspace——受控根编辑面数据源。
func (d *Deps) handleWorkspaceGet(w http.ResponseWriter, r *http.Request) {
	if d.Workspace == nil {
		writeErr(w, "工作区配置未绑定")
		return
	}
	entries := d.workspaceRootsForEdit()
	items := make([]rootItem, 0, len(entries))
	for _, root := range entries {
		item := rootItem{ID: root.ID, Path: root.Path, Writable: root.Writable, Note: root.Note}
		if def, ok := findFixedRoot(root.ID); ok {
			item.Writable = def.Writable
			item.Note = def.Note
			item.FixedRoot = true
		}
		items = append(items, item)
	}
	writeJSON(w, workspaceGetResponse{OK: true, Roots: items})
}

// handleWorkspacePost 服务 POST /api/v1/workspace——受控根落盘（body: {roots:[{id,path,writable,note}]}）。
//
// 固定命名根 id 是白名单：不可新增 / 改名 / 删减，note 与 writable 由系统定义覆盖，
// 只可改 path（data 根 path 由数据根锁定）。校验失败一律 200 + ok:false（前端按 ok 判）。
func (d *Deps) handleWorkspacePost(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeErr(w, "body 非 JSON")
		return
	}
	var payload struct {
		Roots []struct {
			ID       string `json:"id"`
			Path     string `json:"path"`
			Writable *bool  `json:"writable"`
			Note     string `json:"note"`
		} `json:"roots"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeErr(w, "body 非 JSON")
		return
	}
	inputs := make([]workspaceRootInput, 0, len(payload.Roots))
	for _, item := range payload.Roots {
		input := workspaceRootInput{
			ID:       normalizeRootID(item.ID),
			Path:     strings.TrimSpace(item.Path),
			Writable: true,
			Note:     config.TruncateNote(item.Note),
		}
		if item.Writable != nil {
			input.Writable = *item.Writable
		}
		inputs = append(inputs, input)
	}
	if message := d.validateRootsInput(inputs, d.loadExistingRootPaths()); message != "" {
		writeErr(w, message)
		return
	}
	entries := make([]config.RootEntry, 0, len(inputs))
	for _, input := range inputs {
		entries = append(entries, config.RootEntry{ID: input.ID, Path: input.Path, Writable: input.Writable, Note: input.Note})
	}
	if err := config.SaveWorkspaceRoots(d.workspacePath(), entries); err != nil {
		d.log(3, "受控根写入失败："+err.Error())
		writeErr(w, err.Error())
		return
	}
	d.applyRootsEntries(entries)
	d.log(1, "工作区已保存："+itoa(len(entries))+" 个根（立即生效）")
	writeJSON(w, workspacePostResponse{OK: true, Roots: len(entries)})
}

// applyRootsEntries 受控根写面生效——先更新内存快照（读面即时跟随），再广播热更新回调（服务面立即生效）。
func (d *Deps) applyRootsEntries(entries []config.RootEntry) {
	if d.Workspace != nil {
		d.Workspace.ReplaceRoots(entries)
	}
	if d.ApplyWorkspace != nil {
		d.ApplyWorkspace(entries)
	}
}

// rootRequestNotice 受控根外地址申请回执的固定提示语（最小化申请）。
const rootRequestNotice = "已登记并立即生效（已写入配置页受控根）；受控根地址原则上最小化申请——只申请必需的最小目录，不要申请盘符或上级大目录"

// workspaceRequestInput 是 POST /api/v1/workspace/request 的请求体。
type workspaceRequestInput struct {
	// Path 申请地址（绝对路径——目录不存在按需创建）
	Path string `json:"path"`
	// Note 认路注释（可选 ≤20 字）
	Note string `json:"note"`
	// Writable 可写标志（可选；缺省 true）
	Writable *bool `json:"writable"`
	// ID 根 id（可选；缺省按目录名派生——小写字母/数字）
	ID string `json:"id"`
	// Cat 申请猫（可选——给则把新根追加进该猫 enabledRoots 并立即生效）
	Cat string `json:"cat"`
}

// workspaceRequestResponse 是 POST /api/v1/workspace/request 的成功回执。
type workspaceRequestResponse struct {
	// OK 恒 true
	OK bool `json:"ok"`
	// Root 登记后的根条目（已含系统固定根三列归一）
	Root rootItem `json:"root"`
	// Notice 申请提示（最小化申请）
	Notice string `json:"notice"`
	// GrantedCat 已授权新根的申请猫（可选——请求带 cat 且授权成功时输出）
	GrantedCat string `json:"grantedCat,omitempty"`
}

// handleWorkspaceRequest 服务 POST /api/v1/workspace/request——受理受控根外地址申请（登记即生效）。
//
// 语义：绝对路径 → 已在现有根内拒（无需申请）→ 目录不存在按需创建 → 派生 / 校验 id →
// 追加一根 → 与保存面同校验 → 落盘 → 热更新立即生效（配置页受控根同步可见）。
// 回执附 notice：受控根地址原则上最小化申请。校验失败一律 200 + ok:false（前端按 ok 判）。
func (d *Deps) handleWorkspaceRequest(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, "body 非 JSON")
		return
	}
	var payload workspaceRequestInput
	if err := json.Unmarshal(body, &payload); err != nil {
		writeErr(w, "body 非 JSON")
		return
	}
	reqPath := strings.TrimSpace(payload.Path)
	if reqPath == "" {
		writeErr(w, "path 为空（申请受控根外地址须给绝对路径）")
		return
	}
	if !filepath.IsAbs(reqPath) {
		writeErr(w, "path 非绝对路径: "+reqPath)
		return
	}
	normalized, normErr := config.NormalizeRoot(reqPath)
	if normErr != nil {
		writeErr(w, "path 非法: "+normErr.Error())
		return
	}
	entries := d.workspaceRootsForEdit()
	// [段1] 已在现有受控根覆盖范围内 → 拒绝（无需重复申请——报已覆盖的根）
	for _, entry := range entries {
		if withinRootPath(normalized, entry.Path) {
			writeErr(w, "该地址已在受控根 "+entry.ID+" 范围内（"+entry.Path+"）——无需申请")
			return
		}
	}
	// [段2] id 选定——显式给的按字符集 / 保留名 / 重名校验；缺省按目录名派生（冲突 / 保留名自动加序号）
	used := make(map[string]bool, len(entries)+1)
	for _, entry := range entries {
		used[normalizeRootID(entry.ID)] = true
	}
	id := normalizeRootID(payload.ID)
	if id != "" {
		if !isValidRootIDChars(id) {
			writeErr(w, "id 非法（仅小写字母/数字）: "+payload.ID)
			return
		}
		if isReservedPsDriveName(id) {
			writeErr(w, "id 与 PowerShell 内置驱动器同名（ps 根寻址会失效）: "+id)
			return
		}
		if used[id] {
			writeErr(w, "id 重复: "+id)
			return
		}
	} else {
		id = deriveRootID(normalized, used)
	}
	// [段3] 目录不存在按需创建（A306 保存面同口径）；已存在且是文件 → 拒绝（受控根需目录）
	if info, statErr := os.Stat(normalized); statErr == nil {
		if !info.IsDir() {
			writeErr(w, "该路径是文件（受控根需目录）："+normalized+"——请申请其所在目录")
			return
		}
	} else if err := os.MkdirAll(normalized, 0o755); err != nil {
		writeErr(w, "目录不存在且无法创建: "+normalized+"（"+err.Error()+"）")
		return
	}
	// [段4] 追加一根 → 与保存面同校验（固定根三列归一 / 固定根齐备 / 存量容留）→ 落盘 → 立即生效
	writable := true
	if payload.Writable != nil {
		writable = *payload.Writable
	}
	next := make([]workspaceRootInput, 0, len(entries)+1)
	for _, entry := range entries {
		next = append(next, workspaceRootInput{ID: normalizeRootID(entry.ID), Path: entry.Path, Writable: entry.Writable, Note: entry.Note})
	}
	next = append(next, workspaceRootInput{ID: id, Path: normalized, Writable: writable, Note: config.TruncateNote(payload.Note)})
	if message := d.validateRootsInput(next, d.loadExistingRootPaths()); message != "" {
		writeErr(w, message)
		return
	}
	updated := make([]config.RootEntry, 0, len(next))
	for _, input := range next {
		updated = append(updated, config.RootEntry{ID: input.ID, Path: input.Path, Writable: input.Writable, Note: input.Note})
	}
	if err := config.SaveWorkspaceRoots(d.workspacePath(), updated); err != nil {
		d.log(3, "受控根申请写入失败："+err.Error())
		writeErr(w, err.Error())
		return
	}
	d.applyRootsEntries(updated)
	d.log(1, "受控根外地址申请已登记："+id+" = "+normalized+"（立即生效）")
	// 回执条目取落盘后的实况（固定根三列归一后的值）
	item := rootItem{ID: id, Path: normalized, Writable: writable, Note: config.TruncateNote(payload.Note)}
	for _, entry := range updated {
		if entry.ID == id {
			item = rootItem{ID: entry.ID, Path: entry.Path, Writable: entry.Writable, Note: entry.Note}
			break
		}
	}
	notice := rootRequestNotice
	grantedCat := ""
	if catKey := strings.TrimSpace(payload.Cat); catKey != "" {
		if grantErr := d.grantRootToCat(catKey, id); grantErr != "" {
			notice = notice + "；但授权申请猫失败：" + grantErr
		} else {
			grantedCat = catKey
		}
	}
	writeJSON(w, workspaceRequestResponse{OK: true, Root: item, Notice: notice, GrantedCat: grantedCat})
}

// grantRootToCat 把新根 id 追加进申请猫的 enabledRoots 并立即生效（cat.cfg 落盘 + Apply 重建猫级根表）。
//
// catKey 可给猫 id / 显示名（有 CatLookup 时先解析为 id）；目录不存在返回具名失败原因（不静默）。
func (d *Deps) grantRootToCat(catKey, rootID string) string {
	catKey = strings.TrimSpace(catKey)
	if catKey == "" || rootID == "" {
		return ""
	}
	if d.CatLookup != nil {
		if id, _, _, _, _, ok := d.CatLookup(catKey); ok && id != "" {
			catKey = id
		}
	}
	cfgPath := d.catCfgPath(catKey)
	cfg, err := config.LoadCatCfg(cfgPath)
	if err != nil || cfg == nil {
		msg := "cat.cfg 读取失败（" + catKey + "）"
		if err != nil {
			msg += "：" + err.Error()
		}
		return msg
	}
	for _, existing := range cfg.EnabledRoots {
		if strings.EqualFold(existing, rootID) {
			return ""
		}
	}
	cfg.EnabledRoots = append(cfg.EnabledRoots, rootID)
	if err := config.SaveCatCfg(cfgPath, cfg); err != nil {
		return "cat.cfg 写盘失败：" + err.Error()
	}
	if d.Apply != nil {
		d.Apply(catKey, cfg)
	}
	return ""
}

// withinRootPath 判定地址是否已在某受控根覆盖范围内（规范化后大小写不敏感 + 分隔符边界）。
func withinRootPath(path, root string) bool {
	rootNorm := normalizePathForCompare(root)
	if rootNorm == "" {
		return false
	}
	pathNorm := normalizePathForCompare(path)
	p := strings.ToLower(pathNorm)
	r := strings.ToLower(rootNorm)
	if p == r {
		return true
	}
	if !strings.HasSuffix(r, string(os.PathSeparator)) {
		r += string(os.PathSeparator)
	}
	return strings.HasPrefix(p, r)
}

// deriveRootID 由申请地址派生根 id——目录名取小写字母/数字；空 / 保留名 / 冲突时加数字序号。
func deriveRootID(path string, used map[string]bool) string {
	base := strings.ToLower(filepath.Base(normalizePathForCompare(path)))
	var sb strings.Builder
	for _, ch := range base {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			sb.WriteRune(ch)
		}
	}
	stem := sb.String()
	if stem == "" || len(stem) > 24 {
		if len(stem) > 24 {
			stem = stem[:24]
		} else {
			stem = "root"
		}
	}
	candidate := stem
	for i := 2; ; i++ {
		if !used[candidate] && !isReservedPsDriveName(candidate) {
			return candidate
		}
		candidate = stem + itoa(i)
	}
}

// validateRootsInput 受控根提交校验——返回空串 = 通过（口径同 C# ValidateRootsInput）。
//
// 顺序即语义：id 非空 / 字符集 / PS 驱动器保留名 / 重名 → path 非空 / 绝对 / 存在或可创建
// → 固定根三列归一与路径锁定 → 固定根齐备。
func (d *Deps) validateRootsInput(inputs []workspaceRootInput, existing map[string]string) string {
	if len(inputs) == 0 {
		return "roots 为空（固定命名根不可移除）"
	}
	ids := make([]string, 0, len(inputs))
	for i := range inputs {
		input := &inputs[i]
		if input.ID == "" {
			return "roots[" + itoa(i) + "] id 为空"
		}
		if !isValidRootIDChars(input.ID) {
			return "roots[" + itoa(i) + "] id 非法（仅小写字母/数字）: " + input.ID
		}
		if isReservedPsDriveName(input.ID) {
			return "roots[" + itoa(i) + "] id 与 PowerShell 内置驱动器同名（ps 根寻址会失效）: " + input.ID
		}
		for _, seen := range ids {
			if strings.EqualFold(seen, input.ID) {
				return "roots id 重复（大小写不敏感）: " + input.ID
			}
		}
		ids = append(ids, input.ID)
		if input.Path == "" {
			return "roots[" + itoa(i) + "] path 为空"
		}
		if !filepath.IsAbs(input.Path) {
			return "roots[" + itoa(i) + "] path 非绝对路径: " + input.Path
		}
		if !dirExists(input.Path) {
			// 存量容留——与现存同 id 根 path 等值（规范化后）时不要求可达：
			// 目录离线 / 搬迁后仍可原样提交以移除或改路径，不构成改根死锁。
			retained := false
			if old, ok := existing[input.ID]; ok && old != "" {
				if normalizePathForCompare(input.Path) == normalizePathForCompare(old) {
					retained = true
				}
			}
			if !retained {
				// A306 保存面放宽——目录不存在时按需创建（填一个还没建的目录不该被挡在门外）
				if err := os.MkdirAll(input.Path, 0o755); err != nil {
					return "roots[" + itoa(i) + "] 目录不存在且无法创建: " + input.Path + "（" + err.Error() + "）"
				}
			}
		}
		def, ok := findFixedRoot(input.ID)
		if !ok {
			continue
		}
		// 固定列系统权威——note / writable 取定义值（提交值不参与判定，不构成保存死锁）
		input.Note = def.Note
		input.Writable = def.Writable
		// A273 / A321——仅 data 的 path 由系统计算；db 起 path 可配置
		if locked := d.resolveFixedRootPath(def.ID); locked != "" {
			if normalizePathForCompare(input.Path) != normalizePathForCompare(locked) {
				return "系统根 " + def.ID + " 的路径固定为 " + normalizePathForCompare(locked) + "，不可修改"
			}
			input.Path = locked
		}
	}
	for _, def := range fixedRoots {
		found := false
		for _, id := range ids {
			if strings.EqualFold(id, def.ID) {
				found = true
				break
			}
		}
		if !found {
			return "缺少系统根 " + def.ID + "（固定命名根不可移除）"
		}
	}
	return ""
}

// resolveFixedRootPath 路径锁定根的系统值——仅 data = 数据根；其余根（含 db）返回空串。
func (d *Deps) resolveFixedRootPath(id string) string {
	if strings.TrimSpace(d.DataRoot) == "" {
		return ""
	}
	if normalizeRootID(id) == "data" {
		return d.DataRoot
	}
	return ""
}

// loadExistingRootPaths 现存根 path 映射（id 小写 → path 原值）——存量容留判定用。
// 文件缺失 / 损坏返回空映射（按无容留处理，出声）。
func (d *Deps) loadExistingRootPaths() map[string]string {
	out := make(map[string]string, 8)
	raw, err := os.ReadFile(d.workspacePath())
	if err != nil {
		if !os.IsNotExist(err) {
			d.log(2, "现存根表读取失败（按无存量容留处理）: "+err.Error())
		}
		return out
	}
	var file struct {
		Roots []struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"roots"`
	}
	if err := json.Unmarshal(config.StripBOM(raw), &file); err != nil {
		d.log(2, "现存根表读取失败（按无存量容留处理）: "+err.Error())
		return out
	}
	for _, item := range file.Roots {
		id := normalizeRootID(item.ID)
		if id == "" || item.Path == "" {
			continue
		}
		out[id] = item.Path
	}
	return out
}

// normalizeRootID 根 id 归一——去空白 + 大写转小写（写面统一小写；读面按小写识别）。
func normalizeRootID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// isValidRootIDChars 根 id 字符集校验——仅小写字母 + 数字（下划线退役）。
func isValidRootIDChars(id string) bool {
	if id == "" {
		return false
	}
	for _, ch := range id {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			continue
		}
		return false
	}
	return true
}

// reservedPsDriveNames PS 内置驱动器保留名（Get-PSDrive 实测并集 5.1 + 7）。
var reservedPsDriveNames = []string{
	"alias", "cert", "env", "function", "hkcu", "hklm", "variable", "wsman", "temp",
}

// isReservedPsDriveName PS 保留驱动器名判定——固定名或单字母盘符（a-z）。
func isReservedPsDriveName(id string) bool {
	norm := normalizeRootID(id)
	if len(norm) == 1 && norm[0] >= 'a' && norm[0] <= 'z' {
		return true
	}
	for _, name := range reservedPsDriveNames {
		if name == norm {
			return true
		}
	}
	return false
}

// normalizePathForCompare 路径比较用规范形（绝对化 + 去尾分隔符；失败回落原值）。
func normalizePathForCompare(path string) string {
	if normalized, err := config.NormalizeRoot(path); err == nil {
		return normalized
	}
	return path
}

// dirExists 判定目录是否存在。
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
