// ═══════════════════════════════════════════
// tests/unit/chat-fingerprint.test.mjs —— 模型指纹按钮 + 面板（2026-12-26 · Dubias 换测试方式）
//
// 覆盖：
//   ① 按钮在（#chatFingerprint），面板默认隐藏（#chatFpPanel display:none）
//   ② 左预留带竖排顺序：展开思考 < 模型指纹 < 工具包（coreToggleLayout）
//   ③ 点按钮 → 面板显示 + 拉 /api/v1/fingerprint/options → 端点 / 方法信息回填
//   ④ 参考库未就位 → #fpMethod 警告
//   ⑤ 再点按钮 → 面板收起
//   ⑥ 结果渲染（fpRenderResult）→ 决策 / 首选 / 候选排名 / 逐道回答 / 序列形状
//   ⑦ 已进行过的测试：最后一次测试行 + 历史列表 + 点击载入结果
// ═══════════════════════════════════════════

import { beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { bootChatPage, flushMicro } from './chat-env.mjs';

beforeAll(async () => {
    await bootChatPage();
});

function fpButton() {
    return document.getElementById('chatFingerprint');
}

function fpPanel() {
    return document.getElementById('chatFpPanel');
}

function topOf(id) {
    var node = document.getElementById(id);
    return node ? parseFloat(node.style.top) : NaN;
}

function fpCannedResult() {
    return {
        protocol: 'dubias/v1',
        dataBuiltAt: '2026-12-22T07:32:45.044Z',
        decision: 'scored',
        prediction: 'mock-model-x',
        predictionName: 'mock-model-x',
        familyPrediction: 'gpt',
        familyPredictionName: 'GPT',
        probability: 0.87,
        probabilityStatus: 'reference_calibrated',
        rankingScore: 1.2,
        candidates: [
            { model: 'mock-model-x', displayName: 'mock-model-x', family: 'gpt', familyName: 'GPT', score: 1.2, probability: 0.87 },
            { model: 'mock-model-y', displayName: 'mock-model-y', family: 'gpt', familyName: 'GPT', score: 0.4 },
        ],
        candidatesTotal: 89,
        usedOutputs: 3,
        samples: [
            { index: 0, state: 'complete', count: 300, expectedCount: 300, firstByteMs: 812, responseModel: 'mock-model-x' },
            { index: 1, state: 'complete', count: 310, expectedCount: 310 },
            { index: 2, state: 'complete', count: 292, expectedCount: 292 },
        ],
        diagnostics: [
            { index: 0, parsedNumbers: 300, minimumNumbers: 165, accepted: true },
        ],
        sequence: { autocorrelation: -0.6, smallStepShare: 0.01, modelLike: true },
        evidence: { label: 'Calibrated ranking', reason: 'Closed-set probability.', method: 'reference-calibrated-ranking' },
    };
}

beforeEach(() => {
    window.fingerprintPanelHide();
    window.fpState.loaded = false;
    window.fpState.modes = [];
    window.fpState.method = null;
    window.fpState.runs = [];
    window.fpState.runsLoaded = false;
    window.fpState.runId = '';
    window.fpState.result = null;
    window.fpState.resultMeta = null;
    window.fpState.running = false;
});

describe('模型指纹按钮与面板（Dubias）', () => {
    it('按钮存在且面板默认隐藏', () => {
        expect(fpButton()).toBeTruthy();
        expect(fpPanel()).toBeTruthy();
        expect(fpPanel().style.display).toBe('none');
    });

    it('左预留带竖排：展开思考 < 模型指纹；工具包按钮已删', () => {
        window.coreToggleLayout();
        var thinkTop = topOf('chatThinkToggle');
        var fpTop = topOf('chatFingerprint');
        expect(Number.isFinite(thinkTop)).toBe(true);
        expect(fpTop).toBeGreaterThan(thinkTop);
        expect(document.getElementById('chatToolPack')).toBeNull();
        expect(document.getElementById('chatToolPackPanel')).toBeNull();
    });

    it('点按钮 → 面板显示 + 选项读取 + 运行模式列表（每模式一个运行按钮）', async () => {
        var calls = [];
        globalThis.fetch = async (url) => {
            calls.push(String(url));
            if (String(url).indexOf('/api/v1/fingerprint/options') === 0) {
                return {
                    json: async () => ({
                        ok: true,
                        endpoints: [{
                            apiConfigId: 'cfg-1', displayName: 'mock 端点', defaultModel: 'mock-model',
                            isDefault: true, isBackup: false, hasKey: true
                        }],
                        modes: [
                            {
                                modeId: 'mode-1', endpointName: 'Rushiera', model: 'high', thinking: 'max',
                                label: 'Rushiera：high：max', isDefault: true, isBackup: false
                            },
                            {
                                modeId: 'mode-2', endpointName: 'Rushiera', model: 'low', thinking: 'low',
                                label: 'Rushiera：low：low', isDefault: false, isBackup: true
                            }
                        ],
                        method: {
                            protocol: 'dubias/v1', name: 'Dubias 整数序列指纹', dataReady: true,
                            dataBuiltAt: '2026-12-22T07:32:45.044Z', modelCount: 89, challenges: 3
                        }
                    })
                };
            }
            return { json: async () => ({ ok: true }) };
        };
        fpButton().click();
        expect(fpPanel().style.display).toBe('block');
        await flushMicro();
        await flushMicro();
        expect(calls.some(function (u) { return u.indexOf('/api/v1/fingerprint/options') === 0; })).toBe(true);
        // 端点 / 模型两个选择控件已移除
        expect(document.getElementById('fpEndpoint')).toBeNull();
        expect(document.getElementById('fpModel')).toBeNull();
        expect(document.getElementById('fpRun')).toBeNull();
        // 运行模式列表：每模式一行 + 一个「跑」按钮
        var rows = document.querySelectorAll('#fpModes .ch-fp-mode-row');
        expect(rows.length).toBe(2);
        expect(rows[0].textContent).toContain('Rushiera：high：max');
        expect(rows[0].textContent).toContain('默认');
        expect(rows[1].textContent).toContain('Rushiera：low：low');
        expect(rows[1].textContent).toContain('备用');
        var btns = document.querySelectorAll('#fpModes .ch-fp-run-btn');
        expect(btns.length).toBe(2);
        expect(btns[0].getAttribute('data-mode-id')).toBe('mode-1');
        var methodText = document.getElementById('fpMethod').textContent;
        expect(methodText).toContain('dubias/v1');
        expect(methodText).toContain('89');
        expect(methodText).toContain('2026-12-22');
        expect(document.getElementById('fpPreset')).toBeNull();
    });

    it('点运行模式的「跑」→ POST modeId → 轮询完成 → 结果渲染', async () => {
        var posts = [];
        globalThis.fetch = async (url, init) => {
            var u = String(url);
            if (u.indexOf('/api/v1/fingerprint/options') === 0) {
                return {
                    json: async () => ({
                        ok: true,
                        modes: [
                            { modeId: 'mode-1', endpointName: 'Rushiera', model: 'high', thinking: 'max', label: 'Rushiera：high：max', isDefault: true, isBackup: false },
                            { modeId: 'mode-2', endpointName: 'Rushiera', model: 'low', thinking: 'low', label: 'Rushiera：low：low', isDefault: false, isBackup: true }
                        ],
                        method: { protocol: 'dubias/v1', dataReady: true, dataBuiltAt: '2026-12-22T07:32:45.044Z', modelCount: 89, challenges: 3 }
                    })
                };
            }
            if (u.indexOf('/api/v1/fingerprint/run') === 0 && init && init.method === 'POST') {
                posts.push(JSON.parse(init.body));
                return { json: async () => ({ ok: true, runId: 'fp-run-1', total: 3, model: 'high' }) };
            }
            if (u.indexOf('/api/v1/fingerprint/run?id=fp-run-1') === 0) {
                return {
                    json: async () => ({
                        ok: true, id: 'fp-run-1', state: 'done', done: 3, total: 3, elapsedMs: 1234,
                        model: 'high', endpoint: 'Rushiera', result: fpCannedResult()
                    })
                };
            }
            return { json: async () => ({ ok: true }) };
        };
        fpButton().click();
        await flushMicro();
        await flushMicro();
        var btns = document.querySelectorAll('#fpModes .ch-fp-run-btn');
        expect(btns.length).toBe(2);
        btns[0].click();
        await flushMicro();
        await flushMicro();
        await flushMicro();
        await flushMicro();
        expect(posts.length).toBe(1);
        expect(posts[0].modeId).toBe('mode-1');
        expect(document.getElementById('fpProgress').textContent).toContain('完成');
        expect(document.getElementById('fpResult').textContent).toContain('SCORED');
        expect(window.fpState.running).toBe(false);
    });

    it('参考库未就位 → #fpMethod 警告', async () => {
        globalThis.fetch = async (url) => {
            if (String(url).indexOf('/api/v1/fingerprint/options') === 0) {
                return {
                    json: async () => ({
                        ok: true,
                        endpoints: [],
                        method: {
                            protocol: 'dubias/v1', dataReady: false, dataDir: 'D:/x/fingerprints/dubias',
                            dataError: 'Dubias 参考数据缺失：unified_bank.json', challenges: 3
                        }
                    })
                };
            }
            return { json: async () => ({ ok: true }) };
        };
        fpButton().click();
        await flushMicro();
        await flushMicro();
        var node = document.getElementById('fpMethod');
        expect(node.textContent).toContain('参考库未就位');
        expect(node.className).toContain('ch-fp-err');
    });

    it('再点按钮 → 面板收起', () => {
        fpButton().click();
        expect(fpPanel().style.display).toBe('block');
        fpButton().click();
        expect(fpPanel().style.display).toBe('none');
    });

    it('结果渲染：决策 / 首选 / 候选排名 / 逐道回答 / 序列形状', () => {
        window.fpState.runId = 'fp-test';
        window.fpState.result = fpCannedResult();
        window.fpState.resultMeta = { model: 'mock-model', endpoint: 'mock 端点' };
        window.fpRenderResult();
        var text = document.getElementById('fpResult').textContent;
        expect(text).toContain('mock-model');
        expect(text).toContain('SCORED');
        expect(text).toContain('mock-model-x');
        expect(text).toContain('87.0%');
        expect(text).toContain('候选排名');
        expect(text).toContain('mock-model-x · GPT');
        expect(text).toContain('score 1.200');
        expect(text).toContain('逐道回答');
        expect(text).toContain('300/300');
        expect(text).toContain('序列形状');
        expect(text).toContain('像语言模型');
        expect(document.getElementById('fpResult').querySelectorAll('.ch-fp-cand-row').length).toBe(2);
    });

    it('已进行过的测试：最后一次测试行 + 历史列表 + 点击载入结果', async () => {
        var runs = [
            {
                id: 'fp-2', state: 'done', model: 'high', endpoint: 'Rushiera:WBX',
                done: 3, total: 3, elapsedMs: 28073, startedAt: '2026-12-26T16:34:07+08:00',
                decision: 'scored', prediction: 'mock-model-x', predictionName: 'mock-model-x', probability: 0.87
            },
            {
                id: 'fp-1', state: 'done', model: 'deepseek-v4.1-flash', endpoint: 'Rushiera:WBX',
                done: 3, total: 3, elapsedMs: 39606, startedAt: '2026-12-26T16:25:08+08:00',
                decision: 'scored', prediction: 'mock-model-y', predictionName: 'mock-model-y', probability: 0.52
            },
            {
                id: 'fp-0', state: 'canceled', model: 'deepseek-v4.1-flash', done: 0, total: 3,
                elapsedMs: 3400, startedAt: '2026-12-26T16:29:10+08:00'
            }
        ];
        globalThis.fetch = async (url) => {
            if (String(url).indexOf('/api/v1/fingerprint/runs') === 0) {
                return { json: async () => ({ ok: true, runs: runs }) };
            }
            if (String(url).indexOf('/api/v1/fingerprint/run?id=fp-2') === 0) {
                return {
                    json: async () => ({
                        ok: true, id: 'fp-2', state: 'done', model: 'high', endpoint: 'Rushiera:WBX',
                        done: 3, total: 3, elapsedMs: 28073, startedAt: '2026-12-26T16:34:07+08:00',
                        result: fpCannedResult()
                    })
                };
            }
            return { json: async () => ({ ok: true }) };
        };
        window.fpRefreshRuns();
        await flushMicro();
        await flushMicro();
        var box = document.getElementById('fpRuns');
        expect(box.textContent).toContain('最后一次测试');
        expect(box.textContent).toContain('high');
        expect(box.textContent).toContain('→ mock-model-x');
        expect(box.textContent).toContain('87.0%');
        expect(box.textContent).toContain('已取消');
        expect(box.querySelectorAll('.ch-fp-run-row').length).toBe(3);
        // 点「最后一次测试」行 → 拉 run?id= → 结果区载入
        box.querySelector('.ch-fp-run-last').click();
        await flushMicro();
        await flushMicro();
        expect(window.fpState.runId).toBe('fp-2');
        expect(document.getElementById('fpResult').textContent).toContain('SCORED');
        expect(document.getElementById('fpResult').textContent).toContain('mock-model-x');
    });
});
