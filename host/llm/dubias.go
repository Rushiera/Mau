package llm

// 模型指纹——Dubias 整数序列指纹（lm.ikale.io · Ikaleio/dubias · MIT · SDK github.com/Ikaleio/dubias/sdk/go）。
//
// 判据：让模型写 ~300 个 1–355 的整数（每轮 3 道挑战，292–332 个/道，11 语种随机）；
// 输出分布 + 位置块 + 末位数字 → 与公开参考库（89 模型 · built 2026-12-22）比对 → 排名的闭环概率。
// 官方口径：封闭集排名，库外模型也可能拿到「最接近候选」，只作研究参考。
//
// 数据：<DataRoot>/fingerprints/dubias/{unified_bank.json, shared_detector.bin}
//       （来自 https://github.com/Ikaleio/dubias data/ · MIT；SDK 的 Load 本地目录模式，无网络无缓存）。
//
// 边界：只走 OpenAI 兼容 chat/completions（非流式，Bearer 鉴权）；不判版本真伪（只是闭集排名）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
)

const (
	// DubiasProtocol 本包采集的指纹协议标识。
	DubiasProtocol = "dubias/v1"
	// DubiasName 方法显示名。
	DubiasName = "Dubias 整数序列指纹"
	// DubiasChallenges 每轮挑战数（SDK 固定 1–3；一轮完整置信需要 3 道）。
	DubiasChallenges = 3
	// DubiasRequestTimeout 单道挑战请求超时（长序列回答较慢）。
	DubiasRequestTimeout = 180 * time.Second
	// DubiasCandidateLimit 结果里保留的候选条数（按分数降序；全量在 CandidatesTotal）。
	DubiasCandidateLimit = 12
)

// DubiasDataDir 返回 Dubias 参考库数据目录（<DataRoot>/fingerprints/dubias）。
func DubiasDataDir(dataRoot string) string {
	root := strings.TrimSpace(dataRoot)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "fingerprints", "dubias")
}

// DubiasDataMeta 描述数据根下 Dubias 参考库的就位状态（Options 面用）。
type DubiasDataMeta struct {
	// DataDir 参考库目录
	DataDir string `json:"dataDir,omitempty"`
	// Ready 两件文件在位且后台可解析
	Ready bool `json:"ready"`
	// BuiltAt 库构建时刻（unified_bank.json built_at）
	BuiltAt string `json:"builtAt,omitempty"`
	// ModelCount 库内模型数
	ModelCount int `json:"modelCount,omitempty"`
	// Missing 缺失文件名（逗号分隔）
	Missing string `json:"missing,omitempty"`
	// Error 错误原因（空 = 正常）
	Error string `json:"error,omitempty"`
}

// dubiasBankFiles 是 SDK Load 本地目录模式需要的两个文件。
var dubiasBankFiles = []string{"unified_bank.json", "shared_detector.bin"}

// dubiasMetaCache 缓存 DubiasDataInfo 的解析结果（按目录 + 库文件签名；进程内一次）。
var dubiasMetaCache struct {
	mu   sync.Mutex
	dir  string
	sig  string
	meta DubiasDataMeta
}

// dubiasBankSig 取 unified_bank.json 的尺寸 + 修改时刻签名（文件不在了 = 空串）。
func dubiasBankSig(dir string) string {
	info, err := os.Stat(filepath.Join(dir, "unified_bank.json"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}

// DubiasDataInfo 读数据根下 Dubias 参考库的状态（在位 / 构建日期 / 模型数）。
func DubiasDataInfo(dataRoot string) DubiasDataMeta {
	dir := DubiasDataDir(dataRoot)
	if dir == "" {
		return DubiasDataMeta{Error: "数据根未绑定"}
	}
	sig := dubiasBankSig(dir)
	dubiasMetaCache.mu.Lock()
	if dubiasMetaCache.dir == dir && dubiasMetaCache.sig == sig {
		meta := dubiasMetaCache.meta
		dubiasMetaCache.mu.Unlock()
		return meta
	}
	dubiasMetaCache.mu.Unlock()

	meta := DubiasDataMeta{DataDir: dir}
	var missing []string
	for _, name := range dubiasBankFiles {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		meta.Missing = strings.Join(missing, ", ")
		meta.Error = "Dubias 参考数据缺失：" + meta.Missing
	} else {
		raw, err := os.ReadFile(filepath.Join(dir, "unified_bank.json"))
		if err != nil {
			meta.Error = "unified_bank.json 读取失败: " + err.Error()
		} else {
			var bank struct {
				BuiltAt string            `json:"built_at"`
				Models  []json.RawMessage `json:"models"`
			}
			if err := json.Unmarshal(raw, &bank); err != nil {
				meta.Error = "unified_bank.json 解析失败: " + err.Error()
			} else {
				meta.Ready = true
				meta.BuiltAt = bank.BuiltAt
				meta.ModelCount = len(bank.Models)
			}
		}
	}
	dubiasMetaCache.mu.Lock()
	dubiasMetaCache.dir = dir
	dubiasMetaCache.sig = sig
	dubiasMetaCache.meta = meta
	dubiasMetaCache.mu.Unlock()
	return meta
}

// dubiasDetectorCache 缓存已加载的 Detector（进程内单例 · 按数据目录）。
var dubiasDetectorCache struct {
	mu  sync.Mutex
	dir string
	det *lmfpd.Detector
}

// LoadDubiasDetector 加载（并缓存）Dubias 参考库 + 检测器（本地目录模式 · 无网络）。
func LoadDubiasDetector(ctx context.Context, dataRoot string) (*lmfpd.Detector, error) {
	dir := DubiasDataDir(dataRoot)
	if dir == "" {
		return nil, errors.New("数据根未绑定")
	}
	dubiasDetectorCache.mu.Lock()
	defer dubiasDetectorCache.mu.Unlock()
	if dubiasDetectorCache.dir == dir && dubiasDetectorCache.det != nil {
		return dubiasDetectorCache.det, nil
	}
	for _, name := range dubiasBankFiles {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return nil, fmt.Errorf("Dubias 参考数据缺失：%s（目录 %s）", name, dir)
		}
	}
	det, err := lmfpd.Load(ctx, lmfpd.LoadOptions{Sources: []string{dir}})
	if err != nil {
		return nil, fmt.Errorf("Dubias 参考库加载失败: %w", err)
	}
	dubiasDetectorCache.dir = dir
	dubiasDetectorCache.det = det
	return det, nil
}

// DubiasSampleSummary 是一道挑战的回答摘要（不含数字正文）。
type DubiasSampleSummary struct {
	// Index 挑战序号（0..2）
	Index int `json:"index"`
	// State complete | truncated | failed | cancelled
	State string `json:"state"`
	// Count 有效数字数（截到 ExpectedCount）
	Count int `json:"count"`
	// ExpectedCount 题目要求的数字个数
	ExpectedCount int `json:"expectedCount"`
	// FirstByteMs 首个响应字节耗时（毫秒）
	FirstByteMs *int64 `json:"firstByteMs,omitempty"`
	// ResponseModel 端点回包里的 model 字段
	ResponseModel string `json:"responseModel,omitempty"`
	// Error 失败原因（state=failed / cancelled）
	Error string `json:"error,omitempty"`
}

// DubiasCandidate 是参考库里的一个候选模型排名项。
type DubiasCandidate struct {
	// Model 模型 id
	Model string `json:"model"`
	// DisplayName 显示名
	DisplayName string `json:"displayName"`
	// Family 家族 id
	Family string `json:"family"`
	// FamilyName 家族名
	FamilyName string `json:"familyName"`
	// Score 排名分（越大越接近）
	Score float64 `json:"score"`
	// Probability 闭集概率（仅 scored 时给出）
	Probability *float64 `json:"probability,omitempty"`
}

// DubiasDiagnostic 是一道回答的解析诊断。
type DubiasDiagnostic struct {
	Index              int  `json:"index"`
	ParsedNumbers      int  `json:"parsedNumbers"`
	MinimumNumbers     int  `json:"minimumNumbers"`
	Accepted           bool `json:"accepted"`
	RawOutOfRangeCount int  `json:"rawOutOfRangeCount"`
}

// DubiasSequence 是序列形状检查（像不像语言模型写的数字序列）。
type DubiasSequence struct {
	Autocorrelation float64 `json:"autocorrelation"`
	SmallStepShare  float64 `json:"smallStepShare"`
	ModelLike       bool    `json:"modelLike"`
}

// DubiasEvidence 是判定依据说明。
type DubiasEvidence struct {
	Insufficient bool   `json:"insufficient"`
	Label        string `json:"label"`
	Reason       string `json:"reason"`
	Method       string `json:"method"`
}

// DubiasResult 是一轮 Dubias 指纹的结果（落盘 / 回执共用）。
type DubiasResult struct {
	// Protocol 协议标识（dubias/v1）
	Protocol string `json:"protocol"`
	// DataBuiltAt 参考库构建时刻
	DataBuiltAt string `json:"dataBuiltAt,omitempty"`
	// Decision scored | partial | unscorable | not_model
	Decision string `json:"decision,omitempty"`
	// Prediction 首选模型 id
	Prediction string `json:"prediction,omitempty"`
	// PredictionName 首选显示名
	PredictionName string `json:"predictionName,omitempty"`
	// FamilyPrediction 首选家族 id
	FamilyPrediction string `json:"familyPrediction,omitempty"`
	// FamilyPredictionName 首选家族名
	FamilyPredictionName string `json:"familyPredictionName,omitempty"`
	// Probability 首选的闭集概率（仅 scored）
	Probability *float64 `json:"probability,omitempty"`
	// ProbabilityStatus 概率状态（reference_calibrated / unavailable）
	ProbabilityStatus string `json:"probabilityStatus,omitempty"`
	// RankingScore 首选排名分
	RankingScore *float64 `json:"rankingScore,omitempty"`
	// Candidates 候选排名（前 DubiasCandidateLimit 条）
	Candidates []DubiasCandidate `json:"candidates,omitempty"`
	// CandidatesTotal 候选总数（参考库规模）
	CandidatesTotal int `json:"candidatesTotal,omitempty"`
	// UsedOutputs 有效回答数（0..3）
	UsedOutputs int `json:"usedOutputs"`
	// Diagnostics 逐回答解析诊断
	Diagnostics []DubiasDiagnostic `json:"diagnostics,omitempty"`
	// Samples 逐回答摘要
	Samples []DubiasSampleSummary `json:"samples,omitempty"`
	// Sequence 序列形状检查
	Sequence *DubiasSequence `json:"sequence,omitempty"`
	// Evidence 判定依据
	Evidence DubiasEvidence `json:"evidence"`
	// RoundError 本轮无排名时的原因（SDK DetectResult.Error）
	RoundError string `json:"roundError,omitempty"`
}

// DubiasRunOptions 是一轮 Dubias 指纹的执行参数。
type DubiasRunOptions struct {
	// Endpoint 端点地址（base 或完整 /chat/completions）
	Endpoint string
	// APIKey 端密钥（只进出站 Authorization 头）
	APIKey string
	// Model 模型名
	Model string
	// DataRoot 数据根（<DataRoot>/fingerprints/dubias 参考库）
	DataRoot string
	// Effort 推理档位（空 = 不发）
	Effort string
	// Timeout 单道挑战超时（0 = 默认 180s）
	Timeout time.Duration
	// OnProgress 进度回调（已完成回答数 / 总数 / 失败数）
	OnProgress func(done, total, errors int)
}

// RunDubiasFingerprint 对端点跑一轮 Dubias 整数序列指纹（3 道挑战 → 排名）。
//
// 失败语义：配置 / 数据缺件 → 返回 error；单道回答失败记在 Samples（不影响其它道）；
// 上下文取消 → 返回 ctx.Err()；有效回答不足 → 正常返回（Decision=unscorable 等）。
func RunDubiasFingerprint(ctx context.Context, opt DubiasRunOptions) (*DubiasResult, error) {
	if strings.TrimSpace(opt.Endpoint) == "" {
		return nil, errors.New("端点为空")
	}
	if strings.TrimSpace(opt.Model) == "" {
		return nil, errors.New("模型为空")
	}
	if strings.TrimSpace(opt.APIKey) == "" {
		return nil, errors.New("端点未配置 API key（Dubias 指纹需要带密钥请求）")
	}
	det, err := LoadDubiasDetector(ctx, opt.DataRoot)
	if err != nil {
		return nil, err
	}
	baseURL := DeriveChatEndpoint(opt.Endpoint)
	if baseURL == "" {
		return nil, errors.New("端点无法解析")
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DubiasRequestTimeout
	}
	states := make([]string, DubiasChallenges)
	cfg := lmfpd.DetectConfig{
		BaseURL:  baseURL,
		APIKey:   opt.APIKey,
		Model:    opt.Model,
		API:      lmfpd.APIChatCompletions,
		Effort:   strings.TrimSpace(opt.Effort),
		NoStream: true,
		Count:    DubiasChallenges,
		Parallel: DubiasChallenges,
		Timeout:  timeout,
	}
	res, err := det.Detect(ctx, cfg, lmfpd.OnSample(func(index int, sample lmfpd.Sample) {
		if index < 0 || index >= len(states) {
			return
		}
		states[index] = sample.State
		if opt.OnProgress == nil {
			return
		}
		done, errs := 0, 0
		for _, st := range states {
			switch st {
			case "complete", "truncated":
				done++
			case "failed":
				done++
				errs++
			case "cancelled":
				done++
			}
		}
		opt.OnProgress(done, DubiasChallenges, errs)
	}))
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return dubiasResultFromDetect(det, res), nil
}

// dubiasResultFromDetect 把 SDK 的 DetectResult 折成 DubiasResult（省略回答正文）。
func dubiasResultFromDetect(det *lmfpd.Detector, res *lmfpd.DetectResult) *DubiasResult {
	out := &DubiasResult{Protocol: DubiasProtocol}
	if det != nil {
		out.DataBuiltAt = det.BuiltAt()
	}
	if res == nil {
		return out
	}
	if res.Error != nil {
		out.RoundError = *res.Error
	}
	for i, s := range res.Samples {
		item := DubiasSampleSummary{
			Index:         i,
			State:         s.State,
			Count:         s.Count,
			ExpectedCount: s.ExpectedCount,
			FirstByteMs:   s.FirstByteMs,
		}
		if s.ResponseModel != nil {
			item.ResponseModel = *s.ResponseModel
		}
		if s.Error != nil {
			item.Error = *s.Error
		}
		out.Samples = append(out.Samples, item)
	}
	a := res.Analysis
	if a == nil {
		return out
	}
	out.Decision = a.Decision
	out.Prediction = a.Prediction
	out.PredictionName = a.PredictionName
	out.FamilyPrediction = a.FamilyPrediction
	out.FamilyPredictionName = a.FamilyPredictionName
	out.Probability = a.Probability
	out.ProbabilityStatus = a.ProbabilityStatus
	out.RankingScore = a.RankingScore
	out.UsedOutputs = a.UsedOutputs
	out.Evidence = DubiasEvidence{
		Insufficient: a.Evidence.Insufficient,
		Label:        a.Evidence.Label,
		Reason:       a.Evidence.Reason,
		Method:       a.Evidence.Method,
	}
	for _, d := range a.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, DubiasDiagnostic{
			Index:              d.Index,
			ParsedNumbers:      d.ParsedNumbers,
			MinimumNumbers:     d.MinimumNumbers,
			Accepted:           d.Accepted,
			RawOutOfRangeCount: d.RawOutOfRangeCount,
		})
	}
	if a.Sequence != nil {
		out.Sequence = &DubiasSequence{
			Autocorrelation: a.Sequence.Autocorrelation,
			SmallStepShare:  a.Sequence.SmallStepShare,
			ModelLike:       a.Sequence.ModelLike,
		}
	}
	out.CandidatesTotal = len(a.Results)
	for i, r := range a.Results {
		if i >= DubiasCandidateLimit {
			break
		}
		out.Candidates = append(out.Candidates, DubiasCandidate{
			Model:       r.Model,
			DisplayName: r.DisplayName,
			Family:      r.Family,
			FamilyName:  r.FamilyName,
			Score:       r.Score,
			Probability: r.Probability,
		})
	}
	return out
}
