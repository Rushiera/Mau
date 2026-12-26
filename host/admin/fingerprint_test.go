package admin

// 模型指纹 HTTP 面测试（Dubias 整数序列 · 2026-12-26 换测试方式）。
// 执行器用 seam（fingerprintRunFn）注入——真库跑测在 host/llm/dubias_test.go。

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cathome5/host/config"
	"cathome5/host/llm"
)

// stubFingerprintRun 注入一轮指纹执行器（t.Cleanup 还原）。
func stubFingerprintRun(t *testing.T, fn func(context.Context, llm.DubiasRunOptions) (*llm.DubiasResult, error)) {
	t.Helper()
	orig := fingerprintRunFn
	fingerprintRunFn = fn
	t.Cleanup(func() { fingerprintRunFn = orig })
}

// seedDubiasMeta 在临时数据根里放一份最简 Dubias 库元数据（让 DubiasDataInfo Ready）。
func seedDubiasMeta(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "fingerprints", "dubias")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unified_bank.json"),
		[]byte(`{"built_at":"2026-12-22T07:32:45.044Z","models":[{"id":"m1"},{"id":"m2"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shared_detector.bin"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fpCannedDubiasResult 造一份可复现的 Dubias 结果（scored）。
func fpCannedDubiasResult() *llm.DubiasResult {
	prob := 0.87
	score := 1.2
	return &llm.DubiasResult{
		Protocol:             llm.DubiasProtocol,
		DataBuiltAt:          "2026-12-22T07:32:45.044Z",
		Decision:             "scored",
		Prediction:           "mock-model-x",
		PredictionName:       "mock-model-x",
		FamilyPrediction:     "gpt",
		FamilyPredictionName: "GPT",
		Probability:          &prob,
		ProbabilityStatus:    "reference_calibrated",
		RankingScore:         &score,
		Candidates: []llm.DubiasCandidate{
			{Model: "mock-model-x", DisplayName: "mock-model-x", Family: "gpt", FamilyName: "GPT", Score: 1.2, Probability: &prob},
			{Model: "mock-model-y", DisplayName: "mock-model-y", Family: "gpt", FamilyName: "GPT", Score: 0.4},
		},
		CandidatesTotal: 89,
		UsedOutputs:     3,
		Samples: []llm.DubiasSampleSummary{
			{Index: 0, State: "complete", Count: 300, ExpectedCount: 300},
			{Index: 1, State: "complete", Count: 310, ExpectedCount: 310},
			{Index: 2, State: "complete", Count: 292, ExpectedCount: 292},
		},
		Diagnostics: []llm.DubiasDiagnostic{{Index: 0, ParsedNumbers: 300, MinimumNumbers: 165, Accepted: true}},
		Sequence:    &llm.DubiasSequence{Autocorrelation: -0.6, SmallStepShare: 0.01, ModelLike: true},
		Evidence:    llm.DubiasEvidence{Label: "Calibrated ranking", Reason: "Confidence is a closed-set probability within the reference bank.", Method: "reference-calibrated-ranking"},
	}
}

// saveMockEndpointConfig 往 LLMStore 存一条 mock 端点配置。
func saveMockEndpointConfig(t *testing.T, deps *Deps) string {
	t.Helper()
	apiConfigID := "11111111-2222-3333-4444-555555555555"
	if err := deps.LLMStore.Save(config.LlmAPIConfig{
		SchemaVersion: 1,
		APIConfigID:   apiConfigID,
		DisplayName:   "mock 端点",
		APIType:       "ds",
		Endpoint:      "http://127.0.0.1:1/v1",
		DefaultModel:  "mock-model",
	}, "test-key"); err != nil {
		t.Fatalf("LLMStore.Save 失败: %v", err)
	}
	return apiConfigID
}

// TestFingerprintEndpoints 端到端：options → run → poll → 结果；旧 compare / match 端点已移除。
func TestFingerprintEndpoints(t *testing.T) {
	deps, root := newTestDeps(t)
	apiConfigID := saveMockEndpointConfig(t, deps)

	// 0) 数据未就位：options 报 DataReady=false；run 被拒
	rec := do(t, deps, http.MethodGet, "/api/v1/fingerprint/options", "")
	var options fingerprintOptionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &options); err != nil {
		t.Fatalf("options 解析失败: %v", err)
	}
	if !options.OK || options.Method.DataReady || options.Method.Protocol != llm.DubiasProtocol {
		t.Fatalf("未就位 options 不符: %+v", options)
	}
	rec = do(t, deps, http.MethodPost, "/api/v1/fingerprint/run", `{"configId":"`+apiConfigID+`"}`)
	if !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("缺数据应拒绝: %s", rec.Body.String())
	}

	// 1) 数据就位 + 注入执行器
	seedDubiasMeta(t, root)
	var gotOpts llm.DubiasRunOptions
	stubFingerprintRun(t, func(ctx context.Context, opt llm.DubiasRunOptions) (*llm.DubiasResult, error) {
		gotOpts = opt
		if opt.OnProgress != nil {
			opt.OnProgress(1, llm.DubiasChallenges, 0)
			opt.OnProgress(llm.DubiasChallenges, llm.DubiasChallenges, 0)
		}
		return fpCannedDubiasResult(), nil
	})
	rec = do(t, deps, http.MethodGet, "/api/v1/fingerprint/options", "")
	options = fingerprintOptionsResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &options); err != nil {
		t.Fatalf("options 解析失败: %v", err)
	}
	if !options.OK || len(options.Endpoints) != 1 || options.Endpoints[0].APIConfigID != apiConfigID {
		t.Fatalf("options endpoints 不符: %+v", options)
	}
	if !options.Endpoints[0].HasKey || !options.Endpoints[0].IsDefault {
		t.Errorf("endpoint 标记不符: %+v", options.Endpoints[0])
	}
	if !options.Method.DataReady || options.Method.ModelCount != 2 ||
		options.Method.DataBuiltAt != "2026-12-22T07:32:45.044Z" || options.Method.Challenges != llm.DubiasChallenges {
		t.Errorf("method 信息不符: %+v", options.Method)
	}

	// 2) run → 3 道挑战
	rec = do(t, deps, http.MethodPost, "/api/v1/fingerprint/run",
		`{"configId":"`+apiConfigID+`","model":"mock-model"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("run 状态码 %d: %s", rec.Code, rec.Body.String())
	}
	var runResp fingerprintRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("run 解析失败: %v", err)
	}
	if !runResp.OK || runResp.RunID == "" || runResp.Total != llm.DubiasChallenges || runResp.Model != "mock-model" {
		t.Fatalf("run 回执不符: %+v", runResp)
	}

	// 3) poll 到 done
	view := fpPollUntilDone(t, deps, runResp.RunID)
	if view.State != "done" {
		t.Fatalf("run 未完成: state=%s error=%s", view.State, view.Error)
	}
	if view.Done != llm.DubiasChallenges || view.Total != llm.DubiasChallenges || view.Errors != 0 {
		t.Errorf("进度字段不符: %+v", view)
	}
	if gotOpts.APIKey != "test-key" || gotOpts.Model != "mock-model" || gotOpts.DataRoot != root {
		t.Errorf("执行器入参不符: %+v", gotOpts)
	}
	if view.Result == nil || view.Result.Decision != "scored" || view.Result.Prediction != "mock-model-x" {
		t.Fatalf("结果不符: %+v", view.Result)
	}
	if view.Result.Probability == nil || *view.Result.Probability != 0.87 || len(view.Result.Candidates) != 2 {
		t.Errorf("结果字段不符: %+v", view.Result)
	}

	// 4) 旧 compare / match 端点已移除（未注册 → 404）
	for _, path := range []string{"/api/v1/fingerprint/compare", "/api/v1/fingerprint/match"} {
		rec = do(t, deps, http.MethodPost, path, `{"id":"x"}`)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s 应为 404，实得 %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// 5) 参数校验：不存在的 configId 具名拒绝
	rec = do(t, deps, http.MethodPost, "/api/v1/fingerprint/run", `{"configId":"no-such"}`)
	if !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("未知端点应拒绝: %s", rec.Body.String())
	}
}

// TestFingerprintRunPersist 验证：终态落盘 → 清内存（模拟宿主重启）→ 盘上读回 + runs 列表 + 旧协议记录被跳过。
func TestFingerprintRunPersist(t *testing.T) {
	deps, root := newTestDeps(t)
	apiConfigID := saveMockEndpointConfig(t, deps)
	seedDubiasMeta(t, root)
	stubFingerprintRun(t, func(ctx context.Context, opt llm.DubiasRunOptions) (*llm.DubiasResult, error) {
		return fpCannedDubiasResult(), nil
	})

	rec := do(t, deps, http.MethodPost, "/api/v1/fingerprint/run",
		`{"configId":"`+apiConfigID+`","model":"mock-model"}`)
	var runResp fingerprintRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil || !runResp.OK || runResp.RunID == "" {
		t.Fatalf("run 回执不符: %s", rec.Body.String())
	}
	view := fpPollUntilDone(t, deps, runResp.RunID)
	if view.State != "done" {
		t.Fatalf("run 未完成: state=%s error=%s", view.State, view.Error)
	}

	// 1) 终态落盘（<DataRoot>/fingerprints/runs/<id>.json）+ protocol 标记
	file := filepath.Join(root, "fingerprints", "runs", runResp.RunID+".json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("落盘文件不存在: %v", err)
	}
	var onDisk fingerprintRunRecord
	if err := json.Unmarshal(raw, &onDisk); err != nil || onDisk.Protocol != llm.DubiasProtocol {
		t.Fatalf("落盘 protocol 不符: %s", raw)
	}

	// 2) 清内存 job 表（模拟宿主重启 / 1 h 过期）
	deps.fingerprintMu.Lock()
	deps.fingerprintJobs = nil
	deps.fingerprintMu.Unlock()

	// 3) GET run?id= 从盘上记录读回
	rec = do(t, deps, http.MethodGet, "/api/v1/fingerprint/run?id="+runResp.RunID, "")
	var diskView fingerprintRunView
	if err := json.Unmarshal(rec.Body.Bytes(), &diskView); err != nil {
		t.Fatalf("盘上 run 解析失败: %v", err)
	}
	if !diskView.OK || diskView.State != "done" || diskView.Result == nil || diskView.Result.Decision != "scored" {
		t.Fatalf("盘上 run 读回不符: %s", rec.Body.String())
	}
	if diskView.Model != "mock-model" || diskView.StartedAt == "" {
		t.Errorf("盘上 run 元信息不符: %+v", diskView)
	}

	// 4) 旧 one-token 记录（无 protocol）留盘但不再列出
	old := `{"id":"fp-old","state":"done","model":"old-model","startedAt":"2026-12-26T10:00:00+08:00"}`
	if err := os.WriteFile(filepath.Join(root, "fingerprints", "runs", "fp-old.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = do(t, deps, http.MethodGet, "/api/v1/fingerprint/runs", "")
	var runs fingerprintRunsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil {
		t.Fatalf("runs 解析失败: %v", err)
	}
	if !runs.OK || len(runs.Runs) != 1 {
		t.Fatalf("runs 列表不符: %s", rec.Body.String())
	}
	summary := runs.Runs[0]
	if summary.ID != runResp.RunID || summary.Model != "mock-model" || summary.State != "done" {
		t.Errorf("summary 不符: %+v", summary)
	}
	if summary.Decision != "scored" || summary.Prediction != "mock-model-x" || summary.Probability == nil {
		t.Errorf("summary 结果字段不符: %+v", summary)
	}
	// 旧记录按 id 也读不出（loadFingerprintRunRecord 只认 dubias/v1）
	rec = do(t, deps, http.MethodGet, "/api/v1/fingerprint/run?id=fp-old", "")
	if !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Errorf("旧协议记录不应读出: %s", rec.Body.String())
	}
}

// TestFingerprintRunsBackfill 验证：内存任务表里已终态但盘上没有的记录，GET runs 时补写盘。
func TestFingerprintRunsBackfill(t *testing.T) {
	deps, root := newTestDeps(t)
	seedDubiasMeta(t, root)
	deps.fingerprintJobs = map[string]*fingerprintJob{
		"fp-legacy-1": {
			id:           "fp-legacy-1",
			state:        "done",
			done:         llm.DubiasChallenges,
			total:        llm.DubiasChallenges,
			model:        "legacy-model",
			endpointName: "legacy 端点",
			startedAt:    time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC),
			elapsedMs:    1234,
			result:       fpCannedDubiasResult(),
		},
	}
	rec := do(t, deps, http.MethodGet, "/api/v1/fingerprint/runs", "")
	var runs fingerprintRunsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil || !runs.OK {
		t.Fatalf("runs 解析失败: %s", rec.Body.String())
	}
	if len(runs.Runs) != 1 || runs.Runs[0].ID != "fp-legacy-1" {
		t.Fatalf("回填后 runs 不符: %s", rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "fingerprints", "runs", "fp-legacy-1.json")); err != nil {
		t.Fatalf("回填文件不存在: %v", err)
	}
	// 再拉一次不重复 / 不报错
	rec = do(t, deps, http.MethodGet, "/api/v1/fingerprint/runs", "")
	if strings.Count(rec.Body.String(), `"id":"fp-legacy-1"`) != 1 {
		t.Fatalf("二次读取出现重复: %s", rec.Body.String())
	}
}

// fpPollUntilDone 轮询 run?id= 直到终态（测试共用）。
func fpPollUntilDone(t *testing.T, deps *Deps, runID string) fingerprintRunView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec := do(t, deps, http.MethodGet, "/api/v1/fingerprint/run?id="+runID, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("poll 状态码 %d: %s", rec.Code, rec.Body.String())
		}
		var view fingerprintRunView
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatalf("poll 解析失败: %v", err)
		}
		if view.State == "done" || view.State == "error" || view.State == "canceled" {
			return view
		}
		if time.Now().After(deadline) {
			t.Fatalf("poll 超时（state=%s done=%d/%d）", view.State, view.Done, view.Total)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestFingerprintRunByMode 验证：options.modes 列出运行模式；POST run {modeId} 按模式解析端点 + 模型 + 思考。
func TestFingerprintRunByMode(t *testing.T) {
	deps, root := newTestDeps(t)
	saveMockEndpointConfig(t, deps)
	seedDubiasMeta(t, root)
	deps.LlmModeStore = config.LoadLlmModeStore(filepath.Join(root, "config", "llm-modes.json"))

	const (
		modeA = "11111111-1111-1111-1111-111111111111"
		modeB = "22222222-2222-2222-2222-222222222222"
	)
	if err := deps.LlmModeStore.Save(config.LlmModeConfig{
		SchemaVersion: 1, ModeID: modeA, EndpointName: "mock 端点", Model: "mode-a-model", Thinking: "max",
	}); err != nil {
		t.Fatalf("存模式 A 失败: %v", err)
	}
	if err := deps.LlmModeStore.Save(config.LlmModeConfig{
		SchemaVersion: 1, ModeID: modeB, EndpointName: "不存在的端点", Model: "mode-b-model", Thinking: "low",
	}); err != nil {
		t.Fatalf("存模式 B 失败: %v", err)
	}

	// 1) options 列运行模式
	rec := do(t, deps, http.MethodGet, "/api/v1/fingerprint/options", "")
	var options fingerprintOptionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &options); err != nil {
		t.Fatalf("options 解析失败: %v", err)
	}
	if len(options.Modes) != 2 {
		t.Fatalf("options.modes 应 2 条: %s", rec.Body.String())
	}
	var gotA fingerprintModeOption
	for _, m := range options.Modes {
		if m.ModeID == modeA {
			gotA = m
		}
	}
	if gotA.Label != "mock 端点：mode-a-model：max" || !gotA.IsDefault || gotA.Thinking != "max" {
		t.Fatalf("模式 A 选项不符: %+v", gotA)
	}

	// 2) 按 modeId 跑 → 执行器拿到模式解析出的模型 + 思考
	var gotOpts llm.DubiasRunOptions
	stubFingerprintRun(t, func(ctx context.Context, opt llm.DubiasRunOptions) (*llm.DubiasResult, error) {
		gotOpts = opt
		return fpCannedDubiasResult(), nil
	})
	rec = do(t, deps, http.MethodPost, "/api/v1/fingerprint/run", `{"modeId":"`+modeA+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("按模式 run 失败: %s", rec.Body.String())
	}
	var runResp fingerprintRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("run 回执解析失败: %v", err)
	}
	if runResp.Model != "mode-a-model" {
		t.Errorf("run 模型应取模式模型: %+v", runResp)
	}
	view := fpPollUntilDone(t, deps, runResp.RunID)
	if view.State != "done" {
		t.Fatalf("按模式 run 未完成: %+v", view)
	}
	if gotOpts.Model != "mode-a-model" || gotOpts.Effort != "max" || gotOpts.Endpoint != "http://127.0.0.1:1/v1" {
		t.Errorf("执行器入参不符: %+v", gotOpts)
	}

	// 3) 端点不在池 → 具名拒绝
	rec = do(t, deps, http.MethodPost, "/api/v1/fingerprint/run", `{"modeId":"`+modeB+`"}`)
	if !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "不在 LLM API 池") {
		t.Errorf("端点不在池应拒绝: %s", rec.Body.String())
	}

	// 4) 未知 modeId → 具名拒绝
	rec = do(t, deps, http.MethodPost, "/api/v1/fingerprint/run", `{"modeId":"33333333-3333-3333-3333-333333333333"}`)
	if !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "运行模式不存在") {
		t.Errorf("未知模式应拒绝: %s", rec.Body.String())
	}
}
