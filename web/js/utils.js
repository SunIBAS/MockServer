/* 通用格式化与小工具 */

import { t, locale } from './i18n.js';

// 服务端种子数据的展示名（内置分组/规则/库名）在界面上随语言切换，存储值保持不变。
const BUILTIN_NAME_KEYS = new Set([
  '示例分组',
  '内置测试样例',
  '默认缓存库',
  '系统库（分组/规则/日志）',
  '示例：/api/3000/{a}/{b}/{c} → localhost:3000',
  '内置 · JSON 缓存（GET /json）',
  '内置 · 回显请求（GET /echo）',
  '内置 · 回显请求体（POST /echo）',
  '内置 · SSE 流（GET /sse）',
  '内置 · 状态码（GET /status/{code}）',
  '内置 · 慢响应（GET /delay）',
  '内置 · 二进制响应（GET /binary）',
  '内置 · 拦截模式（GET /intercept）',
  '内置 · 失败默认响应（GET /fail）',
  '内置 · WebSocket 对话（GET /ws）',
]);

export function displayName(name) {
  const s = name == null ? '' : String(name);
  return BUILTIN_NAME_KEYS.has(s) ? t(s) : s;
}

// 把后端校验报告中固定格式的中文摘要与变量说明转换为当前语言。
export function localizeSummary(text) {
  const s = text == null ? '' : String(text);
  const m = /^(\d+) 个变量，(\d+) 个已映射，(\d+) 个错误$/.exec(s);
  if (!m) return s;
  return t('{vars} 个变量，{mapped} 个已映射，{errors} 个错误', { vars: m[1], mapped: m[2], errors: m[3] });
}

export function localizeServerMessage(text) {
  const s = text == null ? '' : String(text);
  const m = /^存在多个捕获来源：(.+)$/.exec(s);
  if (m) return t('存在多个捕获来源：{sources}', { sources: m[1] });
  return t(s);
}

export function uid(prefix = 'r') {
  return prefix + '_' + Math.random().toString(36).slice(2, 10);
}

export function fmtBytes(n) {
  n = Number(n || 0);
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(n < 10 * 1024 ? 1 : 0) + ' KB';
  if (n < 1024 * 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + ' MB';
  return (n / 1024 / 1024 / 1024).toFixed(2) + ' GB';
}

export function fmtNumber(n) {
  return new Intl.NumberFormat(locale()).format(Number(n || 0));
}

export function fmtDuration(ms) {
  ms = Number(ms || 0);
  if (ms < 1000) return ms + ' ms';
  return (ms / 1000).toFixed(ms < 10000 ? 2 : 1) + ' s';
}

export function parseDate(ts) {
  if (!ts) return null;
  const d = new Date(ts);
  return isNaN(d.getTime()) ? null : d;
}

export function fmtDate(ts) {
  const d = parseDate(ts);
  if (!d) return ts || '—';
  return d.toLocaleString(locale(), {
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
  });
}

export function fmtClock(ts) {
  const d = parseDate(ts);
  if (!d) return '—';
  return d.toLocaleTimeString(locale(), { hour12: false });
}

export function fmtRelative(ts) {
  const d = parseDate(ts);
  if (!d) return '—';
  const diff = Date.now() - d.getTime();
  if (diff < 0) return fmtClock(ts);
  if (diff < 1000) return t('刚刚');
  if (diff < 60_000) return t('{n} 秒前', { n: Math.floor(diff / 1000) });
  if (diff < 3_600_000) return t('{n} 分钟前', { n: Math.floor(diff / 60_000) });
  if (diff < 86_400_000) return t('{n} 小时前', { n: Math.floor(diff / 3_600_000) });
  if (diff < 7 * 86_400_000) return t('{n} 天前', { n: Math.floor(diff / 86_400_000) });
  return fmtDate(ts);
}

export function statusClass(status) {
  status = Number(status);
  if (!status) return 'status-none';
  if (status >= 100 && status < 200) return 'status-1xx';
  if (status >= 200 && status < 300) return 'status-2xx';
  if (status >= 300 && status < 400) return 'status-3xx';
  if (status >= 400 && status < 500) return 'status-4xx';
  return 'status-5xx';
}

export function statusLabel(status) {
  if (!status) return 'ERR';
  return String(status);
}

export function cacheMeta(cache) {
  switch ((cache || '').toUpperCase()) {
    case 'HIT': return { label: 'HIT', text: t('命中缓存'), cls: 'hit' };
    case 'MISS': return { label: 'MISS', text: t('回源'), cls: 'miss' };
    case 'BYPASS': return { label: 'BYPASS', text: t('绕过缓存'), cls: 'bypass' };
    case 'PASS': return { label: 'PASS', text: t('未匹配'), cls: 'pass' };
    case 'PASSTHROUGH': return { label: 'PASSTHROUGH', text: t('透传回源'), cls: 'passthrough' };
    case 'FALLBACK': return { label: 'FALLBACK', text: t('默认响应'), cls: 'fallback' };
    case 'MOCK': return { label: 'MOCK', text: t('本地模拟'), cls: 'hit' };
    default: return { label: cache || '—', text: cache || t('未知'), cls: 'none' };
  }
}

export const MODE_META = {
  normal: { label: '正常', short: '缓存优先', desc: '命中缓存直接返回，未命中时回源并写入缓存。' },
  passthrough: { label: '透传', short: '始终回源', desc: '每次都转发到上游，并自动记录最后一次响应备用。' },
  intercept: { label: '拦截', short: '只读缓存', desc: '绝不回源；命中缓存直接返回，未命中返回默认响应。' },
  mock: { label: '模拟', short: '本地模板', desc: '无需上游，按模板与场景本地生成数据；开启缓存即可落盘。' },
};

export function modeMeta(mode) {
  const m = MODE_META[String(mode || 'normal')] || MODE_META.normal;
  return { label: t(m.label), short: t(m.short), desc: t(m.desc) };
}

export function ruleEffectivePath(rule) {
  const path = String(rule?.mock?.path || rule?.local_path || '/');
  const p = path.startsWith('/') ? path : '/' + path;
  const slug = rule?.group_slug;
  if (!slug) return p;
  return '/redirect/' + slug + (p === '/' ? '/' : p);
}

export function ruleDatasetName(rule) {
  const d = rule && rule.mock_response && rule.mock_response.dataset;
  return d ? String(d.name || '').trim() : '';
}

// 与运行时 dataset.Execute 的匹配顺序一致：
// 先找规则同分组同名数据集，找不到且规则有分组时再回退到未分组的全局数据集。
export function resolveRuleDataset(rule, datasets) {
  const name = ruleDatasetName(rule);
  if (!name) return null;
  const list = datasets || [];
  const gid = (rule && rule.group_id) || '';
  const exact = list.find(ds => ds.name === name && (ds.group_id || '') === gid);
  if (exact) return exact;
  if (!gid) return null;
  return list.find(ds => ds.name === name && !ds.group_id) || null;
}

export function methodClass(method) {
  return 'method-' + String(method || 'GET').toLowerCase().split(',')[0];
}

export function isNoBodyMethod(method) {
  return String(method || '').split(',').some(m => {
    const x = m.trim().toUpperCase();
    return x === 'GET' || x === 'HEAD';
  });
}

export function ttlLabel(ttl) {
  ttl = Number(ttl || 0);
  if (!ttl) return t('永不过期');
  if (ttl < 60) return t('{n} 秒', { n: ttl });
  if (ttl < 3600) return t('{n} 分钟', { n: Math.round(ttl / 60) });
  if (ttl < 86400) return t('{n} 小时', { n: (ttl / 3600).toFixed(ttl % 3600 ? 1 : 0) });
  return t('{n} 天', { n: (ttl / 86400).toFixed(1) });
}

export function escapeHTML(s) {
  return String(s ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

export function prettyJSON(text) {
  if (typeof text !== 'string') {
    try { return JSON.stringify(text, null, 2); } catch { return String(text); }
  }
  const t = text.trim();
  if (!t) return text;
  try { return JSON.stringify(JSON.parse(t), null, 2); } catch { return text; }
}

export function isJSON(text, contentType = '') {
  if (String(contentType).toLowerCase().includes('json')) return true;
  const t = String(text || '').trim();
  if (!t) return false;
  if (!(t.startsWith('{') || t.startsWith('['))) return false;
  try { JSON.parse(t); return true; } catch { return false; }
}

export function highlightJSON(text) {
  const src = String(text ?? '');
  const re = /("(?:\\u[a-fA-F0-9]{4}|\\[^u]|[^\\"])*"\s*:?|\b(?:true|false|null)\b|-?\d+(?:\.\d*)?(?:[eE][+\-]?\d+)?)/g;
  let out = '';
  let last = 0;
  for (const m of src.matchAll(re)) {
    out += escapeHTML(src.slice(last, m.index));
    const tok = m[0];
    let cls = 'num';
    if (tok.startsWith('"')) {
      cls = /:\s*$/.test(tok) ? 'key' : 'str';
    } else if (tok === 'true' || tok === 'false') {
      cls = 'bool';
    } else if (tok === 'null') {
      cls = 'null';
    }
    out += `<span class="tok-${cls}">${escapeHTML(tok)}</span>`;
    last = m.index + tok.length;
  }
  out += escapeHTML(src.slice(last));
  return out;
}

export function safeParse(text, fallback = null) {
  try { return JSON.parse(text); } catch { return fallback; }
}

export async function copyText(text) {
  const value = String(text ?? '');
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(value);
      return true;
    }
  } catch { /* fallback */ }
  try {
    const ta = document.createElement('textarea');
    ta.value = value;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

export function downloadText(filename, text, type = 'text/plain;charset=utf-8') {
  const blob = new Blob([text], { type });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function debounce(fn, wait = 300) {
  let t = 0;
  const wrapped = (...args) => {
    clearTimeout(t);
    t = setTimeout(() => fn(...args), wait);
  };
  wrapped.cancel = () => clearTimeout(t);
  return wrapped;
}

export function truncate(s, n = 80) {
  s = String(s ?? '');
  return s.length <= n ? s : s.slice(0, n) + '…';
}

export function parseQuery(qs) {
  const out = [];
  if (!qs) return out;
  const params = new URLSearchParams(qs);
  for (const [name, value] of params.entries()) {
    out.push({ id: uid('p'), enabled: true, name, value });
  }
  return out;
}

export function buildQuery(params) {
  const usp = new URLSearchParams();
  for (const p of params || []) {
    if (!p.enabled || !String(p.name || '').trim()) continue;
    usp.append(p.name, p.value ?? '');
  }
  return usp.toString();
}

export function splitURL(url) {
  const s = String(url || '');
  const i = s.indexOf('?');
  if (i < 0) return { path: s || '/', params: [] };
  return { path: s.slice(0, i) || '/', params: parseQuery(s.slice(i + 1)) };
}

export function joinURL(path, params) {
  const qs = buildQuery(params);
  return (path || '/') + (qs ? '?' + qs : '');
}

export function headersToRows(headers) {
  const rows = [];
  if (Array.isArray(headers)) {
    for (const [name, value] of headers) {
      rows.push({ id: uid('h'), enabled: true, name, value });
    }
  } else if (headers && typeof headers === 'object') {
    for (const [name, value] of Object.entries(headers)) {
      rows.push({ id: uid('h'), enabled: true, name, value: String(value ?? '') });
    }
  }
  return rows;
}

export function rowsToHeaders(rows) {
  const out = {};
  for (const r of rows || []) {
    if (!r.enabled || !String(r.name || '').trim()) continue;
    out[r.name.trim()] = r.value ?? '';
  }
  return out;
}

export function rowsToPairs(rows) {
  return (rows || [])
    .filter(r => r.enabled && String(r.name || '').trim())
    .map(r => [r.name.trim(), r.value ?? '']);
}

export function parseFormBody(body) {
  const rows = [];
  const params = new URLSearchParams(String(body || ''));
  for (const [name, value] of params.entries()) {
    rows.push({ id: uid('f'), name, value, optional: false, match: 'exact' });
  }
  return rows;
}

export function formBodyFromRows(rows) {
  const p = new URLSearchParams();
  for (const r of rows || []) {
    if (!String(r.name || '').trim()) continue;
    p.append(r.name, r.value ?? '');
  }
  return p.toString();
}

export function countVars(rule) {
  const set = new Set();
  const scan = (s) => {
    const re = /\$\{\*?([A-Za-z_][A-Za-z0-9_]*)\}/g;
    let m;
    while ((m = re.exec(String(s || '')))) set.add(m[1]);
  };
  const scanFields = (fs) => {
    for (const f of fs || []) scan(f.value);
  };
  const scanBody = (b) => {
    if (!b) return;
    scan(b.template);
    scanFields(b.fields);
    for (const c of b.captures || []) if (c.name) set.add(c.name);
  };
  if (rule?.mock) {
    scan(rule.mock.path);
    scanFields(rule.mock.query);
    scanFields(rule.mock.headers);
    scanBody(rule.mock.body);
  }
  if (rule?.upstream) {
    scan(rule.upstream.path);
    scanFields(rule.upstream.query);
    scanFields(rule.upstream.headers);
    scanBody(rule.upstream.body);
  }
  for (const k of Object.keys(rule?.examples || {})) set.add(k);
  return set.size;
}

export function ruleMethod(rule) {
  return rule?.mock?.method || (rule?.methods && rule.methods[0]) || '*';
}

export function ruleUpstreamMethod(rule) {
  return rule?.upstream?.method || (rule?.methods && rule.methods[0]) || '*';
}

export function ruleUpstreamURL(rule) {
  if (rule?.upstream) {
    const base = String(rule.upstream.base_url || '').replace(/\/+$/, '');
    const path = rule.upstream.path || '/';
    const q = (rule.upstream.query || [])
      .filter(f => f.name)
      .map(f => `${f.name}=${f.value || ''}`)
      .join('&');
    return base + (path.startsWith('/') ? path : '/' + path) + (q ? '?' + q : '');
  }
  return rule?.target_url || '';
}

export function deepClone(v) {
  if (typeof structuredClone === 'function') {
    try { return structuredClone(v); } catch { /* fallthrough */ }
  }
  return JSON.parse(JSON.stringify(v));
}

export function flattenHeaderList(headers) {
  if (Array.isArray(headers)) return headers;
  if (headers && typeof headers === 'object') return Object.entries(headers);
  return [];
}
