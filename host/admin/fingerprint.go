package admin

// 模型指纹 HTTP 面——Dubias 整数序列指纹（lm.ikale.io · Ikaleio/dubias · MIT）。
//
// 端点（对话页与主管理端口共用同一注册面 RegisterFingerprintRoutes）：
//
//	GET  /api/v1/fingerprint/options   运行模式清单（端点名称 + 模型 + 思考）+ 方法 / 参考库信息
//	POST /api/v1/fingerprint/run       开一轮指纹（3 道挑战）{configId? | cat?, model?} → {runId, total}
//	GET  /api/v1/fingerprint/runs      已进行过的测试记录（持久化 · 全局共享 · 最新在前）
//	GET  /api/v1/fingerprint/run?id=   轮询（done / total / errors / state / result）
//	POST /api/v1/fingerprint/cancel    {id} 取消
//
// 写面：只写 <DataRoot>/fingerprints/runs/*.json；参考库只读 <DataRoot>/fingerprints/dubias/。
// 端点池 / 配置零写。密钥：只从 LlmAPIStore.Secret 取，出站只进 Authorization 头；回执不含 key。
// 旧 one-token/v1 记录（无 protocol 字段）留在盘上，但不再列出（换方法后不可比）。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"cathome5/host/config"
	"cathome5/host/llm"
)

// fingerprintRunFn 是一轮指纹的执行器（测试注入 seam；生产 = llm.RunDubiasFingerprint）。
var fingerprintRunFn = llm.RunDubiasFingerprint

// fingerprintEndpointOption 是可选端点（不含密钥）。
type fingerprintEndpointOption struct {
	// APIConfigID 配置身份
	APIConfigID string `json:"apiConfigId"`
	// DisplayName 显示名
	DisplayName string `json:"displayName"`
	// Endpoint 端点
	Endpoint string `json:"endpoint"`
	// DefaultModel 默认模型
	DefaultModel string `json:"defaultModel"`
	// IsDefault 默认标记
	IsDefault bool `json:"isDefault"`
	// IsBackup 备用标记
	IsBackup bool `json:"isBackup"`
	// HasKey 是否已配置密钥
	HasKey bool `json:"hasKey"`
}

// fingerprintModeOption 是可选运行模式（端点名称 + 模型 + 思考 打包 · 每个模式一个「跑」入口）。
type fingerprintModeOption struct {
	// ModeID 模式身份
	ModeID string `json:"modeId"`
	// EndpointName 端点名称（LLM API 池 displayName）
	EndpointName string `json:"endpointName"`
	// Model 模型名
	Model string `json:"model"`
	// Thinking 思考强度（low / high / max）
	Thinking string `json:"thinking"`
	// Label 模式计划文本（端点名称：模型：思考）
	Label string `json:"label"`
	// IsDefault 默认模式标记
	IsDefault bool `json:"isDefault"`
	// IsBackup 备用模式标记
	IsBackup bool `json:"isBackup"`
}

// fingerprintMethodOption 是方法 / 参考库信息（替代旧 refs / presets）。
type fingerprintMethodOption struct {
	// Protocol 协议标识（dubias/v1）
	Protocol string `json:"protocol"`
	// Name 方法显示名
	Name string `json:"name"`
	// DataReady 参考库在位且可解析
	DataReady bool `json:"dataReady"`
	// DataBuiltAt 参考库构建时刻
	DataBuiltAt string `json:"dataBuiltAt,omitempty"`
	// ModelCount 参考库模型数
	ModelCount int `json:"modelCount,omitempty"`
	// DataDir 参考库目录
	DataDir string `json:"dataDir,omitempty"`
	// DataError 参考库问题（缺件 / 解析失败）
	DataError string `json:"dataError,omitempty"`
	// Challenges 每轮挑战数
	Challenges int `json:"challenges"`
}

// fingerprintOptionsResponse 是 GET /api/v1/fingerprint/options 的响应体。
type fingerprintOptionsResponse struct {
	// OK 受理标志
	OK bool `json:"ok"`
	// Endpoints 端点池（不含密钥 · 保留兼容）
	Endpoints []fingerprintEndpointOption `json:"endpoints"`
	// Modes 运行模式清单（端点名称 + 模型 + 思考——面板按模式逐个跑）
	Modes []fingerprintModeOption `json:"modes"`
	// Method 方法 / 参考库信息
	Method fingerprintMethodOption `json:"method"`
}

// fingerprintRunResponse 是 POST /api/v1/fingerprint/run 的响应体。
type fingerprintRunResponse struct {
	// OK 受理标志
	OK bool `json:"ok"`
	// RunID 任务 id（轮询 GET /api/v1/fingerprint/run?id=）
	RunID string `json:"runId"`
	// Total 总请求数
	Total int `json:"total"`
	// Model 实际模型
	Model string `json:"model"`
}

// fingerprintRunView 是 GET /api/v1/fingerprint/run 的响应体。
type fingerprintRunView struct {
	// OK 受理标志
	OK bool `json:"ok"`
	// ID 任务 id
	ID string `json:"id"`
	// State running | done | error | canceled
	State string `json:"state"`
	// Done 已完成样本数
	Done int `json:"done"`
	// Total 总样本数
	Total int `json:"total"`
	// Errors 请求失败数
	Errors int `json:"errors"`
	// Error 失败原因（state=error / canceled）
	Error string `json:"error,omitempty"`
	// Model 模型名
	Model string `json:"model,omitempty"`
	// Endpoint 端点显示名
	Endpoint string `json:"endpoint,omitempty"`
	// StartedAt 开始时间
	StartedAt string `json:"startedAt,omitempty"`
	// ElapsedMs 耗时
	ElapsedMs int64 `json:"elapsedMs,omitempty"`
	// Result 完成的指纹结果
	Result *llm.DubiasResult `json:"result,omitempty"`
}

// fingerprintJob 是一次指纹任务（进程内表，1 小时过期）。
type fingerprintJob struct {
	// mu 保护下面全部字段
	mu sync.Mutex
	// id 任务 id
	id string
	// state running | done | error | canceled
	state string
	// done 已完成样本数
	done int
	// total 总样本数
	total int
	// errors 请求失败数
	errors int
	// errMsg 失败原因
	errMsg string
	// model 模型名
	model string
	// endpointName 端点显示名
	endpointName string
	// configID 端点配置 id（落盘记录用）
	configID string
	// startedAt 开始时间
	startedAt time.Time
	// elapsedMs 完成耗时
	elapsedMs int64
	// cancel 取消函数
	cancel context.CancelFunc
	// result 完成的指纹结果
	result *llm.DubiasResult
}

// fingerprintRunKeep 是已进行过的测试记录保留上限（超出按写入时间删最旧）。
const fingerprintRunKeep = 200

// fingerprintRunRecord 是一次指纹测试的持久化记录（<DataRoot>/fingerprints/runs/<id>.json）。
type fingerprintRunRecord struct {
	// ID 任务 id
	ID string `json:"id"`
	// Protocol 协议标识（dubias/v1；旧记录为空）
	Protocol string `json:"protocol,omitempty"`
	// State done | error | canceled
	State string `json:"state"`
	// Model 模型名
	Model string `json:"model"`
	// Endpoint 端点显示名
	Endpoint string `json:"endpoint,omitempty"`
	// ConfigID 端点配置 id
	ConfigID string `json:"configId,omitempty"`
	// StartedAt 开始时间（RFC3339）
	StartedAt string `json:"startedAt,omitempty"`
	// FinishedAt 结束时间（RFC3339）
	FinishedAt string `json:"finishedAt,omitempty"`
	// ElapsedMs 耗时
	ElapsedMs int64 `json:"elapsedMs,omitempty"`
	// Done 已完成样本数
	Done int `json:"done"`
	// Total 总样本数
	Total int `json:"total"`
	// Errors 请求失败数
	Errors int `json:"errors"`
	// Error 失败原因（state=error / canceled）
	Error string `json:"error,omitempty"`
	// Result 完成的指纹结果
	Result *llm.DubiasResult `json:"result,omitempty"`
}

// fingerprintRunSummary 是 GET /api/v1/fingerprint/runs 的列表项（不含候选明细）。
type fingerprintRunSummary struct {
	// ID 任务 id
	ID string `json:"id"`
	// State done | error | canceled
	State string `json:"state"`
	// Model 模型名
	Model string `json:"model"`
	// Endpoint 端点显示名
	Endpoint string `json:"endpoint,omitempty"`
	// StartedAt 开始时间（RFC3339）
	StartedAt string `json:"startedAt,omitempty"`
	// FinishedAt 结束时间（RFC3339）
	FinishedAt string `json:"finishedAt,omitempty"`
	// ElapsedMs 耗时
	ElapsedMs int64 `json:"elapsedMs,omitempty"`
	// Done 已完成样本数
	Done int `json:"done"`
	// Total 总样本数
	Total int `json:"total"`
	// Errors 请求失败数
	Errors int `json:"errors"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
	// Decision 判定（scored / partial / unscorable / not_model）
	Decision string `json:"decision,omitempty"`
	// Prediction 首选模型
	Prediction string `json:"prediction,omitempty"`
	// PredictionName 首选显示名
	PredictionName string `json:"predictionName,omitempty"`
	// Probability 首选闭集概率
	Probability *float64 `json:"probability,omitempty"`
}

// fingerprintRunsResponse 是 GET /api/v1/fingerprint/runs 的响应体。
type fingerprintRunsResponse struct {
	// OK 受理标志
	OK bool `json:"ok"`
	// Runs 已进行过的测试记录（最新在前）
	Runs []fingerprintRunSummary `json:"runs"`
}

// fingerprintRunsDir 是已进行过的测试记录的落盘目录（<DataRoot>/fingerprints/runs）。
func (d *Deps) fingerprintRunsDir() string {
	if d.DataRoot == "" {
		return ""
	}
	return filepath.Join(d.DataRoot, "fingerprints", "runs")
}

// fingerprintRunFileSafe 判 run id 能否直接当文件名（防路径穿越）。
func fingerprintRunFileSafe(id string) bool {
	if id == "" || strings.Contains(id, "..") {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

// terminalRecordLocked 构造终态记录（调用方已持 j.mu；不改 job 状态）。
func (j *fingerprintJob) terminalRecordLocked(state, errMsg string, result *llm.DubiasResult) fingerprintRunRecord {
	rec := fingerprintRunRecord{
		ID:        j.id,
		Protocol:  llm.DubiasProtocol,
		State:     state,
		Model:     j.model,
		Endpoint:  j.endpointName,
		ConfigID:  j.configID,
		StartedAt: j.startedAt.Format(time.RFC3339),
		ElapsedMs: j.elapsedMs,
		Done:      j.done,
		Total:     j.total,
		Errors:    j.errors,
		Error:     errMsg,
		Result:    result,
	}
	if !j.startedAt.IsZero() && j.elapsedMs > 0 {
		rec.FinishedAt = j.startedAt.Add(time.Duration(j.elapsedMs) * time.Millisecond).Format(time.RFC3339)
	}
	return rec
}

// recordSnapshot 取终态快照（running / 空状态 = ok false）。
func (j *fingerprintJob) recordSnapshot() (fingerprintRunRecord, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state == "" || j.state == "running" {
		return fingerprintRunRecord{}, false
	}
	return j.terminalRecordLocked(j.state, j.errMsg, j.result), true
}

// persistFingerprintRun 把一条测试记录原子落盘（tmp + rename）。
func (d *Deps) persistFingerprintRun(rec fingerprintRunRecord) error {
	dir := d.fingerprintRunsDir()
	if dir == "" {
		return fmt.Errorf("数据根未绑定")
	}
	if !fingerprintRunFileSafe(rec.ID) {
		return fmt.Errorf("run id 非法: %s", rec.ID)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, rec.ID+".json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	d.pruneFingerprintRuns(dir)
	return nil
}

// pruneFingerprintRuns 超出保留上限时按写入时间删最旧（fingerprintRunKeep）。
func (d *Deps) pruneFingerprintRuns(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type runItem struct {
		name string
		mod  time.Time
	}
	items := make([]runItem, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, runItem{name: entry.Name(), mod: info.ModTime()})
	}
	if len(items) <= fingerprintRunKeep {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	remove := len(items) - fingerprintRunKeep
	for i := 0; i < remove; i++ {
		_ = os.Remove(filepath.Join(dir, items[i].name))
	}
}

// loadFingerprintRuns 读全部已进行过的 Dubias 测试记录（最新在前；坏文件跳过并出声；旧协议记录跳过）。
func (d *Deps) loadFingerprintRuns() []fingerprintRunRecord {
	dir := d.fingerprintRunsDir()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]fingerprintRunRecord, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			d.log(2, "模型指纹记录读取失败: "+entry.Name()+" — "+err.Error())
			continue
		}
		var rec fingerprintRunRecord
		if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" {
			d.log(2, "模型指纹记录解析失败: "+entry.Name())
			continue
		}
		if rec.Protocol != llm.DubiasProtocol {
			continue // 旧 one-token/v1 记录：留在盘上，换方法后不再列出
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, _ := time.Parse(time.RFC3339, out[i].StartedAt)
		tj, _ := time.Parse(time.RFC3339, out[j].StartedAt)
		if ti.Equal(tj) {
			return out[i].ID > out[j].ID
		}
		return ti.After(tj)
	})
	return out
}

// loadFingerprintRunRecord 按 id 读一条持久记录（不存在 / 坏文件 / 旧协议 = nil）。
func (d *Deps) loadFingerprintRunRecord(id string) *fingerprintRunRecord {
	dir := d.fingerprintRunsDir()
	if dir == "" || !fingerprintRunFileSafe(id) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return nil
	}
	var rec fingerprintRunRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" {
		return nil
	}
	if rec.Protocol != llm.DubiasProtocol {
		return nil
	}
	return &rec
}

// fingerprintRunSummaryOf 记录 → 列表摘要。
func fingerprintRunSummaryOf(rec fingerprintRunRecord) fingerprintRunSummary {
	s := fingerprintRunSummary{
		ID:         rec.ID,
		State:      rec.State,
		Model:      rec.Model,
		Endpoint:   rec.Endpoint,
		StartedAt:  rec.StartedAt,
		FinishedAt: rec.FinishedAt,
		ElapsedMs:  rec.ElapsedMs,
		Done:       rec.Done,
		Total:      rec.Total,
		Errors:     rec.Errors,
		Error:      rec.Error,
	}
	if rec.Result != nil {
		s.Decision = rec.Result.Decision
		s.Prediction = rec.Result.Prediction
		s.PredictionName = rec.Result.PredictionName
		s.Probability = rec.Result.Probability
	}
	return s
}

// fingerprintRunViewFromRecord 持久记录 → 轮询响应形态（内存任务过期 / 宿主重启后的读回）。
func fingerprintRunViewFromRecord(rec fingerprintRunRecord) fingerprintRunView {
	return fingerprintRunView{
		OK:        true,
		ID:        rec.ID,
		State:     rec.State,
		Done:      rec.Done,
		Total:     rec.Total,
		Errors:    rec.Errors,
		Error:     rec.Error,
		Model:     rec.Model,
		Endpoint:  rec.Endpoint,
		StartedAt: rec.StartedAt,
		ElapsedMs: rec.ElapsedMs,
		Result:    rec.Result,
	}
}

// backfillFingerprintRuns 把内存任务表中已终态、盘上还没有的记录补写盘（lazy 回填）。
func (d *Deps) backfillFingerprintRuns() {
	dir := d.fingerprintRunsDir()
	if dir == "" {
		return
	}
	d.fingerprintMu.Lock()
	jobs := make([]*fingerprintJob, 0, len(d.fingerprintJobs))
	for _, job := range d.fingerprintJobs {
		jobs = append(jobs, job)
	}
	d.fingerprintMu.Unlock()
	for _, job := range jobs {
		rec, ok := job.recordSnapshot()
		if !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, rec.ID+".json")); err == nil {
			continue
		}
		if err := d.persistFingerprintRun(rec); err != nil {
			d.log(2, "模型指纹记录回填失败："+rec.ID+" — "+err.Error())
		}
	}
}

// handleFingerprintRuns 服务 GET /api/v1/fingerprint/runs——已进行过的测试记录（持久化 · 全局共享 · 最新在前）。
func (d *Deps) handleFingerprintRuns(w http.ResponseWriter, r *http.Request) {
	d.backfillFingerprintRuns()
	records := d.loadFingerprintRuns()
	out := make([]fingerprintRunSummary, 0, len(records))
	for _, rec := range records {
		out = append(out, fingerprintRunSummaryOf(rec))
	}
	writeJSON(w, fingerprintRunsResponse{OK: true, Runs: out})
}

// fingerprintJobByID 取任务（nil = 不存在）。
func (d *Deps) fingerprintJobByID(id string) *fingerprintJob {
	d.fingerprintMu.Lock()
	defer d.fingerprintMu.Unlock()
	return d.fingerprintJobs[id]
}

// newFingerprintRunID 生成任务 id（fp-<unix>-<4hex>）。
func newFingerprintRunID() string {
	var buf [2]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("fp-%d-%s", time.Now().Unix(), hex.EncodeToString(buf[:]))
}

// fingerprintCatConfig 读某猫的 cat.cfg（非法 key / 读失败 = nil）。
func (d *Deps) fingerprintCatConfig(catKey string) *config.CatCfg {
	if catKey == "" || !config.IsSafeCatKey(catKey) {
		return nil
	}
	cfg, err := config.LoadCatCfg(d.catCfgPath(catKey))
	if err != nil {
		return nil
	}
	return cfg
}

// fingerprintMethodInfo 组装方法 / 参考库信息。
func (d *Deps) fingerprintMethodInfo() fingerprintMethodOption {
	meta := llm.DubiasDataInfo(d.DataRoot)
	return fingerprintMethodOption{
		Protocol:    llm.DubiasProtocol,
		Name:        llm.DubiasName,
		DataReady:   meta.Ready,
		DataBuiltAt: meta.BuiltAt,
		ModelCount:  meta.ModelCount,
		DataDir:     meta.DataDir,
		DataError:   meta.Error,
		Challenges:  llm.DubiasChallenges,
	}
}

// handleFingerprintOptions 服务 GET /api/v1/fingerprint/options。
func (d *Deps) handleFingerprintOptions(w http.ResponseWriter, r *http.Request) {
	endpoints := make([]fingerprintEndpointOption, 0, 8)
	if d.LLMStore != nil {
		for _, cfg := range d.LLMStore.Configs() {
			secret := d.LLMStore.Secret(cfg.APIConfigID)
			endpoints = append(endpoints, fingerprintEndpointOption{
				APIConfigID:  cfg.APIConfigID,
				DisplayName:  cfg.DisplayName,
				Endpoint:     cfg.Endpoint,
				DefaultModel: cfg.DefaultModel,
				IsDefault:    cfg.IsDefault,
				IsBackup:     cfg.IsBackup,
				HasKey:       secret != "",
			})
		}
	}
	d.EnsureDefaultMode()
	modes := make([]fingerprintModeOption, 0, 4)
	if d.LlmModeStore != nil {
		for _, mode := range d.LlmModeStore.Configs() {
			modes = append(modes, fingerprintModeOption{
				ModeID:       mode.ModeID,
				EndpointName: mode.EndpointName,
				Model:        mode.Model,
				Thinking:     mode.Thinking,
				Label:        mode.Label(),
				IsDefault:    mode.IsDefault,
				IsBackup:     mode.IsBackup,
			})
		}
	}
	writeJSON(w, fingerprintOptionsResponse{
		OK:        true,
		Endpoints: endpoints,
		Modes:     modes,
		Method:    d.fingerprintMethodInfo(),
	})
}

// handleFingerprintRun 服务 POST /api/v1/fingerprint/run。
func (d *Deps) handleFingerprintRun(w http.ResponseWriter, r *http.Request) {
	fields, ok := readBodyFields(r)
	if !ok {
		writeErr(w, "body 非 JSON")
		return
	}
	if d.LLMStore == nil {
		writeErr(w, "端点池未绑定")
		return
	}
	configID := strings.TrimSpace(fieldString(fields, "configId"))
	model := strings.TrimSpace(fieldString(fields, "model"))
	catKey := strings.TrimSpace(fieldString(fields, "cat"))
	modeID := strings.TrimSpace(fieldString(fields, "modeId"))

	var found *config.LlmAPIConfig
	modeEffort := ""
	if modeID != "" {
		// 按运行模式跑：modeId → 模式（端点名称 + 模型 + 思考）→ 端点池按 displayName 解析
		if d.LlmModeStore == nil {
			writeErr(w, "运行模式池未绑定")
			return
		}
		mode, exists := d.LlmModeStore.TryGet(modeID)
		if !exists {
			writeErr(w, "运行模式不存在: "+modeID)
			return
		}
		cfg, exists := d.LLMStore.FindByDisplayName(mode.EndpointName)
		if !exists {
			writeErr(w, "运行模式的端点不在 LLM API 池: "+mode.EndpointName)
			return
		}
		found = &cfg
		configID = cfg.APIConfigID
		if model == "" {
			model = mode.Model
		}
		modeEffort = mode.Thinking
	} else if configID != "" {
		cfg, exists := d.LLMStore.TryGet(configID)
		if !exists {
			writeErr(w, "端点不存在: "+configID)
			return
		}
		found = &cfg
	} else {
		if catCfg := d.fingerprintCatConfig(catKey); catCfg != nil && catCfg.APIConfigID != "" {
			if cfg, exists := d.LLMStore.TryGet(catCfg.APIConfigID); exists {
				found = &cfg
			}
		}
		if found == nil {
			for _, cfg := range d.LLMStore.Configs() {
				if cfg.IsDefault {
					copied := cfg
					found = &copied
					break
				}
			}
		}
		if found == nil {
			for _, cfg := range d.LLMStore.Configs() {
				copied := cfg
				found = &copied
				break
			}
		}
		if found == nil {
			writeErr(w, "端点池为空——先在管理面板配置 LLM API")
			return
		}
	}
	if model == "" {
		model = found.DefaultModel
	}
	if model == "" {
		writeErr(w, "模型为空——请填写模型名")
		return
	}
	if strings.TrimSpace(found.Endpoint) == "" {
		writeErr(w, "端点地址为空: "+found.DisplayName)
		return
	}
	meta := llm.DubiasDataInfo(d.DataRoot)
	if !meta.Ready {
		writeErr(w, "Dubias 参考数据未就位——"+(meta.Error+" "+meta.DataDir))
		return
	}

	total := llm.DubiasChallenges
	id := newFingerprintRunID()
	ctx, cancel := context.WithCancel(context.Background())
	job := &fingerprintJob{
		id:           id,
		state:        "running",
		total:        total,
		model:        model,
		endpointName: found.DisplayName,
		configID:     found.APIConfigID,
		startedAt:    time.Now(),
		cancel:       cancel,
	}

	d.fingerprintMu.Lock()
	if d.fingerprintJobs == nil {
		d.fingerprintJobs = make(map[string]*fingerprintJob)
	}
	for key, existing := range d.fingerprintJobs {
		existing.mu.Lock()
		expired := existing.state != "running" && time.Since(existing.startedAt) > time.Hour
		running := existing.state == "running"
		existingID := existing.id
		existing.mu.Unlock()
		if expired {
			delete(d.fingerprintJobs, key)
			continue
		}
		if running {
			d.fingerprintMu.Unlock()
			cancel()
			writeErr(w, "已有指纹任务在跑（"+existingID+"）——等它完成或取消后再开")
			return
		}
	}
	d.fingerprintJobs[id] = job
	d.fingerprintMu.Unlock()

	apiKey := d.LLMStore.Secret(found.APIConfigID)
	endpoint := found.Endpoint
	displayName := found.DisplayName
	dataRoot := d.DataRoot
	d.log(1, "模型指纹开始："+id+" · "+displayName+" · "+model+" · "+llm.DubiasProtocol)

	go func() {
		result, err := fingerprintRunFn(ctx, llm.DubiasRunOptions{
			Endpoint: endpoint,
			APIKey:   apiKey,
			Model:    model,
			DataRoot: dataRoot,
			Effort:   modeEffort,
			OnProgress: func(done, total, errors int) {
				job.mu.Lock()
				job.done = done
				job.total = total
				job.errors = errors
				job.mu.Unlock()
			},
		})
		job.mu.Lock()
		job.elapsedMs = time.Since(job.startedAt).Milliseconds()
		if err != nil {
			outcome, msg := "error", err.Error()
			if ctx.Err() != nil {
				outcome, msg = "canceled", "已取消"
			}
			rec := job.terminalRecordLocked(outcome, msg, nil)
			job.mu.Unlock()
			// 先落盘再翻内存状态——客户端看到终态时盘上记录已就位
			if perr := d.persistFingerprintRun(rec); perr != nil {
				d.log(2, "模型指纹记录落盘失败："+rec.ID+" — "+perr.Error())
			}
			job.mu.Lock()
			job.state, job.errMsg = outcome, msg
			job.mu.Unlock()
			d.log(2, "模型指纹失败："+id+" — "+err.Error())
			return
		}
		job.result = result
		job.done = job.total
		rec := job.terminalRecordLocked("done", "", result)
		job.mu.Unlock()
		if perr := d.persistFingerprintRun(rec); perr != nil {
			d.log(2, "模型指纹记录落盘失败："+rec.ID+" — "+perr.Error())
		}
		job.mu.Lock()
		job.state = "done"
		job.mu.Unlock()
		decision := ""
		if result != nil {
			decision = result.Decision
		}
		d.log(1, "模型指纹完成："+id+" · "+model+" · "+decision+" · "+fmt.Sprintf("%d ms", rec.ElapsedMs))
	}()

	writeJSON(w, fingerprintRunResponse{OK: true, RunID: id, Total: total, Model: model})
}

// handleFingerprintRunGet 服务 GET /api/v1/fingerprint/run?id=<id>。
func (d *Deps) handleFingerprintRunGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "缺 id")
		return
	}
	job := d.fingerprintJobByID(id)
	if job == nil {
		// 内存任务已过期 / 宿主重启 → 从盘上持久记录读回（已进行过的测试不丢）
		if rec := d.loadFingerprintRunRecord(id); rec != nil {
			writeJSON(w, fingerprintRunViewFromRecord(*rec))
			return
		}
		writeErr(w, "任务不存在或已过期: "+id)
		return
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	view := fingerprintRunView{
		OK:        true,
		ID:        job.id,
		State:     job.state,
		Done:      job.done,
		Total:     job.total,
		Errors:    job.errors,
		Error:     job.errMsg,
		Model:     job.model,
		Endpoint:  job.endpointName,
		StartedAt: job.startedAt.Format(time.RFC3339),
		ElapsedMs: job.elapsedMs,
		Result:    job.result,
	}
	if job.state == "running" {
		view.ElapsedMs = time.Since(job.startedAt).Milliseconds()
	}
	writeJSON(w, view)
}

// handleFingerprintCancel 服务 POST /api/v1/fingerprint/cancel {id}。
func (d *Deps) handleFingerprintCancel(w http.ResponseWriter, r *http.Request) {
	fields, ok := readBodyFields(r)
	if !ok {
		writeErr(w, "body 非 JSON")
		return
	}
	id := strings.TrimSpace(fieldString(fields, "id"))
	if id == "" {
		writeErr(w, "缺 id")
		return
	}
	job := d.fingerprintJobByID(id)
	if job == nil {
		writeErr(w, "任务不存在或已过期: "+id)
		return
	}
	job.mu.Lock()
	if job.state == "running" && job.cancel != nil {
		job.cancel()
	}
	job.mu.Unlock()
	writeJSON(w, okResponse{OK: true})
}

// RegisterFingerprintRoutes 登记模型指纹五条端点（管理面与对话页共用）。
func RegisterFingerprintRoutes(mux *http.ServeMux, d *Deps) {
	mux.HandleFunc("GET /api/v1/fingerprint/options", d.handleFingerprintOptions)
	mux.HandleFunc("POST /api/v1/fingerprint/run", d.handleFingerprintRun)
	mux.HandleFunc("GET /api/v1/fingerprint/runs", d.handleFingerprintRuns)
	mux.HandleFunc("GET /api/v1/fingerprint/run", d.handleFingerprintRunGet)
	mux.HandleFunc("POST /api/v1/fingerprint/cancel", d.handleFingerprintCancel)
}
