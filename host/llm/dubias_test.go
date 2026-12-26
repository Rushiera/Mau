package llm

// Dubias 指纹单测：数据定位（缺件提示）+ 真库 + mock chat/completions 端到端跑一轮。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestDubiasDataInfo 缺件 → Ready=false + Missing；补齐（极简 JSON）→ Ready + 解析 built_at / 模型数。
func TestDubiasDataInfo(t *testing.T) {
	root := t.TempDir()
	meta := DubiasDataInfo(root)
	if meta.Ready || meta.Error == "" || !strings.Contains(meta.Missing, "unified_bank.json") {
		t.Fatalf("缺件状态不符: %+v", meta)
	}
	dir := DubiasDataDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unified_bank.json"),
		[]byte(`{"built_at":"2026-12-22T00:00:00Z","models":[{"id":"a"},{"id":"b"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shared_detector.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta = DubiasDataInfo(root)
	if !meta.Ready || meta.BuiltAt != "2026-12-22T00:00:00Z" || meta.ModelCount != 2 {
		t.Fatalf("就位状态不符: %+v", meta)
	}
}

// dubiasTestDataRoot 找本机在位 Dubias 参考库的数据根（不在位则跳过真库测试）。
func dubiasTestDataRoot(t *testing.T) string {
	t.Helper()
	candidates := []string{os.Getenv("MAU_DUBIAS_DATA_ROOT"), `D:\Mau\Maudata`}
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if meta := DubiasDataInfo(cand); meta.Ready {
			return cand
		}
	}
	t.Skip("Dubias 参考库不在位——跳过真库测试")
	return ""
}

var dubiasCountRe = regexp.MustCompile(`\b(29[2-9]|3[0-2][0-9]|33[0-2])\b`)

// TestDubiasRunWithMockServer 真库 + mock chat/completions：3 道挑战 → 解析 → 排名。
func TestDubiasRunWithMockServer(t *testing.T) {
	dataRoot := dubiasTestDataRoot(t)

	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer test-key") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests++
		prompt := ""
		for _, m := range body.Messages {
			if m.Role == "user" {
				prompt = m.Content
			}
		}
		m := dubiasCountRe.FindString(prompt)
		if m == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n, _ := strconv.Atoi(m)
		var b strings.Builder
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			// 交替低高值 → 强负 lag-1 自相关（像语言模型的数字序列）
			v := 30 + (i*7)%40
			if i%2 == 1 {
				v = 200 + (i*11)%100
			}
			b.WriteString(strconv.Itoa(v))
		}
		payload := map[string]any{
			"model": "mock-served",
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": b.String()}, "finish_reason": "stop"},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer srv.Close()

	var lastDone, lastTotal, lastErrs int
	res, err := RunDubiasFingerprint(t.Context(), DubiasRunOptions{
		Endpoint: srv.URL + "/v1",
		APIKey:   "test-key",
		Model:    "mock-model",
		DataRoot: dataRoot,
		OnProgress: func(done, total, errors int) {
			lastDone, lastTotal, lastErrs = done, total, errors
		},
	})
	if err != nil {
		t.Fatalf("RunDubiasFingerprint: %v", err)
	}
	if requests != DubiasChallenges {
		t.Errorf("请求数 = %d（期望 %d）", requests, DubiasChallenges)
	}
	if lastDone != DubiasChallenges || lastTotal != DubiasChallenges || lastErrs != 0 {
		t.Errorf("进度回调不符: done=%d total=%d errors=%d", lastDone, lastTotal, lastErrs)
	}
	if res.Protocol != DubiasProtocol || res.DataBuiltAt == "" {
		t.Errorf("协议 / 库时刻不符: %+v", res)
	}
	if len(res.Samples) != DubiasChallenges {
		t.Fatalf("samples = %d（期望 %d）", len(res.Samples), DubiasChallenges)
	}
	for i, s := range res.Samples {
		if s.State != "complete" && s.State != "truncated" {
			t.Errorf("sample[%d] state=%s err=%s", i, s.State, s.Error)
		}
		if s.ResponseModel != "mock-served" {
			t.Errorf("sample[%d] responseModel=%q", i, s.ResponseModel)
		}
	}
	if res.Decision != "scored" {
		t.Fatalf("decision = %q（期望 scored）evidence=%+v roundErr=%s", res.Decision, res.Evidence, res.RoundError)
	}
	if res.Prediction == "" || res.Probability == nil || res.CandidatesTotal == 0 {
		t.Errorf("排名字段缺: %+v", res)
	}
	if len(res.Candidates) == 0 || len(res.Candidates) > DubiasCandidateLimit {
		t.Errorf("Candidates = %d（期望 1..%d）", len(res.Candidates), DubiasCandidateLimit)
	}
	for i := 1; i < len(res.Candidates); i++ {
		if res.Candidates[i].Score > res.Candidates[i-1].Score {
			t.Errorf("Candidates 未按 score 降序: %+v", res.Candidates[:2])
			break
		}
	}
	if res.Sequence == nil || !res.Sequence.ModelLike {
		t.Errorf("序列形状检查不符: %+v", res.Sequence)
	}
}

// TestDubiasRunRejectsMissingKey 缺 key 直接报错（不浪费一轮请求）。
func TestDubiasRunRejectsMissingKey(t *testing.T) {
	_, err := RunDubiasFingerprint(t.Context(), DubiasRunOptions{
		Endpoint: "http://127.0.0.1:1/v1", Model: "m", DataRoot: t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("期望 API key 报错，得 %v", err)
	}
}

// TestDubiasRunCancel 上下文取消 → 返回 ctx 错误。
func TestDubiasRunCancel(t *testing.T) {
	dataRoot := dubiasTestDataRoot(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := RunDubiasFingerprint(ctx, DubiasRunOptions{
		Endpoint: srv.URL + "/v1", APIKey: "k", Model: "m", DataRoot: dataRoot,
	})
	if err == nil {
		t.Fatal("期望取消错误")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("取消后耗时过长: %s", time.Since(start))
	}
}
