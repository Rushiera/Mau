// ═══════════════════════════════════════════
// chat/fingerprint.js —— 模型指纹按钮 + 面板（侧翼件 · 2026-12-26 · Dubias 换测试方式）
//
// 定位：左预留带第三枚按钮 #chatFingerprint（展开思考下、工具包上）的唯一实现处。
//       点击弹出面板 #chatFpPanel：运行模式列表（每个模式一行 + 一个「跑」按钮）→ 跑一轮 Dubias 整数序列指纹（lm.ikale.io · MIT）。
//       每轮 3 道挑战（每道 292–332 个 1–355 整数 · 11 语种随机）→ 3 道有效才出闭集概率排序。
// 数据源：GET  /api/v1/fingerprint/options          选项（运行模式清单 / 方法 / 参考库）
//         POST /api/v1/fingerprint/run              开任务 {modeId, cat} → {runId, total}
//         GET  /api/v1/fingerprint/runs             已进行过的测试记录（持久化 · 全局共享 · 最新在前）
//         GET  /api/v1/fingerprint/run?id=          轮询（state / done / total / errors / result）
//         POST /api/v1/fingerprint/cancel           {id} 取消
// 边界：只渲染与投递，不本地算分——排名 / 概率归后端（Dubias SDK · 单点真相源）。
// ═══════════════════════════════════════════

var fpState = {
    loaded: false,
    modes: [],
    method: null,
    runs: [],
    runsLoaded: false,
    runId: '',
    pollTimer: 0,
    running: false,
    result: null,
    resultMeta: null,
    lastError: ''
};

/// 本猫 catId——与 toolpack / inject-report 同源（未就绪返回空串）。
function fpCatId() {
    return (typeof appState !== 'undefined' && appState && appState.meta && appState.meta.catId)
        ? appState.meta.catId : '';
}

/// 造一个节点（class + 文本）。
function fpNode(tag, cls, text) {
    var node = document.createElement(tag);
    if (cls) { node.className = cls; }
    if (text !== undefined && text !== null) { node.textContent = String(text); }
    return node;
}

/// 进度 / 提示行文案。
function fpSetProgress(text) {
    var node = document.getElementById('fpProgress');
    if (node) { node.textContent = text || ''; }
}

/// 本地时间格式（RFC3339 → YYYY-MM-DD HH:mm）。
function fpFmtTime(iso) {
    if (!iso) { return ''; }
    var d = new Date(iso);
    if (isNaN(d.getTime())) { return String(iso); }
    function p2(n) { return (n < 10 ? '0' : '') + n; }
    return d.getFullYear() + '-' + p2(d.getMonth() + 1) + '-' + p2(d.getDate())
        + ' ' + p2(d.getHours()) + ':' + p2(d.getMinutes());
}

/// 判定（decision）中文。
function fpDecisionText(decision) {
    if (decision === 'scored') { return 'SCORED · 闭集概率排序'; }
    if (decision === 'partial') { return 'PARTIAL · 部分排序（不满 3 道 · 无置信度）'; }
    if (decision === 'unscorable') { return 'UNSCORABLE · 无有效回答'; }
    if (decision === 'not_model') { return 'NOT_MODEL · 不像语言模型的数字序列'; }
    return decision || '—';
}

/// 概率 → 百分数字符串。
function fpProbText(p) {
    if (p === null || p === undefined || isNaN(Number(p))) { return ''; }
    return (Number(p) * 100).toFixed(1) + '%';
}

/// 一次测试记录的摘要行（「最后一次测试」/ 历史列表共用）。
function fpRunSummaryText(run) {
    var parts = [];
    if (run.startedAt) { parts.push(fpFmtTime(run.startedAt)); }
    if (run.model) { parts.push(run.model); }
    parts.push((run.done || 0) + '/' + (run.total || 0) + ' 道');
    if (run.state === 'done') {
        if (run.prediction) { parts.push('→ ' + (run.predictionName || run.prediction)); }
        if (run.probability !== null && run.probability !== undefined) {
            parts.push(fpProbText(run.probability));
        }
    } else {
        parts.push(run.state === 'canceled' ? '已取消' : '失败');
    }
    if (run.elapsedMs) { parts.push((run.elapsedMs / 1000).toFixed(1) + 's'); }
    return parts.join(' · ');
}

/// 拉已进行过的测试记录——GET /api/v1/fingerprint/runs（服务端持久化 · 各窗口 / 各猫共享）。
function fpRefreshRuns() {
    fetch('/api/v1/fingerprint/runs')
        .then(function (r) { return r.json(); })
        .then(function (d) {
            if (!d || !d.ok) { return; }
            fpState.runs = d.runs || [];
            fpState.runsLoaded = true;
            fpRenderRuns();
        })
        .catch(function () { /* 记录读取失败不打断主面板 */ });
}

/// 渲染「最后一次测试」+ 已进行过的测试历史列表（点一行 → 载入该记录）。
function fpRenderRuns() {
    var box = document.getElementById('fpRuns');
    if (!box) { return; }
    box.textContent = '';
    var runs = fpState.runs || [];
    if (!runs.length) {
        box.appendChild(fpNode('div', 'ch-fp-runs-head', '已进行过的测试'));
        box.appendChild(fpNode('div', 'ch-fp-hint', '（还没有测试记录）'));
        return;
    }
    var last = runs[0];
    box.appendChild(fpNode('div', 'ch-fp-runs-head', '最后一次测试（共 ' + runs.length + ' 条记录 · 全局共享）'));
    var lastRow = fpNode('div', 'ch-fp-run-last' + (fpState.runId === last.id ? ' ch-fp-run-cur' : ''),
        fpRunSummaryText(last));
    lastRow.title = (last.endpoint ? '端点：' + last.endpoint + ' · ' : '') + 'id：' + last.id + '（点击载入该记录的结果）';
    lastRow.addEventListener('click', function () { fpLoadRun(last.id); });
    box.appendChild(lastRow);
    for (var i = 0; i < runs.length; i++) {
        var run = runs[i];
        var row = fpNode('div', 'ch-fp-run-row' + (fpState.runId === run.id ? ' ch-fp-run-cur' : ''),
            (i + 1) + '. ' + fpRunSummaryText(run));
        row.title = 'id：' + run.id + (run.endpoint ? ' · 端点：' + run.endpoint : '') + '（点击载入）';
        (function (rid) {
            row.addEventListener('click', function () { fpLoadRun(rid); });
        })(run.id);
        box.appendChild(row);
    }
}

/// 载入一条历史记录（GET /api/v1/fingerprint/run?id=）→ 结果区。
function fpLoadRun(id) {
    if (!id) { return; }
    fpSetProgress('载入记录 ' + id + '…');
    fetch('/api/v1/fingerprint/run?id=' + encodeURIComponent(id))
        .then(function (r) { return r.json(); })
        .then(function (d) {
            if (!d || !d.ok) {
                fpSetProgress('载入失败：' + ((d && d.error) || ''));
                return;
            }
            if (d.state !== 'done' || !d.result) {
                fpSetProgress('该记录无指纹结果（' + (d.state || '?') + '）');
                return;
            }
            fpState.runId = d.id;
            fpState.result = d.result;
            fpState.resultMeta = d;
            fpSetProgress('已载入 ' + fpFmtTime(d.startedAt) + ' 的记录 · ' + (d.model || '') + ' · '
                + (d.total || 0) + ' 道 · ' + ((d.elapsedMs || 0) / 1000).toFixed(1) + 's');
            fpRenderResult();
            fpRenderRuns();
        })
        .catch(function (e) { fpSetProgress('载入失败：' + e); });
}

/// 运行态 → 按钮可用性（每个运行模式的「跑」+ 取消）。
function fpSetRunButtons() {
    var btns = document.querySelectorAll('#fpModes .ch-fp-run-btn');
    for (var i = 0; i < btns.length; i++) { btns[i].disabled = fpState.running; }
    var cancelBtn = document.getElementById('fpCancel');
    if (cancelBtn) { cancelBtn.disabled = !fpState.running; }
}

/// 按 modeId 找运行模式项。
function fpModeOf(modeId) {
    for (var i = 0; i < fpState.modes.length; i++) {
        if (fpState.modes[i].modeId === modeId) { return fpState.modes[i]; }
    }
    return null;
}

/// 渲染运行模式列表——每个运行模式一行 + 一个「跑」按钮（不再选端点 / 模型）。
function fpRenderModes() {
    var box = document.getElementById('fpModes');
    if (!box) { return; }
    box.textContent = '';
    var modes = fpState.modes || [];
    if (!modes.length) {
        box.appendChild(fpNode('div', 'ch-fp-hint', '（还没有运行模式——先在管理面板配置运行模式）'));
        return;
    }
    box.appendChild(fpNode('div', 'ch-fp-runs-head', '运行模式（每个模式直接跑一轮）'));
    for (var i = 0; i < modes.length; i++) {
        var mode = modes[i];
        var row = fpNode('div', 'ch-fp-mode-row');
        var label = mode.label || ((mode.endpointName || '') + '：' + (mode.model || '') + '：' + (mode.thinking || ''));
        row.appendChild(fpNode('span', 'ch-fp-mode-label', label));
        if (mode.isDefault) { row.appendChild(fpNode('span', 'ch-fp-mode-tag', '默认')); }
        if (mode.isBackup) { row.appendChild(fpNode('span', 'ch-fp-mode-tag', '备用')); }
        var btn = fpNode('button', 'ch-fp-btn ch-fp-run-btn', '跑');
        btn.type = 'button';
        btn.setAttribute('data-mode-id', mode.modeId || '');
        btn.disabled = fpState.running;
        (function (modeId) {
            btn.addEventListener('click', function () { fingerprintRun(modeId); });
        })(mode.modeId || '');
        row.appendChild(btn);
        box.appendChild(row);
    }
}

/// 方法 / 参考库信息行（#fpMethod）。
function fpRenderMethod() {
    var node = document.getElementById('fpMethod');
    if (!node) { return; }
    var m = fpState.method || {};
    node.className = 'ch-fp-hint';
    if (!m.protocol) { node.textContent = ''; return; }
    if (!m.dataReady) {
        node.className = 'ch-fp-hint ch-fp-err';
        node.textContent = '⚠ 参考库未就位' + (m.dataError ? '：' + m.dataError : '')
            + (m.dataDir ? '（' + m.dataDir + '）' : '');
        return;
    }
    var parts = ['协议 ' + m.protocol];
    if (m.modelCount) { parts.push('参考库 ' + m.modelCount + ' 模型'); }
    if (m.dataBuiltAt) { parts.push('built ' + String(m.dataBuiltAt).slice(0, 10)); }
    parts.push('每轮 ' + (m.challenges || 3) + ' 道挑战');
    node.textContent = parts.join(' · ');
}

/// 读选项——GET /api/v1/fingerprint/options。
function fpRefreshOptions() {
    fetch('/api/v1/fingerprint/options')
        .then(function (r) { return r.json(); })
        .then(function (d) {
            if (!d || !d.ok) {
                if (typeof warn === 'function') { warn('模型指纹选项读取失败', (d && d.error) || ''); }
                return;
            }
            fpState.modes = d.modes || [];
            fpState.method = d.method || null;
            fpState.loaded = true;
            fpRenderModes();
            fpRenderMethod();
        })
        .catch(function (e) {
            if (typeof warn === 'function') { warn('模型指纹选项读取失败', e); }
        });
}

/// 面板定位——贴指纹按钮右侧（与视图模式 / 工具包面板同口径）。
function fingerprintPanelPlace() {
    var panel = document.getElementById('chatFpPanel');
    var head = document.getElementById('chatFingerprint');
    if (!panel || !head) { return; }
    var r = head.getBoundingClientRect();
    panel.style.left = Math.round(r.right + 6) + 'px';
    panel.style.top = Math.round(r.top) + 'px';
}

/// 面板显隐。
function fingerprintPanelShow() {
    var panel = document.getElementById('chatFpPanel');
    var head = document.getElementById('chatFingerprint');
    if (!panel || !head) { return; }
    fingerprintPanelPlace();
    panel.style.display = 'block';
    head.classList.add('on');
    fpRefreshOptions();
    fpRefreshRuns();
}

function fingerprintPanelHide() {
    var panel = document.getElementById('chatFpPanel');
    if (panel) { panel.style.display = 'none'; }
    var head = document.getElementById('chatFingerprint');
    if (head) { head.classList.remove('on'); }
}

function fingerprintPanelToggle() {
    var panel = document.getElementById('chatFpPanel');
    if (panel && panel.style.display !== 'none') {
        fingerprintPanelHide();
        return;
    }
    fingerprintPanelShow();
}

/// 跑指纹——POST /api/v1/fingerprint/run {modeId} → 开始轮询。
function fingerprintRun(modeId) {
    if (fpState.running) { return; }
    var mode = modeId ? fpModeOf(modeId) : null;
    if (!mode) {
        fpSetProgress('没有可用运行模式——先在管理面板配置运行模式');
        return;
    }
    fpState.running = true;
    fpState.result = null;
    fpState.resultMeta = null;
    fpSetRunButtons();
    fpSetProgress('提交中…');
    var resultBox = document.getElementById('fpResult');
    if (resultBox) { resultBox.textContent = ''; }
    fetch('/api/v1/fingerprint/run', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ modeId: modeId, cat: fpCatId() })
    }).then(function (r) { return r.json(); }).then(function (d) {
        if (!d || !d.ok) {
            fpState.running = false;
            fpState.lastError = (d && d.error) || '未知错误';
            fpSetRunButtons();
            fpSetProgress('失败：' + fpState.lastError);
            return;
        }
        fpState.runId = d.runId;
        fpState.resultMeta = { model: d.model || mode.model, endpoint: mode.endpointName || '' };
        fpSetProgress('推理中 0 / ' + (d.total || '?') + ' 道…');
        fpPollStart();
    }).catch(function (e) {
        fpState.running = false;
        fpSetRunButtons();
        fpSetProgress('失败：' + e);
    });
}

/// 轮询——每 700ms 一次，到终态停表。
function fpPollStart() {
    fpPollStop();
    fpState.pollTimer = setInterval(fpPoll, 700);
    fpPoll();
}

function fpPollStop() {
    if (fpState.pollTimer) {
        clearInterval(fpState.pollTimer);
        fpState.pollTimer = 0;
    }
}

function fpPoll() {
    if (!fpState.runId) { fpPollStop(); return; }
    fetch('/api/v1/fingerprint/run?id=' + encodeURIComponent(fpState.runId))
        .then(function (r) { return r.json(); })
        .then(function (d) {
            if (!d || !d.ok) {
                fpPollStop();
                fpState.running = false;
                fpSetRunButtons();
                fpSetProgress('轮询失败：' + ((d && d.error) || ''));
                return;
            }
            if (d.state === 'running') {
                fpSetProgress('推理中 ' + d.done + ' / ' + d.total
                    + (d.errors ? '（错误 ' + d.errors + '）' : '')
                    + ' · ' + ((d.elapsedMs || 0) / 1000).toFixed(1) + 's');
                return;
            }
            fpPollStop();
            fpState.running = false;
            fpSetRunButtons();
            if (d.state === 'done') {
                fpState.result = d.result || null;
                fpState.resultMeta = d;
                fpSetProgress('完成 ' + d.done + ' / ' + d.total + ' 道'
                    + (d.errors ? '（错误 ' + d.errors + '）' : '')
                    + ' · ' + ((d.elapsedMs || 0) / 1000).toFixed(1) + 's');
                fpRenderResult();
                fpRefreshRuns();
            } else {
                fpSetProgress((d.state === 'canceled' ? '已取消' : '失败') + (d.error ? '：' + d.error : ''));
            }
        })
        .catch(function (e) {
            fpPollStop();
            fpState.running = false;
            fpSetRunButtons();
            fpSetProgress('轮询失败：' + e);
        });
}

/// 取消任务。
function fingerprintCancel() {
    if (!fpState.runId || !fpState.running) { return; }
    fetch('/api/v1/fingerprint/cancel', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: fpState.runId })
    }).then(function (r) { return r.json(); }).then(function (d) {
        if (!d || !d.ok) { fpSetProgress('取消失败：' + ((d && d.error) || '')); }
    }).catch(function (e) { fpSetProgress('取消失败：' + e); });
}

/// 渲染本次指纹结果（决策 / 候选排名 / 逐道回答 / 序列形状）。
function fpRenderResult() {
    var box = document.getElementById('fpResult');
    if (!box) { return; }
    box.textContent = '';
    var result = fpState.result;
    if (!result) { return; }
    var meta = fpState.resultMeta || {};

    var summary = fpNode('div', 'ch-fp-summary');
    summary.appendChild(fpNode('div', 'ch-fp-sum-line',
        (meta.model || '') + (meta.endpoint ? ' · ' + meta.endpoint : '') + ' · ' + (result.protocol || '')));
    var info = [];
    info.push('有效回答 ' + (result.usedOutputs || 0) + '/3');
    if (result.candidatesTotal) { info.push('参考库 ' + result.candidatesTotal + ' 模型'); }
    if (result.dataBuiltAt) { info.push('built ' + String(result.dataBuiltAt).slice(0, 10)); }
    summary.appendChild(fpNode('div', 'ch-fp-hint', info.join(' · ')));
    var dec = fpNode('div', 'ch-fp-cmp-head');
    dec.appendChild(fpNode('span', 'ch-fp-verdict ch-fp-verdict-' + (result.decision || 'unknown'),
        fpDecisionText(result.decision)));
    if (result.prediction) {
        var pred = '首选 ' + (result.predictionName || result.prediction)
            + (result.probability !== null && result.probability !== undefined ? ' · ' + fpProbText(result.probability) : '');
        dec.appendChild(fpNode('span', 'ch-fp-mean', pred));
    }
    summary.appendChild(dec);
    if (result.evidence && (result.evidence.label || result.evidence.reason)) {
        summary.appendChild(fpNode('div', 'ch-fp-hint',
            (result.evidence.label || '') + (result.evidence.reason ? ' — ' + result.evidence.reason : '')));
    }
    if (result.roundError) {
        summary.appendChild(fpNode('div', 'ch-fp-hint ch-fp-err', result.roundError));
    }
    box.appendChild(summary);

    // 候选排名
    var cands = result.candidates || [];
    if (cands.length) {
        var candBox = fpNode('div', 'ch-fp-section');
        candBox.appendChild(fpNode('div', 'ch-fp-sec-head',
            '候选排名（前 ' + cands.length + ' / ' + (result.candidatesTotal || cands.length) + ' · 按分数降序）'));
        for (var i = 0; i < cands.length; i++) {
            var c = cands[i];
            var row = fpNode('div', 'ch-fp-cand-row' + (i === 0 ? ' ch-fp-run-cur' : ''));
            row.appendChild(fpNode('span', 'ch-fp-cand-rank', (i + 1) + '.'));
            row.appendChild(fpNode('span', 'ch-fp-cand-name',
                (c.displayName || c.model || '') + (c.familyName ? ' · ' + c.familyName : '')));
            var sc = 'score ' + Number(c.score).toFixed(3);
            if (c.probability !== null && c.probability !== undefined) { sc += ' · ' + fpProbText(c.probability); }
            row.appendChild(fpNode('span', 'ch-fp-cand-score', sc));
            candBox.appendChild(row);
        }
        box.appendChild(candBox);
    }

    // 逐道回答
    var samples = result.samples || [];
    var diags = result.diagnostics || [];
    if (samples.length) {
        var sampleBox = fpNode('div', 'ch-fp-section');
        sampleBox.appendChild(fpNode('div', 'ch-fp-sec-head', '逐道回答（' + samples.length + ' 道）'));
        for (var j = 0; j < samples.length; j++) {
            var s = samples[j];
            var dg = diags[j] || null;
            var parts = ['#' + ((s.index !== undefined ? s.index : j) + 1), s.state || '?'];
            parts.push((s.count || 0) + '/' + (s.expectedCount || '?') + ' 数字');
            if (dg) {
                parts.push('解析 ' + (dg.parsedNumbers || 0) + '（门槛 ' + (dg.minimumNumbers || 0) + '）'
                    + (dg.accepted === false ? ' ✗' : ''));
            }
            if (s.firstByteMs !== undefined && s.firstByteMs !== null) { parts.push(s.firstByteMs + 'ms'); }
            if (s.responseModel) { parts.push(s.responseModel); }
            if (s.error) { parts.push(s.error); }
            sampleBox.appendChild(fpNode('div', 'ch-fp-dist-row' + (s.error ? ' ch-fp-err' : ''), parts.join(' · ')));
        }
        box.appendChild(sampleBox);
    }

    // 序列形状
    if (result.sequence) {
        var seqBox = fpNode('div', 'ch-fp-section');
        seqBox.appendChild(fpNode('div', 'ch-fp-sec-head', '序列形状检查'));
        seqBox.appendChild(fpNode('div', 'ch-fp-hint',
            'lag-1 自相关 ' + Number(result.sequence.autocorrelation || 0).toFixed(3)
            + ' · 相邻差 ≤20 占比 ' + (Number(result.sequence.smallStepShare || 0) * 100).toFixed(1) + '%'
            + ' · ' + (result.sequence.modelLike ? '像语言模型 ✓' : '不像语言模型 ✗')));
        box.appendChild(seqBox);
    }

    box.appendChild(fpNode('div', 'ch-fp-hint',
        '闭集排名：只在参考库内比较，库外模型也会给出「最接近」候选——仅作参考，不作单独结论。'));
}

/// 接线——按钮点击开合 + 点外关闭 + Esc 关闭 + 与其它浮层互斥。
function fingerprintBind() {
    var head = document.getElementById('chatFingerprint');
    if (!head) { return; }
    head.addEventListener('click', function (e) {
        e.stopPropagation();
        fingerprintPanelToggle();
    });
    document.addEventListener('click', function (e) {
        var panel = document.getElementById('chatFpPanel');
        if (!panel || panel.style.display === 'none') { return; }
        var t = e && e.target;
        if (panel.contains(t) || (head && head.contains(t))) { return; }
        fingerprintPanelHide();
    });
    document.addEventListener('keydown', function (e) {
        if (e && e.key === 'Escape') {
            var panel = document.getElementById('chatFpPanel');
            if (panel && panel.style.display !== 'none') { fingerprintPanelHide(); }
        }
    });
    // 与视图模式 / 工具包面板互斥（两枚浮层不叠）
    var viewHead = document.getElementById('chatViewModes');
    if (viewHead) { viewHead.addEventListener('click', fingerprintPanelHide); }
    var packHead = document.getElementById('chatToolPack');
    if (packHead) { packHead.addEventListener('click', fingerprintPanelHide); }

    var cancelBtn = document.getElementById('fpCancel');
    if (cancelBtn) { cancelBtn.addEventListener('click', fingerprintCancel); }
}

fingerprintBind();
