// ═══════════════════════════════════════════
// chat/toolpack.js —— 工具包状态（侧翼件 · 2026-12-19 · 2026-12-26 左按钮已删）
//
// 定位：工具包状态 toolPackState 的唯一承载处——被注入报告的工具包选择器
//       （blocks/inject-report.js 的 irPackName / irFillPackSelect / irBindPack）共用。
// 数据源：GET  /api/v1/toolpack?cat=<catId> → {ok, cat, toolPack, packs:[{id,name,short,toolCount,source,note}]}
// 边界：左预留带的「工具包」按钮与面板已删（2026-12-26）；切换写面在注入报告的包下拉（POST /api/v1/toolpack）。
// ═══════════════════════════════════════════

var toolPackState = { cat: '', current: 'mau', packs: [], loaded: false };
