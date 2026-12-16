import { state, actions } from '../store.js';
import { api } from '../api.js';
import { t } from '../i18n.js';
import {
  deepClone, debounce, prettyJSON, isNoBodyMethod, truncate, fmtBytes, fmtRelative,
  MODE_META, modeMeta, parseQuery, localizeSummary, localizeServerMessage,
} from '../utils.js';

const { reactive, ref, computed, watch, onMounted, nextTick } = window.Vue;

const MODES = Object.entries(MODE_META).map(([key, meta]) => ({ key, ...meta }));
const MODE_ICONS = { normal: 'database', passthrough: 'arrowRight', intercept: 'shield', mock: 'zap' };
const FALLBACK_SKIP_HEADERS = new Set([
  'content-length', 'transfer-encoding', 'connection', 'content-encoding', 'keep-alive',
]);

const STANDARD_METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS', '*'];
const KEY_SOURCES = [
  { value: 'method', label: 'HTTP 方法', noName: true },
  { value: 'target_url', label: '最终上游 URL', noName: true },
  { value: 'path', label: '请求路径', noName: true },
  { value: 'path_var', label: '路径变量', placeholder: '变量名' },
  { value: 'query', label: 'Query 参数', placeholder: '参数名，* 表示全部' },
  { value: 'header', label: 'Header', placeholder: 'X-Token' },
  { value: 'body', label: 'Body 整体', noName: true },
  { value: 'body_json', label: 'Body JSON 点路径', placeholder: 'user.id' },
];

const ABS_URL_RE = /^([a-z][a-z0-9+.-]*:\/\/[^/?#]+)([^?#]*)(?:\?([^#]*))?(?:#.*)?$/i;

function parseUpstreamURLString(text, fallbackBase) {
  const s = String(text || '').trim();
  if (!s) throw new Error(t('请输入 URL'));
  const m = ABS_URL_RE.exec(s);
  if (m) {
    return { base_url: m[1], path: m[2] || '/', query: parseQuery(m[3] || '') };
  }
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) {
    throw new Error(t('URL 格式无法识别，请检查 http:// 或 https:// 后的主机部分'));
  }
  if (!String(fallbackBase || '').trim()) {
    throw new Error(t('请输入完整 URL（包含 http:// 或 https://）'));
  }
  const i = s.indexOf('?');
  const path = i >= 0 ? s.slice(0, i) : s;
  return {
    base_url: null,
    path: path.startsWith('/') ? path : '/' + path,
    query: parseQuery(i >= 0 ? s.slice(i + 1) : ''),
  };
}

function parseHeadersJSON(text) {
  let data;
  try {
    data = JSON.parse(String(text || '').trim());
  } catch {
    throw new Error(t('JSON 解析失败，请检查引号、逗号与括号'));
  }
  let rows;
  if (Array.isArray(data)) {
    rows = data.map(x => {
      if (!x || typeof x !== 'object') return null;
      const name = x.name ?? x.key ?? x.header;
      if (!name) return null;
      return { name: String(name).trim(), value: String(x.value ?? '') };
    }).filter(Boolean);
  } else if (data && typeof data === 'object') {
    rows = Object.entries(data).map(([name, value]) => ({ name: String(name).trim(), value: String(value ?? '') }));
  } else {
    throw new Error(t('需要一个 JSON 对象或数组'));
  }
  rows = rows.filter(r => r.name);
  if (!rows.length) throw new Error(t('没有识别到任何 Header'));
  return rows;
}

function stripCurlContinuations(text) {
  return String(text || '')
    .replace(/\r\n/g, '\n')
    .replace(/\r/g, '\n')
    .replace(/(\\|\^|`)\n/g, ' ')
    .trim();
}

// splitCurlCommands 把整页复制的多条 curl 拆开。DevTools 的 “Copy all as cURL”
// 会用换行或 “; ” 分隔命令，续行符已在 stripCurlContinuations 中合并。
function splitCurlCommands(text) {
  const flat = stripCurlContinuations(text).replace(/;\s*(?=curl(?:\.exe)?\s)/gi, '\n');
  const parts = [];
  let cur = null;
  for (const rawLine of flat.split('\n')) {
    const line = rawLine.replace(/^(?:PS[^>]*>\s*|\$\s+)/, '');
    if (/^\s*curl(?:\.exe)?\b/i.test(line)) {
      if (cur !== null) parts.push(cur);
      cur = line;
      continue;
    }
    if (cur === null) {
      if (!line.trim()) continue;
      cur = line;
      continue;
    }
    cur += '\n' + line;
  }
  if (cur !== null) parts.push(cur);
  return parts.map(p => p.trim()).filter(Boolean);
}

// parseCurlCommands 逐条解析，单条语法错误不影响其余命令。
function parseCurlCommands(text) {
  const out = [];
  for (const raw of splitCurlCommands(text)) {
    try {
      out.push(parseCurlCommand(raw));
    } catch {
      // 跳过无法解析的命令（例如粘贴内容里的说明文字）
    }
  }
  return out;
}

function tokenizeCurl(s) {
  const tokens = [];
  let cur = '';
  let quote = '';
  let hasToken = false;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (quote === "'") {
      if (ch === "'") { quote = ''; continue; }
      cur += ch; hasToken = true; continue;
    }
    if (quote === '"') {
      if (ch === '"') { quote = ''; continue; }
      if (ch === '\\' && i + 1 < s.length) {
        const nx = s[i + 1];
        if (nx === '"' || nx === '\\') { cur += nx; i++; hasToken = true; continue; }
      }
      cur += ch; hasToken = true; continue;
    }
    if (ch === "'" || ch === '"') { quote = ch; hasToken = true; continue; }
    if (/\s/.test(ch)) {
      if (hasToken) { tokens.push(cur); cur = ''; hasToken = false; }
      continue;
    }
    if (ch === '\\' && i + 1 < s.length) { cur += s[i + 1]; i++; hasToken = true; continue; }
    cur += ch; hasToken = true;
  }
  if (quote) throw new Error(t('引号未闭合，请检查 curl 命令中的引号'));
  if (hasToken) tokens.push(cur);
  return tokens;
}

function decodeBasicAuth(cred) {
  try { return 'Basic ' + btoa(cred); } catch { return 'Basic ' + cred; }
}

function parseCurlCommand(text) {
  let s = stripCurlContinuations(text);
  s = s.replace(/^(?:\$\s+|PS[^>]*>\s*)/i, '');
  if (!/^curl(?:\.exe)?\b/i.test(s)) throw new Error(t('没有找到 curl 命令，请以 curl 开头'));
  s = s.replace(/^curl(?:\.exe)?\b/i, '');
  const tokens = tokenizeCurl(s);
  let method = '';
  let url = '';
  let getWithData = false;
  const headers = [];
  const data = [];
  const ignoreWithValue = new Set(['-o', '--output', '-m', '--max-time', '--connect-timeout',
    '--retry', '--proxy', '-x', '--cacert', '--cert', '--key', '--resolve']);
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i];
    if (t === '-X' || t === '--request') { method = String(tokens[++i] || '').toUpperCase(); continue; }
    if (/^-X[A-Za-z]+$/.test(t)) { method = t.slice(2).toUpperCase(); continue; }
    if (t.startsWith('--') && t.includes('=')) {
      const eq = t.indexOf('=');
      const flag = t.slice(0, eq);
      const val = t.slice(eq + 1);
      if (flag === '--url') { url = val; continue; }
      if (flag === '--request') { method = val.toUpperCase(); continue; }
      if (flag === '--header') {
        const idx = val.indexOf(':');
        if (idx > 0) headers.push({ name: val.slice(0, idx).trim(), value: val.slice(idx + 1).trim() });
        continue;
      }
      if (['--data', '--data-raw', '--data-binary', '--data-urlencode'].includes(flag)) {
        data.push(val);
        continue;
      }
    }
    if (t === '-H' || t === '--header') {
      const h = tokens[++i] || '';
      const idx = h.indexOf(':');
      if (idx > 0) headers.push({ name: h.slice(0, idx).trim(), value: h.slice(idx + 1).trim() });
      continue;
    }
    if (t === '-d' || t === '--data' || t === '--data-raw' || t === '--data-binary' || t === '--data-urlencode') {
      data.push(tokens[++i] || '');
      continue;
    }
    if (t === '--url') { url = tokens[++i] || ''; continue; }
    if (t === '-G' || t === '--get') { getWithData = true; continue; }
    if (t === '-u' || t === '--user') {
      const cred = tokens[++i] || '';
      if (cred) headers.push({ name: 'Authorization', value: decodeBasicAuth(cred) });
      continue;
    }
    if (t === '-A' || t === '--user-agent') { headers.push({ name: 'User-Agent', value: tokens[++i] || '' }); continue; }
    if (t === '-e' || t === '--referer') { headers.push({ name: 'Referer', value: tokens[++i] || '' }); continue; }
    if (t === '-b' || t === '--cookie') { headers.push({ name: 'Cookie', value: tokens[++i] || '' }); continue; }
    if (t.startsWith('-')) {
      if (ignoreWithValue.has(t)) i++;
      continue;
    }
    if (!url) url = t;
  }
  if (!method) method = data.length && !getWithData ? 'POST' : 'GET';
  return { method, url, headers, data, getWithData };
}

function blankRule() {
  return {
    id: '',
    name: '',
    enabled: true,
    priority: 0,
    spec_version: 2,
    group_id: '',
    group_slug: '',
    mode: 'normal',
    fallback: {
      enabled: false,
      status: 200,
      content_type: 'application/json',
      headers: [],
      body: '',
      source_hash: '',
      source_note: '',
    },
    mock: {
      method: 'GET',
      path: '/api/',
      query: [],
      headers: [],
      body: { mode: 'none', template: '', fields: [], captures: [], strict: false },
      strict_query: false,
    },
    upstream: {
      method: 'GET',
      base_url: 'http://127.0.0.1:3000',
      path: '/api/',
      query: [],
      headers: [],
      body: { mode: 'none', template: '', fields: [], captures: [], strict: false },
      pass_query: false,
      query_override: false,
      header_mode: 'all',
    },
    examples: {},
    ws: { enabled: false, groups: [], unsolicited: [] },
    mock_response: {
      status: 200,
      content_type: 'application/json; charset=utf-8',
      delay_ms: 0,
      body: '{\n  "code": 0,\n  "data": {\n    "message": "ok"\n  }\n}',
      dataset: null,
      active_scenario: '',
      conditional_text: '',
      scenarios: [],
    },
    cache_enabled: true,
    cache_ttl: 0,
    cache_status: [],
    sse_replay: 'burst',
    key_parts: [],
    allow_match_only: false,
  };
}

function methodFromLegacy(rule) {
  const ms = (rule?.methods || []).filter(Boolean).map(x => String(x).toUpperCase());
  if (!ms.length) return '*';
  if (ms.includes('*')) return '*';
  if (ms.length === 1) return ms[0];
  return ms.join(',');
}

function normalizeBody(body, upstream) {
  const modes = upstream ? ['none', 'passthrough', 'json', 'text', 'form'] : ['none', 'json', 'text', 'form'];
  const b = body || {};
  const out = {
    mode: modes.includes(b.mode) ? b.mode : 'none',
    template: b.template || '',
    fields: Array.isArray(b.fields) ? b.fields.map(f => ({
      name: f.name || '', value: f.value ?? '', optional: !!f.optional, match: f.match || 'exact',
    })) : [],
    captures: Array.isArray(b.captures) ? b.captures.map(c => ({
      name: c.name || '', path: c.path || '', optional: !!c.optional,
    })) : [],
    strict: !!b.strict,
  };
  return out;
}

function normalizeFields(fields, upstream) {
  return (Array.isArray(fields) ? fields : []).map(f => ({
    name: f.name || '',
    value: f.value ?? '',
    match: upstream ? 'exact' : (f.match === 'exists' ? 'exists' : 'exact'),
    optional: !!f.optional,
  })).filter(f => f.name || f.value);
}

function normalizeWSFrames(frames) {
  return (Array.isArray(frames) ? frames : []).map(f => ({
    kind: f.kind === 'binary' ? 'binary' : 'text',
    data: String(f.data ?? ''),
    delay_ms: Math.max(0, Number(f.delay_ms || 0)),
  }));
}

function normalizeWS(ws) {
  const out = { enabled: !!ws?.enabled, groups: [], unsolicited: [] };
  for (const g of Array.isArray(ws?.groups) ? ws.groups : []) {
    out.groups.push({
      name: g.name || '',
      match: ['exact', 'contains', 'regex', 'json'].includes(g.match) ? g.match : 'exact',
      value: String(g.value ?? ''),
      path: g.path || '',
      kind: g.kind === 'binary' ? 'binary' : 'text',
      frames: normalizeWSFrames(g.frames),
      close: !!g.close,
      close_code: Number(g.close_code || 1000),
    });
  }
  out.unsolicited = normalizeWSFrames(ws?.unsolicited);
  return out;
}

function normalizeDraft(rule) {
  const d = blankRule();
  if (!rule) return d;
  d.id = rule.id || '';
  d.name = rule.name || '';
  d.enabled = rule.enabled !== false;
  d.priority = Number(rule.priority || 0);
  d.created_at = rule.created_at || '';
  d.updated_at = rule.updated_at || '';
  d.entry_count = rule.entry_count || 0;
  d.total_size = rule.total_size || 0;
  d.spec_version = 2;
  d.group_id = rule.group_id || '';
  d.group_slug = rule.group_slug || '';
  d.mode = MODE_META[rule.mode] ? rule.mode : 'normal';
  const fb = rule.fallback || {};
  d.fallback = {
    enabled: !!fb.enabled,
    status: Number(fb.status || 200),
    content_type: fb.content_type || 'application/json',
    headers: Object.entries(fb.headers || {}).map(([name, value]) => ({ name, value: String(value ?? '') })),
    body: fb.body || '',
    source_hash: fb.source_hash || '',
    source_note: fb.source_note || '',
  };
  d.cache_enabled = rule.cache_enabled === undefined ? true : !!rule.cache_enabled;
  d.cache_ttl = Number(rule.cache_ttl || 0);
  d.cache_status = Array.isArray(rule.cache_status) ? rule.cache_status.map(Number).filter(n => n >= 100 && n <= 599) : [];
  d.sse_replay = rule.sse_replay === 'interval' ? 'interval' : 'burst';
  d.key_parts = (Array.isArray(rule.key_parts) ? rule.key_parts : []).map(k => ({
    source: k.source || 'header', name: k.name || '', required: !!k.required,
  }));
  d.allow_match_only = !!rule.allow_match_only;
  d.ws = normalizeWS(rule.ws);
  const mr = rule.mock_response || {};
  const fmtTpl = (tpl, body) => {
    if (tpl !== undefined && tpl !== null && tpl !== '') {
      try { return typeof tpl === 'string' ? tpl : JSON.stringify(tpl, null, 2); } catch { /* ignore */ }
    }
    return body || '';
  };
  d.mock_response = {
    status: Number(mr.status || 200),
    content_type: mr.content_type || 'application/json; charset=utf-8',
    delay_ms: Math.max(0, Number(mr.delay_ms || 0)),
    body: mr.dataset ? fmtTpl(mr.template, mr.body || '') : fmtTpl(mr.template, mr.body || '{\n  "code": 0,\n  "data": {}\n}'),
    dataset: mr.dataset ? {
      name: String(mr.dataset.name || ''),
      op: String(mr.dataset.op || 'list'),
      id_param: String(mr.dataset.id_param || 'id'),
      envelope: String(mr.dataset.envelope || 'data'),
      default_size: Number(mr.dataset.default_size || 10),
      page_param: String(mr.dataset.page_param || ''),
      size_param: String(mr.dataset.size_param || ''),
      search_param: String(mr.dataset.search_param || ''),
      sort_param: String(mr.dataset.sort_param || ''),
      _filter_text: Array.isArray(mr.dataset.filter_fields) ? mr.dataset.filter_fields.join(', ') : '',
      _preset_text: mr.dataset.preset ? fmtTpl({}, JSON.stringify(mr.dataset.preset)) : '',
    } : null,
    active_scenario: mr.active_scenario || '',
    conditional_text: Array.isArray(mr.conditional_scenarios) && mr.conditional_scenarios.length
      ? JSON.stringify(mr.conditional_scenarios, null, 2) : '',
    scenarios: (Array.isArray(mr.scenarios) ? mr.scenarios : []).map((sc, idx) => ({
      id: sc.id || ('scenario-' + (idx + 1)),
      name: sc.name || sc.id || t('场景 {n}', { n: idx + 1 }),
      status: Number(sc.status || 200),
      content_type: sc.content_type || 'application/json; charset=utf-8',
      delay_ms: Math.max(0, Number(sc.delay_ms || 0)),
      body: fmtTpl(sc.template, sc.body || '{}'),
    })),
  };
  d.examples = {};
  for (const [k, v] of Object.entries(rule.examples || {})) d.examples[k] = String(v ?? '');

  const mock = rule.mock || {};
  const upstream = rule.upstream || {};
  d.mock = {
    method: (mock.method || methodFromLegacy(rule) || 'GET').toUpperCase(),
    path: mock.path || rule.local_path || '/',
    query: normalizeFields(mock.query, false),
    headers: normalizeFields(mock.headers, false),
    body: normalizeBody(mock.body, false),
    strict_query: !!mock.strict_query,
  };
  d.upstream = {
    method: (upstream.method || d.mock.method || 'GET').toUpperCase(),
    base_url: upstream.base_url || '',
    path: upstream.path || '/',
    query: normalizeFields(upstream.query, true),
    headers: normalizeFields(upstream.headers, true),
    body: normalizeBody(upstream.body, true),
    pass_query: !!upstream.pass_query,
    query_override: !!upstream.query_override,
    header_mode: upstream.header_mode === 'defined' ? 'defined' : 'all',
  };
  if (rule.legacy && !rule.mock) {
    d._legacyWarning = rule.spec_warning || t('该旧规则无法自动转换为新模型。');
  }
  return d;
}

function sourceLabel(s) {
  const str = String(s || '');
  if (str === 'path') return t('路径');
  if (str === 'body') return 'Body';
  if (str.startsWith('query:')) return 'Query ' + str.slice(6);
  if (str.startsWith('header:')) return 'Header ' + str.slice(7);
  if (str.startsWith('body:')) return 'Body ' + str.slice(5);
  return str;
}

function methodNoBody(method) { return isNoBodyMethod(method); }

export default {
  name: 'RuleEditorView',
  setup() {
    const draft = reactive(blankRule());
    const ready = ref(false);
    const newTipOpen = ref(true);
    const loadError = ref('');
    const saving = ref(false);
    const validating = ref(false);
    const validateError = ref('');
    const report = ref(null);
    const mockTab = ref('params');
    const upTab = ref('params');
    const previewTab = ref('sample');
    const showCaptures = ref(false);
    const statusText = ref('');
    const activeVar = ref('');
    const acOpen = ref(false);
    const acItems = ref([]);
    const acIndex = ref(0);
    const acStyle = ref({});
    const acPrefix = ref('');
    const seq = { n: 0 };
    let suppressWatch = false;
    let acAnchor = null;
    let ignoreNextInput = false;

    const nameInput = ref(null);
    const nameError = ref(false);
    const importOpen = ref(false);
    const importKind = ref('');
    const importText = ref('');
    const importURL = ref('');
    const importPick = ref(0);
    const importError = ref('');

    const IMPORT_META = {
      url: {
        title: '从 URL 导入上游配置',
        hint: '粘贴完整 URL，会自动拆分 Base URL、上游路径与 Query。也可以只粘贴以 / 开头的路径。',
        placeholder: 'https://api.example.com/v1/users/${id}?page=1&size=20',
      },
      headers: {
        title: '用 JSON 配置上游 Header',
        hint: '支持对象或数组，例如 {"Authorization":"Bearer ${token}"} 或 [{"name":"X-Trace","value":"abc"}]。',
        placeholder: '{\n  "Authorization": "Bearer ${token}",\n  "X-Trace": "abc"\n}',
      },
      curl: {
        title: '从 cURL 导入上游请求',
        hint: '支持 Linux（反斜杠续行）与 Windows（^ 续行）写法；整页复制出多条 curl 时会列出全部命令，可选择导入其中一条。URL 识别失败时可在下方手动填写。',
        placeholder: "curl -X POST 'https://api.example.com/v1/users?id=1' \\\n  -H 'Content-Type: application/json' \\\n  -d '{\"name\":\"demo\"}'",
      },
    };
    const importMeta = computed(() => {
      const meta = IMPORT_META[importKind.value] || IMPORT_META.url;
      return { ...meta, title: t(meta.title), hint: t(meta.hint) };
    });
    const curlCandidates = computed(() => {
      if (importKind.value !== 'curl') return [];
      return parseCurlCommands(importText.value)
        .filter(c => c.url)
        .map(c => ({ method: c.method, url: c.url }));
    });
    watch(curlCandidates, (list) => {
      if (importPick.value >= list.length) importPick.value = 0;
    });

    const isNew = computed(() => state.route.id === 'new');
    const selectedGroup = computed(() => state.groups.find(g => g.id === draft.group_id) || null);
    const groupSlug = computed(() => selectedGroup.value?.slug || draft.group_slug || '');
    const effectiveLocalPath = computed(() => {
      const path = String(draft.mock.path || '/');
      const p = path.startsWith('/') ? path : '/' + path;
      return '/redirect/' + (groupSlug.value || t('{分组}')) + p;
    });
    const modeInfo = computed(() => modeMeta(draft.mode));
    const isIntercept = computed(() => draft.mode === 'intercept');
    const isPassthrough = computed(() => draft.mode === 'passthrough');
    const isMock = computed(() => draft.mode === 'mock');
    const mockPreviewText = ref('');
    const mockPreviewErr = ref('');
    const mockPreviewLoading = ref(false);
    const cacheHint = computed(() => {
      if (isIntercept.value) return t('拦截模式必须开启缓存：命中直接返回，未命中返回默认响应。');
      if (isPassthrough.value) return t('透传模式每次都会回源，缓存用于记录最后一次响应。');
      return t('关闭时每次请求都回源。');
    });
    const fbPickerOpen = ref(false);
    const fbEntries = ref([]);
    const fbLoading = ref(false);
    const fbQuery = ref('');
    const fbError = ref('');
    const methodDiff = computed(() => String(draft.mock.method || '').toUpperCase() !== String(draft.upstream.method || '').toUpperCase());
    const methodDiffText = computed(() => {
      const a = draft.mock.method || '*';
      const b = draft.upstream.method || '*';
      if (a === b) return '';
      if (b === '*') return t('{from} 请求将沿用原方法转发', { from: a });
      return t('{from} 请求将被转换为 {to} 发送', { from: a, to: b });
    });
    const methodHint = computed(() => {
      const a = String(draft.mock.method || '').toUpperCase();
      const b = String(draft.upstream.method || '').toUpperCase();
      const mockMode = draft.mock.body?.mode || 'none';
      const upMode = draft.upstream.body?.mode || 'none';
      if (methodNoBody(a) && !methodNoBody(b) && ['json', 'text', 'form'].includes(upMode)) {
        return t('上游 Body 只能由本服务 Path/Query/Header 中的变量和常量构造，无法从客户端 Body 取值。');
      }
      if (!methodNoBody(a) && mockMode !== 'none' && methodNoBody(b)) {
        return t('本服务 Body 中的变量必须在上游 Path/Query/Header 中使用，否则校验失败。');
      }
      if ((a === 'OPTIONS' && mockMode !== 'none') || (b === 'OPTIONS' && upMode !== 'none')) {
        return t('OPTIONS 允许携带 Body，但多数上游会忽略；请确认上游是否会读取。');
      }
      return '';
    });
    const mockMethodOptions = computed(() => {
      const m = draft.mock.method || 'GET';
      return STANDARD_METHODS.includes(m) ? STANDARD_METHODS : [m, ...STANDARD_METHODS];
    });
    const upMethodOptions = computed(() => {
      const m = draft.upstream.method || 'GET';
      return STANDARD_METHODS.includes(m) ? STANDARD_METHODS : [m, ...STANDARD_METHODS];
    });
    const localBodyDisabled = computed(() => methodNoBody(draft.mock.method));
    const upBodyDisabled = computed(() => methodNoBody(draft.upstream.method));
    const pathVars = computed(() => {
      const out = [];
      const re = /\$\{\*?([A-Za-z_][A-Za-z0-9_]*)\}/g;
      let m;
      while ((m = re.exec(String(draft.mock.path || '')))) if (!out.includes(m[1])) out.push(m[1]);
      return out;
    });
    const upstreamBasePreview = computed(() => {
      const base = String(draft.upstream.base_url || '').replace(/\/+$/, '');
      const path = draft.upstream.path || '/';
      return (base || t('（未填写 Base URL）')) + (path.startsWith('/') ? path : '/' + path);
    });
    const mockBodyPlaceholder = computed(() => (
      draft.mock.body.mode === 'json' ? '{"id": "${id}"}' : t('文本模板，可使用 ${变量名}')
    ));
    const upBodyPlaceholder = computed(() => (
      draft.upstream.body.mode === 'json' ? '{"id": "${id}"}' : t('文本模板，可使用 ${变量名}')
    ));
    const variables = computed(() => report.value?.variables || []);
    const errors = computed(() => report.value?.errors || []);
    const warnings = computed(() => report.value?.warnings || []);
    const valid = computed(() => !!report.value?.valid);
    const errorCount = computed(() => errors.value.length);
    const warningCount = computed(() => warnings.value.length);
    const mappedCount = computed(() => variables.value.filter(v => v.status === 'ok').length);
    const sample = computed(() => report.value?.sample || null);
    const upstreamPreview = computed(() => report.value?.upstream || null);
    const sampleHeaders = computed(() => Object.entries(sample.value?.headers || {}));
    const upHeaders = computed(() => Object.entries(upstreamPreview.value?.headers || {}));
    const page = computed(() => state.route);
    const legacyWarning = computed(() => draft._legacyWarning || '');
    const wsGroups = computed(() => draft.ws?.groups || []);
    const wsUnsolicited = computed(() => draft.ws?.unsolicited || []);
    const wsConfigured = computed(() => wsGroups.value.length > 0 || wsUnsolicited.value.length > 0);
    const wsDeclared = computed(() => !!(draft.ws?.enabled || wsConfigured.value));
    const wsMethodOk = computed(() => {
      const m = String(draft.mock.method || '').toUpperCase();
      return m === '*' || m.split(',').some(x => x.trim() === 'GET');
    });

    const scheduleValidate = debounce(() => { if (ready.value) validate(); }, 420);

    watch(draft, () => { if (!suppressWatch) scheduleValidate(); }, { deep: true });
    watch(() => draft.mock.method, (m) => {
      if (!ready.value) return;
      if (methodNoBody(m) && draft.mock.body.mode !== 'none') {
        draft.mock.body.mode = 'none';
        actions.notify(t('本服务为 GET/HEAD，已关闭 Body'), 'info', 1800);
      }
    });
    watch(() => draft.upstream.method, (m) => {
      if (!ready.value) return;
      const mode = draft.upstream.body.mode;
      if (methodNoBody(m) && mode !== 'none') {
        draft.upstream.body.mode = 'none';
        actions.notify(t('上游为 GET/HEAD，已关闭上游 Body'), 'info', 1800);
      }
    });
    watch(localBodyDisabled, (disabled) => {
      if (disabled) mockTab.value = 'params';
    });
    watch(upBodyDisabled, (disabled) => {
      if (disabled) upTab.value = 'params';
    });

    function replaceDraft(next) {
      suppressWatch = true;
      for (const k of Object.keys(draft)) delete draft[k];
      Object.assign(draft, next);
      statusText.value = (draft.cache_status || []).join(', ');
      suppressWatch = false;
    }

    async function loadDraft() {
      ready.value = false;
      loadError.value = '';
      report.value = null;
      validateError.value = '';
      if (!state.groupsLoaded) await actions.loadGroups({ silent: true });
      if (isNew.value) {
        const seed = state.ruleDraft ? deepClone(state.ruleDraft) : blankRule();
        state.ruleDraft = null;
        const base = blankRule();
        for (const k of Object.keys(base)) {
          if (seed[k] === undefined) seed[k] = base[k];
        }
        if (!seed.group_id && state.rulesGroup) seed.group_id = state.rulesGroup;
        if (!seed.group_id && state.groups.length === 1) seed.group_id = state.groups[0].id;
        if (!String(seed.name || '').trim()) seed.name = t('新规则');
        replaceDraft(normalizeDraft(seed));
      } else {
        // 录制等后台操作会直接更新规则，进入编辑器时重新拉取，避免展示旧对话组。
        await actions.loadRules({ silent: true });
        const found = state.rules.find(r => r.id === state.route.id);
        if (!found) {
          loadError.value = t('规则不存在或已被删除。');
          ready.value = true;
          return;
        }
        replaceDraft(normalizeDraft(found));
      }
      ready.value = true;
      await validate();
    }

    async function validate() {
      const my = ++seq.n;
      validating.value = true;
      validateError.value = '';
      if (!draft.group_id) {
        const msg = t('请先选择规则分组');
        report.value = { valid: false, errors: [msg], warnings: [], variables: [], summary: msg };
        validating.value = false;
        return;
      }
      try {
        const r = await api.validateRule(buildPayload());
        if (my !== seq.n) return;
        report.value = {
          ...r,
          summary: localizeSummary(r.summary),
          errors: (r.errors || []).map(localizeServerMessage),
          warnings: (r.warnings || []).map(localizeServerMessage),
          variables: (r.variables || []).map(v => ({ ...v, message: v.message ? localizeServerMessage(v.message) : v.message })),
        };
      } catch (e) {
        if (my !== seq.n) return;
        validateError.value = e.message;
        report.value = { valid: false, errors: [e.message], warnings: [], variables: [], summary: t('校验请求失败') };
      } finally {
        if (my === seq.n) validating.value = false;
      }
    }

    function parseStatusNums(text) {
      const nums = String(text || '').split(/[\s,，;；]+/).map(Number)
        .filter(n => Number.isInteger(n) && n >= 100 && n <= 599);
      return [...new Set(nums)];
    }

    function applyStatusText(text) {
      const nums = parseStatusNums(text);
      if (JSON.stringify(nums) !== JSON.stringify(draft.cache_status || [])) {
        draft.cache_status = nums;
      }
      statusText.value = nums.join(', ');
    }

    function buildPayload() {
      const p = deepClone(draft);
      delete p._legacyWarning;
      delete p.legacy;
      delete p.spec_warning;
      delete p.entry_count;
      delete p.total_size;
      delete p.errors;
      delete p.warnings;
      delete p.group_slug;
      delete p.group_name;
      p.spec_version = 2;
      p.mode = MODE_META[p.mode] ? p.mode : 'normal';
      p.group_id = draft.group_id || '';
      p.fallback = {
        enabled: !!draft.fallback.enabled,
        status: Number(draft.fallback.status) || 200,
        content_type: String(draft.fallback.content_type || '').trim(),
        headers: mapHeaders(draft.fallback.headers),
        body: draft.fallback.body || '',
        source_hash: draft.fallback.source_hash || '',
        source_note: draft.fallback.source_note || '',
      };
      p.name = String(p.name || '').trim();
      p.examples = {};
      for (const [k, v] of Object.entries(draft.examples || {})) p.examples[k] = String(v ?? '');
      p.key_parts = (p.key_parts || []).filter(k => k.source);
      p.cache_status = parseStatusNums(statusText.value);
      p.ws = {
        enabled: wsDeclared.value,
        groups: (draft.ws?.groups || []).map(g => ({
          name: String(g.name || '').trim(),
          match: g.match || 'exact',
          value: g.value ?? '',
          path: g.path || '',
          kind: g.kind === 'binary' ? 'binary' : 'text',
          frames: (g.frames || []).map(f => ({
            kind: f.kind === 'binary' ? 'binary' : 'text',
            data: f.data ?? '',
            delay_ms: Math.max(0, Number(f.delay_ms || 0)),
          })),
          close: !!g.close,
          close_code: g.close ? (Number(g.close_code) || 1000) : 0,
        })),
        unsolicited: (draft.ws?.unsolicited || []).map(f => ({
          kind: f.kind === 'binary' ? 'binary' : 'text',
          data: f.data ?? '',
          delay_ms: Math.max(0, Number(f.delay_ms || 0)),
        })),
      };
      if (p.mode === 'mock') {
        const mr = draft.mock_response || {};
        const splitTpl = (text, ct) => {
          const s = String(text || '').trim();
          if (s && String(ct || 'json').toLowerCase().includes('json')) {
            try { return { template: JSON.parse(s), body: '' }; } catch { /* fallback to text body */ }
          }
          return { body: String(text || '') };
        };
        const ds = mr.dataset && String(mr.dataset.name || '').trim() ? {
          name: String(mr.dataset.name).trim(),
          op: String(mr.dataset.op || 'list').trim(),
          id_param: String(mr.dataset.id_param || 'id').trim(),
          envelope: String(mr.dataset.envelope || 'data').trim(),
          default_size: Number(mr.dataset.default_size || 10) || 10,
          page_param: String(mr.dataset.page_param || '').trim(),
          size_param: String(mr.dataset.size_param || '').trim(),
          search_param: String(mr.dataset.search_param || '').trim(),
          sort_param: String(mr.dataset.sort_param || '').trim(),
          filter_fields: String(mr.dataset._filter_text || '').split(/[\s,，]+/).map(x => x.trim()).filter(Boolean),
        } : null;
        if (ds) {
          const presetRaw = String(mr.dataset._preset_text || '').trim();
          if (presetRaw) {
            try {
              const preset = JSON.parse(presetRaw);
              if (!preset || typeof preset !== 'object' || Array.isArray(preset)) throw new Error(t('必须是 JSON 对象'));
              ds.preset = preset;
            } catch (e) {
              throw new Error(t('数据集 preset JSON 无效：{msg}', { msg: e.message }));
            }
          }
        }
        let conditional = [];
        const condRaw = String(mr.conditional_text || '').trim();
        if (condRaw) {
          try {
            conditional = JSON.parse(condRaw);
            if (!Array.isArray(conditional)) throw new Error(t('必须是 JSON 数组'));
          } catch (e) {
            throw new Error(t('条件场景 conditional_scenarios JSON 无效：{msg}', { msg: e.message }));
          }
        }
        const base = ds ? {} : splitTpl(mr.body, mr.content_type);
        p.mock_response = {
          status: Number(mr.status) || 200,
          content_type: String(mr.content_type || 'application/json; charset=utf-8').trim(),
          delay_ms: Math.max(0, Number(mr.delay_ms || 0)),
          active_scenario: String(mr.active_scenario || '').trim(),
          ...base,
          ...(ds ? { dataset: ds } : {}),
          ...(conditional.length ? { conditional_scenarios: conditional } : {}),
          scenarios: (mr.scenarios || []).map((sc, idx) => {
            const sub = splitTpl(sc.body, sc.content_type);
            return {
              id: String(sc.id || ('scenario-' + (idx + 1))).trim(),
              name: String(sc.name || sc.id || t('场景 {n}', { n: idx + 1 })).trim(),
              status: Number(sc.status) || 200,
              content_type: String(sc.content_type || 'application/json; charset=utf-8').trim(),
              delay_ms: Math.max(0, Number(sc.delay_ms || 0)),
              ...sub,
            };
          }),
        };
        p.upstream = null;
      } else {
        delete p.mock_response;
      }
      return p;
    }

    async function save() {
      if (loadError.value || saving.value) return;
      if (!String(draft.name || '').trim()) {
        actions.notify(t('请先填写规则名称（页面顶部的标题输入框）'), 'error', 4600);
        focusName();
        return;
      }
      if (!draft.group_id) {
        actions.notify(t('请先选择规则分组，规则入口统一为 /redirect/{分组}/...'), 'error', 4200);
        return;
      }
      saving.value = true;
      try {
        await validate();
        if (!report.value?.valid) {
          actions.notify(report.value?.errors?.[0] || t('规则校验未通过'), 'error', 4600);
          return;
        }
        const payload = buildPayload();
        const saved = isNew.value
          ? await api.createRule(payload)
          : await api.updateRule(draft.id || state.route.id, payload);
        actions.notify(t('规则已保存'));
        await Promise.all([actions.loadRules({ silent: true }), actions.loadGroups({ silent: true }), actions.loadStats({ silent: true })]);
        if (isNew.value) {
          actions.navigate('/rules/' + encodeURIComponent(saved.id));
        } else {
          replaceDraft(normalizeDraft(saved));
          await validate();
        }
      } catch (e) {
        actions.notify(t('保存失败：{msg}', { msg: e.message }), 'error', 5200);
      } finally {
        saving.value = false;
      }
    }

    async function removeRule() {
      if (isNew.value) return;
      const ok = await actions.deleteRule(draft);
      if (ok) actions.navigate('/rules');
    }

    async function tryRule() {
      await actions.fillConsoleFromRule(buildPayload());
    }

    function back() { actions.navigate('/rules'); }

    function setMode(mode) {
      if (!MODE_META[mode]) return;
      draft.mode = mode;
      if ((mode === 'intercept' || mode === 'passthrough') && !draft.cache_enabled) {
        draft.cache_enabled = true;
        actions.notify(mode === 'intercept' ? t('拦截模式需要缓存，已自动启用') : t('透传模式需要缓存记录响应，已自动启用'), 'info', 2600);
      }
      if (mode === 'intercept' && !draft.fallback.enabled) {
        actions.notify(t('拦截模式未命中缓存时返回默认响应，请在下方配置'), 'info', 3200);
      }
      if (mode === 'mock' && isNew.value) {
        draft.cache_enabled = false;
      }
    }

    function addMockScenario() {
      if (!draft.mock_response) draft.mock_response = { status: 200, content_type: 'application/json; charset=utf-8', delay_ms: 0, body: '{}', dataset: null, active_scenario: '', conditional_text: '', scenarios: [] };
      const idx = (draft.mock_response.scenarios || []).length + 1;
      draft.mock_response.scenarios.push({
        id: 'scene-' + idx,
        name: t('异常场景 {n}', { n: idx }),
        status: 500,
        content_type: 'application/json; charset=utf-8',
        delay_ms: 0,
        body: '{\n  "code": 500,\n  "message": "' + t('模拟异常') + '"\n}',
      });
    }

    function bindMockDataset() {
      if (!draft.mock_response) draft.mock_response = { status: 200, content_type: 'application/json; charset=utf-8', delay_ms: 0, body: '', dataset: null, active_scenario: '', conditional_text: '', scenarios: [] };
      draft.mock_response.dataset = {
        name: '',
        op: draft.mock.method === 'POST' ? 'create' : (draft.mock.method === 'DELETE' ? 'delete' : (draft.mock.path || '').includes('${') ? (draft.mock.method === 'PATCH' ? 'patch' : (draft.mock.method === 'PUT' ? 'update' : 'get')) : 'list'),
        id_param: 'id',
        envelope: 'data',
        default_size: 10,
        page_param: '',
        size_param: '',
        search_param: '',
        sort_param: '',
        _filter_text: '',
        _preset_text: '',
      };
    }

    function removeMockDataset() {
      if (!draft.mock_response) return;
      draft.mock_response.dataset = null;
      if (!draft.mock_response.body) {
        draft.mock_response.body = '{\n  "code": 0,\n  "data": {}\n}';
      }
    }

    function removeMockScenario(idx) {
      const list = draft.mock_response?.scenarios;
      if (!Array.isArray(list)) return;
      const removed = list.splice(idx, 1)[0];
      if (removed && draft.mock_response.active_scenario === removed.id) {
        draft.mock_response.active_scenario = '';
      }
    }

    async function previewMock() {
      const ds = draft.mock_response?.dataset;
      if (ds && String(ds.name || '').trim()) {
        mockPreviewErr.value = '';
        mockPreviewText.value = t('该规则已绑定有状态数据集「{name}」（{op}），响应数据来自 SQLite 数据集表而非模板。\n请保存后直接请求入口地址（/redirect/{group}{path}）验证；如需重置数据，可在下方数据集管理中重置。', {
          name: ds.name, op: ds.op, group: groupSlug.value || t('{分组}'), path: effectiveLocalPath.value || '',
        });
        return;
      }
      mockPreviewLoading.value = true;
      mockPreviewErr.value = '';
      try {
        const mr = draft.mock_response || {};
        const sc = mr.active_scenario ? (mr.scenarios || []).find(s => s.id === mr.active_scenario) : null;
        const raw = sc ? sc.body : mr.body;
        const ct = (sc ? sc.content_type : mr.content_type) || 'application/json; charset=utf-8';
        const payload = { content_type: ct, vars: { ...(draft.examples || {}) } };
        if (ct.toLowerCase().includes('json')) {
          try { payload.template = JSON.parse(raw); } catch { payload.body = raw; }
        } else {
          payload.body = raw;
        }
        const res = await api.aiPreview(payload);
        mockPreviewText.value = res.rendered !== undefined ? JSON.stringify(res.rendered, null, 2) : (res.rendered_text || '');
      } catch (e) {
        mockPreviewErr.value = e.message;
        mockPreviewText.value = '';
      } finally {
        mockPreviewLoading.value = false;
      }
    }

    function enableWS() {
      if (!draft.ws) draft.ws = { enabled: false, groups: [], unsolicited: [] };
      draft.ws.enabled = true;
      if (!wsMethodOk.value) {
        draft.mock.method = 'GET';
        actions.notify(t('WebSocket 握手固定为 GET，已把本服务方法改为 GET'), 'info', 3800);
      }
      if (!wsConfigured.value && draft.mode !== 'passthrough') {
        setMode('passthrough');
        actions.notify(t('WebSocket 尚未配置对话组：已切换为透传，连接上游后自动录制'), 'info', 4800);
      }
    }

    function disableWS() {
      if (wsConfigured.value) {
        actions.notify(t('已有对话组，无法取消 WebSocket；如需改成 HTTP 规则，请先清空对话组'), 'info', 4600);
        return;
      }
      if (draft.ws) draft.ws.enabled = false;
      actions.notify(t('已取消 WebSocket 标记，运行模式保持不变'), 'info', 3200);
    }

    function focusName() {
      nameError.value = true;
      nextTick(() => {
        const el = nameInput.value;
        if (!el) return;
        el.scrollIntoView({ behavior: 'smooth', block: 'center' });
        el.focus();
        try { el.select(); } catch { /* ignore */ }
      });
    }

    function toUpstreamQuery(rows) {
      return rows
        .filter(r => String(r.name || '').trim())
        .map(r => ({ name: String(r.name).trim(), value: r.value ?? '' }));
    }
    function openImport(kind) {
      importKind.value = kind;
      importText.value = '';
      importURL.value = '';
      importPick.value = 0;
      importError.value = '';
      importOpen.value = true;
    }
    function closeImport() {
      importOpen.value = false;
    }
    function applyURLImport(text) {
      const parsed = parseUpstreamURLString(text, draft.upstream.base_url);
      if (parsed.base_url) draft.upstream.base_url = parsed.base_url;
      draft.upstream.path = parsed.path;
      draft.upstream.query = toUpstreamQuery(parsed.query);
    }
    function applyHeadersImport(text) {
      draft.upstream.headers = parseHeadersJSON(text).map(h => ({ name: h.name, value: h.value }));
      upTab.value = 'headers';
    }
    function applyCurlImport(text, manualURL, pick = 0) {
      const all = parseCurlCommands(text);
      if (!all.length) throw new Error(t('没有找到 curl 命令，请以 curl 开头'));
      const idx = Math.min(Math.max(0, Number(pick) || 0), all.length - 1);
      const parsed = all[idx];
      const rawURL = String(parsed.url || manualURL || '').trim();
      if (!rawURL) throw new Error(t('没有识别到 URL，请在下方“手动指定 URL”中填写后重试'));
      const u = parseUpstreamURLString(rawURL, draft.upstream.base_url);
      if (u.base_url) draft.upstream.base_url = u.base_url;
      draft.upstream.path = u.path;
      const dataBody = parsed.data.join('&');
      let query = u.query;
      if (parsed.getWithData && dataBody) query = query.concat(parseQuery(dataBody));
      draft.upstream.query = toUpstreamQuery(query);
      if (parsed.headers.length) {
        draft.upstream.headers = parsed.headers.map(h => ({ name: h.name, value: h.value }));
      }
      draft.upstream.method = parsed.method;
      if (!parsed.getWithData && dataBody) {
        if (methodNoBody(parsed.method)) {
          draft.upstream.query = toUpstreamQuery(query.concat(parseQuery(dataBody)));
        } else {
          const ct = parsed.headers.find(h => h.name.toLowerCase() === 'content-type')?.value || '';
          let mode = 'text';
          if (/json/i.test(ct)) mode = 'json';
          else if (/x-www-form-urlencoded/i.test(ct)) mode = 'form';
          else if (!ct && dataBody.includes('=') && !dataBody.trim().startsWith('{') && !dataBody.trim().startsWith('[')) mode = 'form';
          if (mode === 'form') {
            draft.upstream.body = {
              mode: 'form',
              template: '',
              fields: parseQuery(dataBody).map(r => ({ name: r.name, value: r.value })),
              captures: [],
              strict: false,
            };
          } else {
            draft.upstream.body = {
              ...draft.upstream.body, mode, template: dataBody, fields: [], captures: [], strict: false,
            };
          }
          upTab.value = 'body';
        }
      }
      return all.length > 1 ? t('已从 {total} 条 curl 中导入第 {n} 条（{method}）', { total: all.length, n: idx + 1, method: parsed.method }) : '';
    }
    function applyImport() {
      importError.value = '';
      try {
        let note = '';
        if (importKind.value === 'url') applyURLImport(importText.value);
        else if (importKind.value === 'headers') applyHeadersImport(importText.value);
        else if (importKind.value === 'curl') note = applyCurlImport(importText.value, importURL.value, importPick.value);
        importOpen.value = false;
        actions.notify(note || t('已写入上游配置'), 'success', note ? 3200 : 2000);
      } catch (e) {
        importError.value = e.message || String(e);
      }
    }

    function mapHeaders(rows) {
      const out = {};
      for (const r of rows || []) {
        const name = String(r.name || '').trim();
        if (name) out[name] = String(r.value ?? '');
      }
      return out;
    }
    function addFallbackHeader() {
      draft.fallback.headers.push({ name: '', value: '' });
    }
    function clearFallback() {
      draft.fallback.body = '';
      draft.fallback.headers = [];
      draft.fallback.source_hash = '';
      draft.fallback.source_note = '';
    }

    async function loadFallbackEntries() {
      fbLoading.value = true;
      fbError.value = '';
      try {
        const data = await api.entries({ limit: 40, offset: 0, q: fbQuery.value.trim() });
        fbEntries.value = Array.isArray(data?.items) ? data.items : [];
      } catch (e) {
        fbError.value = e.message;
      } finally {
        fbLoading.value = false;
      }
    }
    const searchFallback = debounce(loadFallbackEntries, 320);
    function openFallbackPicker() {
      fbPickerOpen.value = true;
      fbQuery.value = '';
      loadFallbackEntries();
    }
    async function pickFallback(entry) {
      try {
        const detail = await api.entry(entry.key_hash);
        draft.fallback.enabled = true;
        draft.fallback.status = detail.status || 200;
        draft.fallback.content_type = detail.content_type || 'text/plain; charset=utf-8';
        draft.fallback.body = detail.body_binary ? '' : (detail.body || '');
        draft.fallback.headers = Object.entries(detail.resp_headers || {})
          .filter(([name]) => !FALLBACK_SKIP_HEADERS.has(String(name).toLowerCase()))
          .map(([name, value]) => ({ name, value: String(value ?? '') }));
        draft.fallback.source_hash = detail.key_hash || entry.key_hash;
        draft.fallback.source_note = [entry.rule_name, entry.target_url].filter(Boolean).join(' · ');
        fbPickerOpen.value = false;
        actions.notify(detail.body_binary ? t('已载入缓存状态与 Headers；二进制响应体需手动填写') : t('已从缓存载入默认响应'), 'success', 2400);
      } catch (e) {
        actions.notify(t('读取缓存失败：{msg}', { msg: e.message }), 'error', 4200);
      }
    }

    function addField(list, upstream) {
      list.push(upstream
        ? { name: '', value: '' }
        : { name: '', value: '', match: 'exact', optional: false });
    }
    function addCapture() {
      draft.mock.body.captures.push({ name: '', path: '', optional: false });
      showCaptures.value = true;
    }
    function addKeyPart() {
      draft.key_parts.push({ source: 'header', name: '', required: false });
    }
    function addWSGroup() {
      draft.ws.groups.push({
        name: '', match: 'exact', value: '', path: '', kind: 'text',
        frames: [{ kind: 'text', data: '', delay_ms: 0 }],
        close: false, close_code: 1000,
      });
    }
    function addWSFrame(list) {
      list.push({ kind: 'text', data: '', delay_ms: 0 });
    }
    function moveItem(list, index, delta) {
      const target = index + delta;
      if (target < 0 || target >= list.length) return;
      const [item] = list.splice(index, 1);
      list.splice(target, 0, item);
    }

    // 拖拽排序：key 区分不同列表（groups / frames:{gi} / unsolicited）
    const wsDrag = ref(null);
    const wsOver = ref(null);
    function wsDragStart(key, list, index, e) {
      wsDrag.value = { key, list, index };
      wsOver.value = { key, index };
      if (e?.dataTransfer) {
        e.dataTransfer.effectAllowed = 'move';
        try { e.dataTransfer.setData('text/plain', key + ':' + index); } catch (_) {}
      }
    }
    function wsDragOver(key, index, e) {
      const st = wsDrag.value;
      if (!st || st.key !== key || st.index === index) return;
      if (e?.dataTransfer) e.dataTransfer.dropEffect = 'move';
      e.preventDefault();
      wsOver.value = { key, index };
    }
    function wsDrop(key, index) {
      const st = wsDrag.value;
      wsDrag.value = null;
      wsOver.value = null;
      if (!st || st.key !== key || st.index === index || !st.list) return;
      const [item] = st.list.splice(st.index, 1);
      st.list.splice(index, 0, item);
    }
    function wsDragEnd() {
      wsDrag.value = null;
      wsOver.value = null;
    }
    function isDragging(key, index) {
      return !!wsDrag.value && wsDrag.value.key === key && wsDrag.value.index === index;
    }
    function isDragOver(key, index) {
      return !!wsOver.value && wsOver.value.key === key && wsOver.value.index === index &&
        !(wsDrag.value && wsDrag.value.key === key && wsDrag.value.index === index);
    }
    function clearWS() {
      draft.ws.groups = [];
      draft.ws.unsolicited = [];
    }
    function wsFramePlaceholder(kind) {
      return kind === 'binary' ? t('base64 内容，例如 AQIDBA==') : t('要发送的文本内容');
    }
    function keyInfo(source) {
      return KEY_SOURCES.find(k => k.value === source) || KEY_SOURCES[0];
    }
    function onKeySourceChange(kp) {
      const info = keyInfo(kp.source);
      if (info.noName) kp.name = '';
    }
    function clearLocalBody() {
      draft.mock.body.mode = 'none';
      draft.mock.body.template = '';
      draft.mock.body.fields = [];
      draft.mock.body.captures = [];
    }
    function clearUpBody() {
      draft.upstream.body.mode = 'none';
      draft.upstream.body.template = '';
      draft.upstream.body.fields = [];
    }
    function formatBody(which) {
      const body = which === 'mock' ? draft.mock.body : draft.upstream.body;
      if (!body.template.trim()) return;
      if (body.template.includes('${')) {
        actions.notify(t('含变量的 JSON 模板无法自动格式化，请保持合法 JSON 结构'), 'info', 3600);
        return;
      }
      const pretty = prettyJSON(body.template);
      if (pretty === body.template) {
        actions.notify(t('当前内容不是有效的 JSON'), 'error');
        return;
      }
      body.template = pretty;
      actions.notify(t('已格式化 JSON'), 'success', 1500);
    }
    function copyJSON() {
      actions.copyToClipboard(JSON.stringify(buildPayload(), null, 2), t('规则 JSON'));
    }
    function copyText(text, label) {
      actions.copyToClipboard(text, label);
    }
    function sourceClass(s) {
      const str = String(s || '');
      if (str.startsWith('query:')) return 'chip-blue';
      if (str.startsWith('header:')) return 'chip-purple';
      if (str.startsWith('body')) return 'chip-amber';
      return 'chip-slate';
    }
    function statusClassOf(status) {
      return status === 'ok' ? 'map-ok' : status === 'warning' ? 'map-warn' : 'map-err';
    }
    function statusIcon(status) {
      return status === 'ok' ? 'checkCircle' : status === 'warning' ? 'alert' : 'xCircle';
    }
    function statusTextOf(v) {
      if (v.status === 'ok') return t('已映射');
      if (v.status === 'warning') return t('仅匹配');
      return v.message ? t('需处理') : t('需处理');
    }
    function setExample(v) {
      draft.examples[v.name] = v.example || v.name;
    }
    function previewURL(obj) {
      return obj ? `${obj.method || ''} ${obj.url || ''}` : '';
    }

    function fieldHit(text) {
      const name = activeVar.value;
      if (!name) return false;
      const s = String(text ?? '');
      return s.includes('${' + name + '}') || s.includes('${*' + name + '}');
    }
    function toggleVar(name) {
      activeVar.value = activeVar.value === name ? '' : name;
    }
    function collectVarNames() {
      const out = new Set();
      const scan = (text) => {
        const re = /\$\{\*?([A-Za-z_][A-Za-z0-9_]*)\}/g;
        const s = String(text || '');
        let m;
        while ((m = re.exec(s))) out.add(m[1]);
      };
      scan(draft.mock.path);
      scan(draft.upstream.path);
      scan(draft.upstream.base_url);
      scan(draft.mock.body.template);
      scan(draft.upstream.body.template);
      for (const list of [
        draft.mock.query, draft.mock.headers, draft.mock.body.fields,
        draft.upstream.query, draft.upstream.headers, draft.upstream.body.fields,
      ]) {
        for (const f of list || []) {
          scan(f.name);
          scan(f.value);
        }
      }
      for (const c of draft.mock.body.captures || []) {
        if (c.name) out.add(c.name);
      }
      for (const v of variables.value) out.add(v.name);
      return [...out].sort((a, b) => a.localeCompare(b));
    }
    function varTag(name) {
      const v = variables.value.find(x => x.name === name);
      if (!v) return t('新变量');
      if (!v.sources?.length) return t('未捕获');
      return v.sources.map(sourceLabel).join(' / ');
    }
    function closeVarAC() {
      acOpen.value = false;
      acItems.value = [];
      acPrefix.value = '';
    }
    function onVarInput(e) {
      if (ignoreNextInput) {
        ignoreNextInput = false;
        closeVarAC();
        return;
      }
      const el = e.target;
      if (!el || (el.tagName !== 'INPUT' && el.tagName !== 'TEXTAREA')) return;
      if (el.type === 'number' || el.type === 'checkbox') return;
      const value = String(el.value || '');
      const pos = el.selectionStart ?? value.length;
      const m = /(?:^|[^\\$])\$\{([A-Za-z0-9_]*)$/.exec(value.slice(0, pos));
      if (!m) {
        closeVarAC();
        return;
      }
      const prefix = m[1] || '';
      acAnchor = el;
      acPrefix.value = prefix;
      const existing = collectVarNames();
      const items = existing
        .filter(n => !prefix || n.toLowerCase().startsWith(prefix.toLowerCase()))
        .map(n => ({ name: n, isNew: false, tag: varTag(n) }));
      if (prefix && /^[A-Za-z_][A-Za-z0-9_]*$/.test(prefix) && !existing.includes(prefix)) {
        items.unshift({ name: prefix, isNew: true, tag: t('新建变量') });
      }
      acItems.value = items.slice(0, 12);
      acIndex.value = 0;
      acOpen.value = acItems.value.length > 0 || prefix === '';
      if (!acOpen.value) return;
      const rect = el.getBoundingClientRect();
      const width = 300;
      const left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8));
      let top = rect.bottom + 4;
      if (top + 240 > window.innerHeight) top = Math.max(8, rect.top - 244);
      acStyle.value = { left: left + 'px', top: top + 'px', width: width + 'px' };
    }
    function onVarKeydown(e) {
      if (!acOpen.value) return;
      const n = acItems.value.length;
      if (!n) return;
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        acIndex.value = (acIndex.value + 1) % n;
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        acIndex.value = (acIndex.value - 1 + n) % n;
      } else if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault();
        pickVar(acItems.value[acIndex.value]);
      } else if (e.key === 'Escape') {
        e.preventDefault();
        closeVarAC();
      }
    }
    function pickVar(item) {
      const name = typeof item === 'string' ? item : item?.name;
      const el = acAnchor;
      if (!name || !el) {
        closeVarAC();
        return;
      }
      const value = String(el.value || '');
      const pos = el.selectionStart ?? value.length;
      const start = Math.max(0, value.slice(0, pos).lastIndexOf('${'));
      const end = el.selectionEnd ?? pos;
      const token = '${' + name + '}';
      const next = value.slice(0, start) + token + value.slice(end);
      const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
      ignoreNextInput = true;
      if (setter) setter.call(el, next);
      else el.value = next;
      el.dispatchEvent(new Event('input', { bubbles: true }));
      closeVarAC();
      requestAnimationFrame(() => {
        el.focus();
        const caret = start + token.length;
        try { el.setSelectionRange(caret, caret); } catch { /* ignore */ }
      });
    }
    function onVarFocusOut(e) {
      if (e.relatedTarget?.closest?.('.var-autocomplete')) return;
      closeVarAC();
    }

    onMounted(loadDraft);

    return {
      state, actions, draft, ready, loadError, saving, validating, validateError, report,
      mockTab, upTab, previewTab, showCaptures, statusText, isNew, newTipOpen,
      nameInput, nameError, focusName,
      importOpen, importKind, importText, importURL, importPick, importError, importMeta, curlCandidates,
      openImport, closeImport, applyImport,
      selectedGroup, groupSlug, effectiveLocalPath, modeInfo, isIntercept, isPassthrough, isMock, cacheHint,
      mockPreviewText, mockPreviewErr, mockPreviewLoading, previewMock, addMockScenario, removeMockScenario, bindMockDataset, removeMockDataset,
      MODES, MODE_ICONS, setMode,
      fbPickerOpen, fbEntries, fbLoading, fbQuery, fbError,
      loadFallbackEntries, searchFallback, openFallbackPicker, pickFallback, addFallbackHeader, clearFallback,
      methodDiff, methodDiffText, methodHint, mockMethodOptions, upMethodOptions,
      localBodyDisabled, upBodyDisabled, pathVars, upstreamBasePreview,
      mockBodyPlaceholder, upBodyPlaceholder,
      activeVar, acOpen, acItems, acIndex, acStyle, acPrefix,
      fieldHit, toggleVar, onVarInput, onVarKeydown, onVarFocusOut, pickVar,
      variables, errors, warnings, valid, errorCount, warningCount, mappedCount,
      sample, upstreamPreview, sampleHeaders, upHeaders, page, legacyWarning,
      validate, applyStatusText, save, removeRule, tryRule, back,
      addField, addCapture, addKeyPart, keyInfo, onKeySourceChange,
      wsGroups, wsUnsolicited, wsConfigured, wsDeclared, wsMethodOk, enableWS, disableWS,
      addWSGroup, addWSFrame, moveItem, clearWS, wsFramePlaceholder,
      wsDrag, wsOver, wsDragStart, wsDragOver, wsDrop, wsDragEnd, isDragging, isDragOver,
      clearLocalBody, clearUpBody, formatBody, copyJSON, copyText,
      sourceLabel, sourceClass, statusClassOf, statusIcon, statusTextOf, setExample, previewURL,
      KEY_SOURCES, fmtBytes, fmtRelative, truncate,
    };
  },
  template: `
  <div class="view editor-view">
    <div v-if="!ready" class="card editor-loading">
      <span class="spinner"></span><span>{{ $t('正在载入规则…') }}</span>
    </div>

    <template v-else>
      <div v-if="loadError" class="card editor-error">
        <empty-state icon="alert" :title="$t('无法打开规则')" :description="loadError">
          <button class="btn" @click="back">{{ $t('返回规则列表') }}</button>
        </empty-state>
      </div>

      <template v-else>
        <header class="editor-head card">
          <div class="editor-head-left">
            <button class="btn btn-ghost btn-icon" :title="$t('返回规则列表')" @click="back"><icon name="chevronLeft" :size="18"/></button>
            <div class="editor-title-wrap">
              <span class="eyebrow">{{ isNew ? $t('新建规则') : $t('编辑规则') }}</span>
              <input ref="nameInput" v-model="draft.name" class="editor-title-input" :class="{ 'input-invalid': nameError }"
                :placeholder="$t('规则名称（必填）')" spellcheck="false" @input="nameError = false">
              <p v-if="nameError" class="field-hint warn name-error">{{ $t('请先填写规则名称，保存时会自动定位到这里。') }}</p>
              <div class="editor-submeta">
                <button class="switch switch-sm" :class="{ on: draft.enabled }" @click="draft.enabled = !draft.enabled" :title="draft.enabled ? $t('停用规则') : $t('启用规则')">
                  <span></span>
                </button>
                <span>{{ draft.enabled ? $t('已启用') : $t('已停用') }}</span>
                <span v-if="wsDeclared" class="badge badge-info ws-head-badge"><icon name="zap" :size="11"/>WebSocket</span>
                <span class="submeta-sep">·</span>
                <span v-if="draft.id" class="mono">{{ draft.id.slice(0, 10) }}</span>
                <span v-else>{{ $t('尚未保存') }}</span>
                <span v-if="draft.id" class="submeta-sep">·</span>
                <span v-if="draft.id">{{ $t('更新于 {time}', { time: fmtRelative(draft.updated_at) }) }}</span>
              </div>
            </div>
          </div>
          <div class="editor-head-actions">
            <span class="validation-chip" :class="validating ? 'is-checking' : valid ? 'is-valid' : 'is-invalid'">
              <icon :name="validating ? 'refresh' : valid ? 'checkCircle' : 'xCircle'" :size="15" :class="{ spin: validating }"/>
              {{ validating ? $t('校验中') : valid ? $t('校验通过') : $t('{n} 个错误', { n: errorCount }) }}
            </span>
            <button class="btn btn-sm" @click="actions.navigate('/help')" :title="$t('打开帮助')"><icon name="help" :size="15"/></button>
            <button class="btn btn-sm" @click="copyJSON" :title="$t('复制规则 JSON')"><icon name="code" :size="15"/></button>
            <button class="btn btn-sm" @click="tryRule"><icon name="play" :size="15"/>{{ $t('生成试用请求') }}</button>
          </div>
        </header>

        <div v-if="isNew && newTipOpen" class="notice notice-info editor-tip">
          <icon name="wand" :size="17"/>
          <div>
            <strong>{{ $t('三步创建一条规则') }}</strong>
            <span>{{ $t('1. 选分组并写匹配路径（如') }} <code class="mono">/api/user/\${id}</code>{{ $t('）；2. 填上游 Base URL 与路径（可粘贴 URL 或 cURL）；3. 确认变量映射全部「已映射」后保存。不知道上游怎么填？帮助页有全部内置接口的调用示例。') }}</span>
          </div>
          <button class="btn btn-sm" @click="actions.navigate('/help')"><icon name="book" :size="14"/>{{ $t('查看帮助') }}</button>
          <button class="btn btn-ghost btn-icon btn-sm" :title="$t('关闭提示')" @click="newTipOpen = false"><icon name="close" :size="14"/></button>
        </div>

        <section class="card setup-card">
          <div class="setup-grid">
            <div class="setup-block">
              <span class="eyebrow">{{ $t('分组 / 入口') }}</span>
              <h3>{{ $t('规则入口') }}</h3>
              <div class="group-select-row">
                <select v-model="draft.group_id" class="select">
                  <option value="" disabled>{{ $t('请选择分组') }}</option>
                  <option v-for="g in state.groups" :key="g.id" :value="g.id">{{ $name(g.name) }}{{ $t('（/{slug}）', { slug: g.slug }) }}</option>
                </select>
                <button class="btn btn-sm" @click="actions.navigate('/rules')"><icon name="layers" :size="14"/>{{ $t('管理分组') }}</button>
              </div>
              <div class="effective-path" :class="{ unset: !groupSlug }">
                <span class="muted tiny">{{ $t('最终入口') }}</span>
                <code class="mono">{{ effectiveLocalPath }}</code>
                <copy-button :text="effectiveLocalPath" :label="$t('入口路径')" icon-only/>
              </div>
              <p v-if="!draft.group_id" class="field-hint warn">
                {{ $t('必须先选择分组。还没有分组？') }}<button class="link-btn" @click="actions.navigate('/rules')">{{ $t('去创建') }}</button>
              </p>
              <p v-else class="field-hint">{{ $t('路径保持相对写法（如') }} <code class="mono">/api/user</code>{{ $t('），系统会自动加上分组前缀。') }}</p>
            </div>
            <div class="setup-block">
              <span class="eyebrow">{{ $t('运行模式') }}</span>
              <h3>{{ $t('回源与缓存策略') }}</h3>
              <div class="mode-cards">
                <button v-for="m in MODES" :key="m.key" type="button" class="mode-card" :class="['mode-' + m.key, { active: draft.mode === m.key }]" @click="setMode(m.key)">
                  <span class="mode-card-icon"><icon :name="MODE_ICONS[m.key]" :size="16"/></span>
                  <span class="mode-card-copy">
                    <strong>{{ $t(m.label) }}</strong>
                    <small>{{ $t(m.short) }}</small>
                  </span>
                  <span v-if="draft.mode === m.key" class="mode-check"><icon name="check" :size="14"/></span>
                </button>
              </div>
              <p class="mode-desc">{{ modeInfo.desc }}</p>
              <p v-if="isIntercept && !draft.fallback.enabled" class="field-hint warn">{{ $t('拦截模式未配置失败默认响应时，未命中缓存会返回 502。') }}</p>
              <p v-if="isPassthrough" class="field-hint">{{ $t('最后一次上游响应会覆盖缓存条目，并保留命中次数。') }}</p>
            </div>
            <div class="setup-block protocol-block">
              <div class="protocol-copy">
                <span class="eyebrow">{{ $t('规则协议') }}</span>
                <h3>{{ $t('这条规则是 HTTP 还是 WebSocket') }}</h3>
                <p class="muted small">{{ $t('选择 WebSocket 后会自动使用透传并录制真实对话，握手方法固定为 GET；HTTP 请求仍按上方模式处理。') }}</p>
              </div>
              <div class="protocol-switch" role="group" :aria-label="$t('规则协议')">
                <button type="button" class="protocol-option" :class="{ active: !wsDeclared }" @click="disableWS">HTTP</button>
                <button type="button" class="protocol-option" :class="{ active: wsDeclared }" @click="enableWS">
                  <icon name="zap" :size="14"/>WebSocket
                </button>
              </div>
            </div>
          </div>
        </section>

        <div v-if="legacyWarning" class="alert alert-warning">
          <icon name="alert" :size="17"/><span>{{ legacyWarning }}</span>
        </div>
        <div v-if="validateError" class="alert alert-error">
          <icon name="alert" :size="17"/><span>{{ validateError }}</span>
        </div>

        <section class="card method-map-card">
          <div class="method-map-copy">
            <span class="eyebrow">{{ $t('方法映射') }}</span>
            <h3>{{ $t('先决定请求方法') }}</h3>
            <p>{{ $t('本服务与上游可以使用不同方法。GET/HEAD 没有 Body，切换方法后表单会自动适配。') }}</p>
          </div>
          <div class="method-map-controls">
            <div class="method-pick">
              <label>{{ $t('本服务') }}</label>
              <select v-model="draft.mock.method" class="select method-select">
                <option v-for="m in mockMethodOptions" :key="m" :value="m">{{ m === '*' ? $t('任意方法 *') : m }}</option>
              </select>
            </div>
            <span class="map-arrow"><icon name="arrowRight" :size="18"/></span>
            <div class="method-pick">
              <label>{{ $t('上游') }}</label>
              <select v-model="draft.upstream.method" class="select method-select">
                <option v-for="m in upMethodOptions" :key="m" :value="m">{{ m === '*' ? $t('沿用请求方法 *') : m }}</option>
              </select>
            </div>
            <span v-if="methodDiff" class="map-note">{{ methodDiffText }}</span>
          </div>
          <p v-if="methodHint" class="method-hint"><icon name="alert" :size="15"/><span>{{ methodHint }}</span></p>
        </section>

        <div class="editor-grid" @input="onVarInput" @keydown="onVarKeydown" @focusout="onVarFocusOut">
          <section class="card request-builder local-builder">
            <header class="builder-head">
              <div class="builder-title">
                <span class="builder-icon local"><icon name="globe" :size="18"/></span>
                <div><h3>{{ $t('本服务请求') }}</h3><p>{{ $t('用户如何调用') }}</p></div>
              </div>
              <method-badge :method="draft.mock.method" block/>
            </header>
            <div class="builder-body">
              <div class="field-block">
                <label class="field-label">{{ $t('匹配路径') }} <span class="req">{{ $t('必填') }}</span></label>
                <input v-model="draft.mock.path" class="input mono" :class="{ 'var-hit': fieldHit(draft.mock.path) }" placeholder="/api/\${id}" spellcheck="false">
                <div v-if="pathVars.length" class="var-hints">
                  <span class="var-hints-label">{{ $t('路径变量') }}</span>
                  <span v-for="v in pathVars" :key="v" class="chip chip-slate mono">{{ '$' + '{' + v + '}' }}</span>
                </div>
                <p class="field-hint">{{ $t('使用') }} <code>{{ $t('\${变量名}') }}</code> {{ $t('捕获路径；') }}<code>\${*rest}</code> {{ $t('匹配剩余路径。变量名限 ASCII。') }}</p>
              </div>

              <div class="builder-tabs">
                <button :class="{ active: mockTab === 'params' }" @click="mockTab = 'params'">Query <span>{{ draft.mock.query.length }}</span></button>
                <button :class="{ active: mockTab === 'headers' }" @click="mockTab = 'headers'">Headers <span>{{ draft.mock.headers.length }}</span></button>
                <button v-if="!localBodyDisabled" :class="{ active: mockTab === 'body' }" @click="mockTab = 'body'">Body <span v-if="draft.mock.body.mode !== 'none'" class="tab-dot"></span></button>
              </div>
              <div v-if="localBodyDisabled && draft.mock.body.mode !== 'none'" class="pane-note">
                <icon name="info" :size="16"/>
                <span>{{ $t('{method} 没有请求体，当前 Body 配置不会生效。', { method: draft.mock.method }) }}</span>
                <button class="btn btn-sm" @click="clearLocalBody">{{ $t('清空无效 Body') }}</button>
              </div>

              <div v-if="mockTab === 'params'" class="builder-pane">
                <div v-if="!draft.mock.query.length" class="pane-empty">
                  <span>{{ $t('没有声明 Query。未声明的参数默认被允许。') }}</span>
                  <button class="btn btn-sm" @click="addField(draft.mock.query, false)"><icon name="plus" :size="14"/>{{ $t('添加') }}</button>
                </div>
                <div v-else class="field-editor">
                  <div class="field-editor-head"><span>{{ $t('可选') }}</span><span>{{ $t('名称') }}</span><span>{{ $t('匹配值') }}</span><span>{{ $t('方式') }}</span><span></span></div>
                  <div v-for="(f, i) in draft.mock.query" :key="i" class="field-editor-row">
                    <label class="check"><input type="checkbox" v-model="f.optional" :title="$t('缺失时仍允许匹配')"></label>
                    <input v-model="f.name" class="input" placeholder="name" spellcheck="false">
                    <input v-model="f.value" class="input mono" :class="{ 'var-hit': fieldHit(f.value) }" :disabled="f.match === 'exists'" :placeholder="f.match === 'exists' ? $t('只检查是否存在') : $t('固定值或 \${变量名}')" spellcheck="false">
                    <select v-model="f.match" class="select select-sm">
                      <option value="exact">{{ $t('精确') }}</option><option value="exists">{{ $t('仅存在') }}</option>
                    </select>
                    <button class="btn btn-ghost btn-icon btn-sm" @click="draft.mock.query.splice(i, 1)"><icon name="close" :size="14"/></button>
                  </div>
                  <button class="add-row" @click="addField(draft.mock.query, false)"><icon name="plus" :size="14"/>{{ $t('添加 Query') }}</button>
                </div>
                <label class="check-line"><input type="checkbox" v-model="draft.mock.strict_query"><span>{{ $t('拒绝未声明的 Query 参数') }}</span></label>
              </div>

              <div v-else-if="mockTab === 'headers'" class="builder-pane">
                <div v-if="!draft.mock.headers.length" class="pane-empty">
                  <span>{{ $t('没有声明 Header。未声明的 Header 默认被允许。') }}</span>
                  <button class="btn btn-sm" @click="addField(draft.mock.headers, false)"><icon name="plus" :size="14"/>{{ $t('添加') }}</button>
                </div>
                <div v-else class="field-editor">
                  <div class="field-editor-head"><span>{{ $t('可选') }}</span><span>Header</span><span>{{ $t('匹配值') }}</span><span>{{ $t('方式') }}</span><span></span></div>
                  <div v-for="(f, i) in draft.mock.headers" :key="i" class="field-editor-row">
                    <label class="check"><input type="checkbox" v-model="f.optional" :title="$t('缺失时仍允许匹配')"></label>
                    <input v-model="f.name" class="input mono" placeholder="X-Token" spellcheck="false">
                    <input v-model="f.value" class="input mono" :class="{ 'var-hit': fieldHit(f.value) }" :disabled="f.match === 'exists'" :placeholder="f.match === 'exists' ? $t('只检查是否存在') : $t('固定值或 \${变量名}')" spellcheck="false">
                    <select v-model="f.match" class="select select-sm">
                      <option value="exact">{{ $t('精确') }}</option><option value="exists">{{ $t('仅存在') }}</option>
                    </select>
                    <button class="btn btn-ghost btn-icon btn-sm" @click="draft.mock.headers.splice(i, 1)"><icon name="close" :size="14"/></button>
                  </div>
                  <button class="add-row" @click="addField(draft.mock.headers, false)"><icon name="plus" :size="14"/>{{ $t('添加 Header') }}</button>
                </div>
              </div>

              <div v-else class="builder-pane">
                <div v-if="localBodyDisabled" class="pane-note">
                  <icon name="info" :size="16"/>
                  <span>{{ $t('{method} 没有请求体。切换方法后可编辑 Body。', { method: draft.mock.method }) }}</span>
                  <button v-if="draft.mock.body.mode !== 'none'" class="btn btn-sm" @click="clearLocalBody">{{ $t('清空无效 Body') }}</button>
                </div>
                <template v-else>
                  <div class="body-mode-row">
                    <span class="field-label">{{ $t('Body 类型') }}</span>
                    <div class="segmented">
                      <button :class="{ active: draft.mock.body.mode === 'none' }" @click="draft.mock.body.mode = 'none'">{{ $t('无') }}</button>
                      <button :class="{ active: draft.mock.body.mode === 'json' }" @click="draft.mock.body.mode = 'json'">JSON</button>
                      <button :class="{ active: draft.mock.body.mode === 'text' }" @click="draft.mock.body.mode = 'text'">{{ $t('文本') }}</button>
                      <button :class="{ active: draft.mock.body.mode === 'form' }" @click="draft.mock.body.mode = 'form'">{{ $t('表单') }}</button>
                    </div>
                  </div>
                  <div v-if="draft.mock.body.mode === 'none'" class="pane-empty">{{ $t('不匹配请求体。') }}</div>
                  <template v-else-if="draft.mock.body.mode === 'json' || draft.mock.body.mode === 'text'">
                    <textarea v-model="draft.mock.body.template" class="code-input editor-code" :class="{ 'var-hit': fieldHit(draft.mock.body.template) }" spellcheck="false"
                      :placeholder="mockBodyPlaceholder"></textarea>
                    <div class="code-actions">
                      <button v-if="draft.mock.body.mode === 'json'" class="btn btn-sm btn-ghost" @click="formatBody('mock')"><icon name="braces" :size="14"/>{{ $t('格式化') }}</button>
                      <label v-if="draft.mock.body.mode === 'json'" class="check-line compact"><input type="checkbox" v-model="draft.mock.body.strict"><span>{{ $t('拒绝额外 JSON 字段') }}</span></label>
                    </div>
                  </template>
                  <div v-else class="field-editor">
                    <div class="field-editor-head"><span>{{ $t('可选') }}</span><span>{{ $t('字段') }}</span><span>{{ $t('匹配值') }}</span><span>{{ $t('方式') }}</span><span></span></div>
                    <div v-for="(f, i) in draft.mock.body.fields" :key="i" class="field-editor-row">
                      <label class="check"><input type="checkbox" v-model="f.optional"></label>
                      <input v-model="f.name" class="input" placeholder="name">
                      <input v-model="f.value" class="input mono" :class="{ 'var-hit': fieldHit(f.value) }" :disabled="f.match === 'exists'" :placeholder="$t('固定值或 \${变量名}')">
                      <select v-model="f.match" class="select select-sm"><option value="exact">{{ $t('精确') }}</option><option value="exists">{{ $t('仅存在') }}</option></select>
                      <button class="btn btn-ghost btn-icon btn-sm" @click="draft.mock.body.fields.splice(i, 1)"><icon name="close" :size="14"/></button>
                    </div>
                    <button class="add-row" @click="addField(draft.mock.body.fields, false)"><icon name="plus" :size="14"/>{{ $t('添加表单字段') }}</button>
                  </div>
                  <button class="capture-toggle" @click="showCaptures = !showCaptures">
                    <icon :name="showCaptures ? 'chevronDown' : 'chevronRight'" :size="14"/>{{ $t('高级：从 JSON 点路径捕获变量') }}
                  </button>
                  <div v-if="showCaptures" class="capture-box">
                    <div v-if="!draft.mock.body.captures.length" class="pane-empty small">{{ $t('没有额外捕获。JSON 模板中的变量已经足够。') }}</div>
                    <div v-for="(cap, i) in draft.mock.body.captures" :key="i" class="capture-row">
                      <input v-model="cap.name" class="input mono" :class="{ 'var-hit': activeVar && activeVar === cap.name }" :placeholder="$t('变量名')">
                      <input v-model="cap.path" class="input mono" :placeholder="$t('点路径，如 user.id')">
                      <label class="check-line compact"><input type="checkbox" v-model="cap.optional"><span>{{ $t('可选') }}</span></label>
                      <button class="btn btn-ghost btn-icon btn-sm" @click="draft.mock.body.captures.splice(i, 1)"><icon name="close" :size="14"/></button>
                    </div>
                    <button class="add-row" @click="addCapture"><icon name="plus" :size="14"/>{{ $t('添加捕获') }}</button>
                  </div>
                </template>
              </div>
            </div>
          </section>

          <section v-if="isMock" class="card request-builder upstream-builder">
            <header class="builder-head">
              <div class="builder-title">
                <span class="builder-icon upstream"><icon name="zap" :size="18"/></span>
                <div><h3>{{ $t('模拟响应') }}</h3><p>{{ $t('无需上游 · 支持 Mock.js 模板与多场景切换') }}</p></div>
              </div>
              <button type="button" class="btn btn-sm" @click="previewMock" :disabled="mockPreviewLoading">
                <icon name="play" :size="14"/>{{ mockPreviewLoading ? $t('生成中…') : $t('预览生成结果') }}
              </button>
            </header>
            <div class="builder-body">
              <div class="pane-note">
                <icon name="info" :size="16"/>
                <span>{{ $t('支持') }} <code>list|10</code>{{ $t('、') }}<code>id|+1</code>{{ $t('、') }}<code>role|1</code>{{ $t('、') }}<code>@cname</code>{{ $t('、') }}<code>@email</code>{{ $t('、') }}<code>@uuid</code> {{ $t('及') }} <code>{{ $t('\${变量名}') }}</code> / <code>&#36;{int:page|1}</code>{{ $t('。在下方「缓存策略」中开启缓存即落盘，关闭则每次实时重新生成。') }}</span>
              </div>

              <div class="kv-row" style="display:grid;grid-template-columns:1fr 1fr 1fr;gap:8px">
                <label class="field-block" style="margin:0">
                  <span class="field-label">{{ $t('当前生效场景') }}</span>
                  <select v-model="draft.mock_response.active_scenario" class="input">
                    <option value="">{{ $t('默认响应') }}</option>
                    <option v-for="sc in draft.mock_response.scenarios" :key="sc.id" :value="sc.id">{{ sc.name || sc.id }} ({{ sc.status }})</option>
                  </select>
                </label>
                <label class="field-block" style="margin:0">
                  <span class="field-label">{{ $t('默认状态码') }}</span>
                  <input v-model.number="draft.mock_response.status" type="number" min="100" max="599" class="input mono">
                </label>
                <label class="field-block" style="margin:0">
                  <span class="field-label">{{ $t('模拟延迟 (ms)') }}</span>
                  <input v-model.number="draft.mock_response.delay_ms" type="number" min="0" max="60000" class="input mono">
                </label>
              </div>

              <div class="field-block">
                <label class="field-label">Content-Type</label>
                <input v-model="draft.mock_response.content_type" class="input mono" placeholder="application/json; charset=utf-8" spellcheck="false">
              </div>

              <div class="field-block">
                <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:6px">
                  <span class="field-label" style="margin:0">{{ $t('数据来源') }}</span>
                  <button v-if="!draft.mock_response.dataset" type="button" class="btn btn-sm" @click="bindMockDataset">{{ $t('+ 绑定有状态数据集（CRUD）') }}</button>
                  <button v-else type="button" class="btn btn-ghost btn-sm" @click="removeMockDataset">{{ $t('解绑数据集（改回静态模板）') }}</button>
                </div>
                <div v-if="draft.mock_response.dataset" style="border:1px solid var(--border);border-radius:8px;padding:10px">
                  <div class="pane-note" style="margin-top:0">
                    <icon name="info" :size="16"/>
                    <span>{{ $t('此规则的列表/详情/创建/更新/删除数据直接来自 SQLite 数据集表，不再使用下方响应模板；配置的命名场景（如 401/500）仍会优先覆盖。') }}</span>
                  </div>
                  <div style="display:grid;grid-template-columns:1.2fr 1fr;gap:8px">
                    <label class="field-block" style="margin:0">
                      <span class="field-label">{{ $t('数据集名称（同分组内唯一）') }}</span>
                      <input v-model="draft.mock_response.dataset.name" class="input mono" :placeholder="$t('如 users')" spellcheck="false">
                    </label>
                    <label class="field-block" style="margin:0">
                      <span class="field-label">{{ $t('操作类型') }}</span>
                      <select v-model="draft.mock_response.dataset.op" class="input">
                        <option value="list">{{ $t('list（分页/过滤/搜索/排序）') }}</option>
                        <option value="get">{{ $t('get（按 ID 详情）') }}</option>
                        <option value="create">{{ $t('create（新增）') }}</option>
                        <option value="update">{{ $t('update（整体更新）') }}</option>
                        <option value="patch">{{ $t('patch（局部更新）') }}</option>
                        <option value="patch_all">{{ $t('patch_all（按 Query 批量更新）') }}</option>
                        <option value="delete">{{ $t('delete（删除）') }}</option>
                        <option value="batch_delete">{{ $t('batch_delete（批量删除）') }}</option>
                      </select>
                    </label>
                  </div>
                  <div style="display:grid;grid-template-columns:1fr 1fr 1fr;gap:8px;margin-top:8px">
                    <label class="field-block" style="margin:0">
                      <span class="field-label">{{ $t('主键参数名') }}</span>
                      <input v-model="draft.mock_response.dataset.id_param" class="input mono" placeholder="id">
                    </label>
                    <label class="field-block" style="margin:0">
                      <span class="field-label">{{ $t('响应信封') }}</span>
                      <select v-model="draft.mock_response.dataset.envelope" class="input">
                        <option value="data">{{ $t('data（{data, meta}）') }}</option>
                        <option value="code">{{ $t('code（{code:0, data}）') }}</option>
                        <option value="raw">{{ $t('raw（原始数组/对象）') }}</option>
                      </select>
                    </label>
                    <label class="field-block" style="margin:0">
                      <span class="field-label">{{ $t('默认每页条数') }}</span>
                      <input v-model.number="draft.mock_response.dataset.default_size" type="number" min="1" max="500" class="input mono">
                    </label>
                  </div>
                  <label class="field-block" style="margin-top:8px">
                    <span class="field-label">{{ $t('允许过滤字段白名单（逗号分隔，留空允许所有 Query）') }}</span>
                    <input v-model="draft.mock_response.dataset._filter_text" class="input mono" placeholder="role, status, category">
                  </label>
                  <label class="field-block" style="margin-top:8px">
                    <span class="field-label">{{ $t('预设 Body preset（可选 JSON，无请求体时作为 patch/patch_all 默认更新内容）') }}</span>
                    <textarea v-model="draft.mock_response.dataset._preset_text" class="input mono" rows="2" spellcheck="false" placeholder='{"read": true}'></textarea>
                  </label>
                </div>
              </div>

              <div v-if="!draft.mock_response.dataset" class="field-block">
                <label class="field-label">{{ $t('默认响应模板（JSON 或纯文本）') }}</label>
                <textarea v-model="draft.mock_response.body" class="input mono" rows="9" spellcheck="false" placeholder='{"code":0,"list|5":[{"id|+1":1,"name":"@cname"}]}'></textarea>
              </div>

              <div v-if="mockPreviewErr" class="pane-note" style="color:var(--red)">{{ mockPreviewErr }}</div>
              <div v-if="mockPreviewText" class="field-block">
                <label class="field-label">{{ $t('实时渲染预览') }}</label>
                <pre class="code-box mono" style="max-height:220px;overflow:auto;margin:0">{{ mockPreviewText }}</pre>
              </div>

              <div class="field-block" style="margin-top:12px">
                <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:6px">
                  <span class="field-label" style="margin:0">{{ $t('命名场景（空数据 / 401 / 500 等）') }}</span>
                  <button type="button" class="btn btn-sm" @click="addMockScenario">{{ $t('+ 添加场景') }}</button>
                </div>
                <div v-for="(sc, idx) in draft.mock_response.scenarios" :key="idx" style="border:1px solid var(--border);border-radius:8px;padding:10px;margin-bottom:8px">
                  <div style="display:grid;grid-template-columns:1fr 1fr 80px 80px auto;gap:6px;margin-bottom:6px;align-items:center">
                    <input v-model="sc.id" class="input mono" :placeholder="$t('场景 ID（如 unauth）')" spellcheck="false">
                    <input v-model="sc.name" class="input" :placeholder="$t('名称（如 未登录）')">
                    <input v-model.number="sc.status" type="number" min="100" max="599" class="input mono" :title="$t('状态码')">
                    <input v-model.number="sc.delay_ms" type="number" min="0" max="60000" class="input mono" :title="$t('延迟 ms')">
                    <button type="button" class="btn btn-ghost btn-sm" @click="removeMockScenario(idx)">{{ $t('删除') }}</button>
                  </div>
                  <textarea v-model="sc.body" class="input mono" rows="3" spellcheck="false" :placeholder="$t('{&quot;code&quot;:401,&quot;message&quot;:&quot;未登录&quot;}')"></textarea>
                </div>
                <div class="field-block" style="margin-top:10px">
                  <label class="field-label">{{ $t('条件场景 conditional_scenarios（可选 JSON 数组；按顺序匹配 Query/Header，未手动指定生效场景时生效）') }}</label>
                  <textarea v-model="draft.mock_response.conditional_text" class="input mono" rows="3" spellcheck="false"
                    placeholder='[{"scenario":"unauth","when":{"source":"header","name":"Authorization","op":"missing"}}]'></textarea>
                  <p class="field-hint">{{ $t('source: query/header；op: missing/present/invalid（invalid 可配 format: int/number/date/regex 与 pattern）。') }}</p>
                </div>
              </div>
            </div>
          </section>

          <section v-else class="card request-builder upstream-builder">
            <header class="builder-head">
              <div class="builder-title">
                <span class="builder-icon upstream"><icon name="arrowRight" :size="18"/></span>
                <div><h3>{{ $t('上游请求') }}</h3><p>{{ $t('服务如何转发') }}</p></div>
              </div>
              <method-badge :method="draft.upstream.method" block/>
            </header>
            <div class="builder-body">
              <div class="builder-tools">
                <span class="builder-tools-label">{{ $t('快速写入') }}</span>
                <button class="btn btn-sm" @click="openImport('url')"><icon name="link" :size="14"/>{{ $t('URL 字符串') }}</button>
                <button class="btn btn-sm" @click="openImport('headers')"><icon name="braces" :size="14"/>{{ $t('Headers JSON') }}</button>
                <button class="btn btn-sm" @click="openImport('curl')"><icon name="terminal" :size="14"/>{{ $t('cURL 导入') }}</button>
              </div>
              <div v-if="isIntercept" class="pane-note">
                <icon name="shield" :size="16"/>
                <span>{{ $t('拦截模式不会回源，下列上游配置会保留但不生效。') }}</span>
              </div>
              <div class="field-block">
                <label class="field-label">Base URL <span class="req">{{ $t('必填') }}</span></label>
                <input v-model="draft.upstream.base_url" class="input mono" :class="{ 'var-hit': fieldHit(draft.upstream.base_url) }" placeholder="http://127.0.0.1:3000" spellcheck="false">
              </div>
              <div class="field-block">
                <label class="field-label">{{ $t('上游路径') }}</label>
                <input v-model="draft.upstream.path" class="input mono" :class="{ 'var-hit': fieldHit(draft.upstream.path) }" placeholder="/v1/resource/\${id}" spellcheck="false">
                <div class="url-preview"><span>{{ $t('最终地址预览') }}</span><code class="mono">{{ upstreamBasePreview }}</code></div>
              </div>

              <div class="builder-tabs">
                <button :class="{ active: upTab === 'params' }" @click="upTab = 'params'">Query <span>{{ draft.upstream.query.length }}</span></button>
                <button :class="{ active: upTab === 'headers' }" @click="upTab = 'headers'">Headers <span>{{ draft.upstream.headers.length }}</span></button>
                <button v-if="!upBodyDisabled" :class="{ active: upTab === 'body' }" @click="upTab = 'body'">Body <span v-if="draft.upstream.body.mode !== 'none'" class="tab-dot"></span></button>
              </div>
              <div v-if="upBodyDisabled && draft.upstream.body.mode !== 'none'" class="pane-note">
                <icon name="info" :size="16"/>
                <span>{{ $t('上游为 {method}，不会发送 Body。', { method: draft.upstream.method }) }}</span>
                <button class="btn btn-sm" @click="clearUpBody">{{ $t('清空 Body') }}</button>
              </div>

              <div v-if="upTab === 'params'" class="builder-pane">
                <div v-if="!draft.upstream.query.length" class="pane-empty">
                  <span>{{ $t('还没有上游 Query。') }}</span>
                  <button class="btn btn-sm" @click="addField(draft.upstream.query, true)"><icon name="plus" :size="14"/>{{ $t('添加') }}</button>
                </div>
                <div v-else class="field-editor up-field-editor">
                  <div class="field-editor-head"><span></span><span>{{ $t('名称') }}</span><span>{{ $t('值（可含变量）') }}</span><span></span><span></span></div>
                  <div v-for="(f, i) in draft.upstream.query" :key="i" class="field-editor-row">
                    <span></span>
                    <input v-model="f.name" class="input" placeholder="name" spellcheck="false">
                    <input v-model="f.value" class="input mono" :class="{ 'var-hit': fieldHit(f.value) }" :placeholder="$t('固定值或 \${变量名}')" spellcheck="false">
                    <span></span>
                    <button class="btn btn-ghost btn-icon btn-sm" @click="draft.upstream.query.splice(i, 1)"><icon name="close" :size="14"/></button>
                  </div>
                  <button class="add-row" @click="addField(draft.upstream.query, true)"><icon name="plus" :size="14"/>{{ $t('添加 Query') }}</button>
                </div>
                <div class="toggle-lines">
                  <label class="switch-line"><input type="checkbox" v-model="draft.upstream.pass_query"><span class="mini-switch"></span><span>{{ $t('透传请求中未声明的 Query') }}</span></label>
                  <label v-if="draft.upstream.pass_query" class="switch-line indented"><input type="checkbox" v-model="draft.upstream.query_override"><span class="mini-switch"></span><span>{{ $t('请求参数覆盖规则参数（旧 merge 行为）') }}</span></label>
                </div>
              </div>

              <div v-else-if="upTab === 'headers'" class="builder-pane">
                <div class="field-block compact">
                  <label class="field-label">{{ $t('转发方式') }}</label>
                  <select v-model="draft.upstream.header_mode" class="select">
                    <option value="all">{{ $t('透传全部请求头（推荐）') }}</option>
                    <option value="defined">{{ $t('仅发送规则中定义的 Header') }}</option>
                  </select>
                  <p class="field-hint">{{ $t('透传时会过滤 Host、Connection 等逐跳 Header。') }}</p>
                </div>
                <div v-if="!draft.upstream.headers.length" class="pane-empty">
                  <span>{{ $t('没有额外上游 Header。') }}</span>
                  <button class="btn btn-sm" @click="addField(draft.upstream.headers, true)"><icon name="plus" :size="14"/>{{ $t('添加') }}</button>
                </div>
                <div v-else class="field-editor up-field-editor">
                  <div class="field-editor-head"><span></span><span>Header</span><span>{{ $t('值（可含变量）') }}</span><span></span><span></span></div>
                  <div v-for="(f, i) in draft.upstream.headers" :key="i" class="field-editor-row">
                    <span></span>
                    <input v-model="f.name" class="input mono" placeholder="Authorization" spellcheck="false">
                    <input v-model="f.value" class="input mono" :class="{ 'var-hit': fieldHit(f.value) }" placeholder="Bearer \${token}" spellcheck="false">
                    <span></span>
                    <button class="btn btn-ghost btn-icon btn-sm" @click="draft.upstream.headers.splice(i, 1)"><icon name="close" :size="14"/></button>
                  </div>
                  <button class="add-row" @click="addField(draft.upstream.headers, true)"><icon name="plus" :size="14"/>{{ $t('添加 Header') }}</button>
                </div>
              </div>

              <div v-else class="builder-pane">
                <div v-if="upBodyDisabled && !['none', 'passthrough'].includes(draft.upstream.body.mode)" class="pane-note">
                  <icon name="info" :size="16"/>
                  <span>{{ $t('上游为 {method}，不会发送构造的 Body。', { method: draft.upstream.method }) }}</span>
                  <button class="btn btn-sm" @click="clearUpBody">{{ $t('清空 Body') }}</button>
                </div>
                <div class="body-mode-row">
                  <span class="field-label">{{ $t('Body 类型') }}</span>
                  <div class="segmented">
                    <button :class="{ active: draft.upstream.body.mode === 'none' }" @click="draft.upstream.body.mode = 'none'">{{ $t('无') }}</button>
                    <button :class="{ active: draft.upstream.body.mode === 'passthrough' }" @click="draft.upstream.body.mode = 'passthrough'">{{ $t('透传') }}</button>
                    <button :class="{ active: draft.upstream.body.mode === 'json' }" @click="draft.upstream.body.mode = 'json'">JSON</button>
                    <button :class="{ active: draft.upstream.body.mode === 'text' }" @click="draft.upstream.body.mode = 'text'">{{ $t('文本') }}</button>
                    <button :class="{ active: draft.upstream.body.mode === 'form' }" @click="draft.upstream.body.mode = 'form'">{{ $t('表单') }}</button>
                  </div>
                </div>
                <div v-if="draft.upstream.body.mode === 'none'" class="pane-empty">{{ $t('不向上游发送 Body。') }}</div>
                <div v-else-if="draft.upstream.body.mode === 'passthrough'" class="pane-empty">{{ $t('原样转发本服务收到的请求体。') }}</div>
                <template v-else-if="draft.upstream.body.mode === 'json' || draft.upstream.body.mode === 'text'">
                  <textarea v-model="draft.upstream.body.template" class="code-input editor-code" :class="{ 'var-hit': fieldHit(draft.upstream.body.template) }" spellcheck="false"
                    :placeholder="upBodyPlaceholder"></textarea>
                  <div class="code-actions">
                    <button v-if="draft.upstream.body.mode === 'json'" class="btn btn-sm btn-ghost" @click="formatBody('upstream')"><icon name="braces" :size="14"/>{{ $t('格式化') }}</button>
                  </div>
                </template>
                <div v-else class="field-editor up-field-editor">
                  <div class="field-editor-head"><span></span><span>{{ $t('字段') }}</span><span>{{ $t('值（可含变量）') }}</span><span></span><span></span></div>
                  <div v-for="(f, i) in draft.upstream.body.fields" :key="i" class="field-editor-row">
                    <span></span>
                    <input v-model="f.name" class="input" placeholder="name">
                    <input v-model="f.value" class="input mono" :class="{ 'var-hit': fieldHit(f.value) }" :placeholder="$t('固定值或 \${变量名}')">
                    <span></span>
                    <button class="btn btn-ghost btn-icon btn-sm" @click="draft.upstream.body.fields.splice(i, 1)"><icon name="close" :size="14"/></button>
                  </div>
                  <button class="add-row" @click="addField(draft.upstream.body.fields, true)"><icon name="plus" :size="14"/>{{ $t('添加表单字段') }}</button>
                </div>
              </div>
            </div>
          </section>
        </div>

        <section class="card mapping-card">
          <header class="card-head">
            <div>
              <h3>{{ $t('变量映射') }}</h3>
              <p>{{ $t('上游使用的每个变量都必须在本服务侧有唯一来源。点击变量行可高亮两侧字段。') }}</p>
            </div>
            <div class="mapping-summary">
              <span class="chip chip-slate">{{ $t('{n} 变量', { n: variables.length }) }}</span>
              <span class="chip chip-green">{{ $t('{n} 已映射', { n: mappedCount }) }}</span>
              <span v-if="errorCount" class="chip chip-red">{{ $t('{n} 错误', { n: errorCount }) }}</span>
              <span v-if="warningCount" class="chip chip-amber">{{ $t('{n} 警告', { n: warningCount }) }}</span>
            </div>
          </header>
          <div v-if="!variables.length" class="card-empty small-empty">
            <div class="all-good"><icon name="braces" :size="18"/><span>{{ $t('还没有变量。在路径、Query、Header 或 Body 中使用') }} <code>{{ $t('\${变量名}') }}</code> {{ $t('即可建立映射。') }}</span></div>
          </div>
          <div v-else class="table-wrap">
            <table class="table mapping-table">
              <thead><tr><th>{{ $t('变量') }}</th><th>{{ $t('本服务来源') }}</th><th>{{ $t('上游使用') }}</th><th>{{ $t('示例值') }}</th><th>{{ $t('状态') }}</th></tr></thead>
              <tbody>
                <tr v-for="v in variables" :key="v.name" :class="[statusClassOf(v.status), { 'var-hit-row': activeVar === v.name }]"
                  :title="$t('点击高亮 {name} 在两侧请求中的位置', { name: v.name })" @click="toggleVar(v.name)">
                  <td><code class="var-name">{{ '$' + '{' + v.name + '}' }}</code></td>
                  <td>
                    <span v-if="!v.sources?.length" class="muted small">{{ $t('未捕获') }}</span>
                    <span v-for="s in (v.sources || [])" :key="s" class="chip" :class="sourceClass(s)">{{ sourceLabel(s) }}</span>
                  </td>
                  <td>
                    <span v-if="!v.uses?.length" class="muted small">{{ $t('未使用') }}</span>
                    <span v-for="u in (v.uses || [])" :key="u" class="chip" :class="sourceClass(u)">{{ sourceLabel(u) }}</span>
                  </td>
                  <td class="example-cell" @click.stop>
                    <input v-model="draft.examples[v.name]" class="input input-sm mono" :placeholder="v.example || v.name">
                    <button v-if="v.example && draft.examples[v.name] !== v.example" class="example-reset" :title="$t('使用默认示例')" @click="setExample(v)"><icon name="refresh" :size="12"/></button>
                  </td>
                  <td>
                    <span class="map-status" :class="statusClassOf(v.status)" :title="v.message">
                      <icon :name="statusIcon(v.status)" :size="14"/>{{ statusTextOf(v) }}
                    </span>
                    <div v-if="v.message" class="map-message">{{ v.message }}</div>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="mapping-foot">
            <label class="check-line"><input type="checkbox" v-model="draft.allow_match_only"><span>{{ $t('允许仅匹配变量：本服务侧使用，但不转发到上游') }}</span></label>
          </div>
        </section>

        <section class="card ws-card">
          <header class="card-head">
            <div>
              <h3>{{ $t('WebSocket 对话组') }}</h3>
              <p>{{ $t('握手复用上面的匹配路径（固定 GET）。客户端发送一条消息，服务端按组播放预设帧；重复发送同一条消息总是从第一帧重新播放，不保留上下文。') }}</p>
            </div>
            <div class="inline-actions">
              <span class="chip chip-slate">{{ $t('{n} 组', { n: wsGroups.length }) }}</span>
              <button class="btn btn-sm" @click="addWSGroup"><icon name="plus" :size="14"/>{{ $t('添加对话组') }}</button>
              <button v-if="wsConfigured" class="btn btn-sm btn-ghost" @click="clearWS"><icon name="trash" :size="14"/>{{ $t('清空') }}</button>
            </div>
          </header>
          <p v-if="wsConfigured && !wsMethodOk" class="field-hint warn">{{ $t('WebSocket 握手固定为 GET，当前本服务方法是 {method}，保存会被校验拦截。', { method: draft.mock.method }) }}</p>
          <p v-if="wsConfigured && isPassthrough" class="field-hint">{{ $t('透传模式会实时转发上游消息，连接结束后用录制结果覆盖这里的对话组。') }}</p>
          <p v-if="wsDeclared && !wsConfigured" class="field-hint" :class="{ warn: !isPassthrough }">
            {{ isPassthrough
              ? $t('已标记为 WebSocket，还没有对话组：连接会透传上游，并在结束后自动录制。')
              : $t('已标记为 WebSocket，但正常/拦截模式需要对话组；请切换为透传，或添加对话组。') }}
          </p>

          <div v-if="!wsConfigured" class="pane-empty">
            {{ $t('还没有对话组。点击右上角“添加对话组”可手工编写；选择透传模式连接一次上游，系统会自动把「客户端消息 → 服务端回复」录制成对话组。') }}
          </div>

          <div v-else class="ws-groups">
            <article v-for="(g, gi) in wsGroups" :key="gi" class="ws-group"
              :class="{ dragging: isDragging('groups', gi), 'drag-over': isDragOver('groups', gi) }"
              @dragover="wsDragOver('groups', gi, $event)" @drop.prevent="wsDrop('groups', gi)" @dragend="wsDragEnd">
              <header class="ws-group-head">
                <span class="drag-handle" draggable="true" :title="$t('拖拽调整对话组顺序')" @dragstart.stop="wsDragStart('groups', wsGroups, gi, $event)"><icon name="grip" :size="14"/></span>
                <span class="ws-group-index">#{{ gi + 1 }}</span>
                <input v-model="g.name" class="input input-sm ws-name" :placeholder="$t('组名，例如 打招呼')">
                <div class="ws-group-ops">
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('上移')" @click="moveItem(wsGroups, gi, -1)"><icon name="chevronUp" :size="14"/></button>
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('下移')" @click="moveItem(wsGroups, gi, 1)"><icon name="chevronDown" :size="14"/></button>
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('删除该组')" @click="wsGroups.splice(gi, 1)"><icon name="close" :size="14"/></button>
                </div>
              </header>
              <div class="ws-match-row">
                <label class="field mini-field">
                  <span>{{ $t('入站类型') }}</span>
                  <select v-model="g.kind" class="select select-sm">
                    <option value="text">{{ $t('文本') }}</option>
                    <option value="binary">{{ $t('二进制') }}</option>
                  </select>
                </label>
                <label class="field mini-field">
                  <span>{{ $t('匹配方式') }}</span>
                  <select v-model="g.match" class="select select-sm">
                    <option value="exact">{{ $t('完全相同') }}</option>
                    <option value="contains">{{ $t('包含') }}</option>
                    <option value="regex">{{ $t('正则') }}</option>
                    <option value="json">{{ $t('JSON 字段') }}</option>
                  </select>
                </label>
                <label v-if="g.match === 'json'" class="field mini-field">
                  <span>{{ $t('点路径') }}</span>
                  <input v-model="g.path" class="input mono" placeholder="data.action" spellcheck="false">
                </label>
                <label class="field mini-field grow">
                  <span>{{ g.match === 'json' ? $t('字段值') : (g.match === 'regex' ? $t('正则表达式') : $t('消息内容')) }}</span>
                  <input v-model="g.value" class="input mono" :placeholder="g.kind === 'binary' ? 'base64' : (g.match === 'regex' ? '^hello.*' : 'a')" spellcheck="false">
                </label>
              </div>

              <div class="ws-frames">
                <div class="ws-frames-head"><span></span><span>{{ $t('帧类型') }}</span><span>{{ $t('延迟 ms') }}</span><span>{{ $t('内容') }}</span><span></span></div>
                <div v-for="(f, fi) in g.frames" :key="fi" class="ws-frame-row"
                  :class="{ dragging: isDragging('frames:' + gi, fi), 'drag-over': isDragOver('frames:' + gi, fi) }"
                  @dragover="wsDragOver('frames:' + gi, fi, $event)" @drop.prevent="wsDrop('frames:' + gi, fi)" @dragend="wsDragEnd">
                  <span class="drag-handle" draggable="true" :title="$t('拖拽调整帧顺序')" @dragstart.stop="wsDragStart('frames:' + gi, g.frames, fi, $event)"><icon name="grip" :size="13"/></span>
                  <select v-model="f.kind" class="select select-sm">
                    <option value="text">{{ $t('文本') }}</option>
                    <option value="binary">{{ $t('二进制') }}</option>
                  </select>
                  <input type="number" min="0" v-model.number="f.delay_ms" class="input input-sm" :title="fi === 0 ? $t('收到消息后等待多久发送') : $t('相对上一帧的间隔')">
                  <textarea v-model="f.data" class="code-input ws-frame-data" rows="1" spellcheck="false" :placeholder="wsFramePlaceholder(f.kind)"></textarea>
                  <div class="ws-frame-ops">
                    <button class="btn btn-ghost btn-icon btn-sm" :title="$t('上移')" @click="moveItem(g.frames, fi, -1)"><icon name="chevronUp" :size="13"/></button>
                    <button class="btn btn-ghost btn-icon btn-sm" :title="$t('下移')" @click="moveItem(g.frames, fi, 1)"><icon name="chevronDown" :size="13"/></button>
                    <button class="btn btn-ghost btn-icon btn-sm" :title="$t('删除帧')" @click="g.frames.splice(fi, 1)"><icon name="close" :size="13"/></button>
                  </div>
                </div>
                <button class="add-row" @click="addWSFrame(g.frames)"><icon name="plus" :size="14"/>{{ $t('添加帧') }}</button>
              </div>

              <div class="ws-group-foot">
                <label class="check-line compact"><input type="checkbox" v-model="g.close"><span>{{ $t('播完关闭连接') }}</span></label>
                <label v-if="g.close" class="field mini-field inline">
                  <span>{{ $t('关闭码') }}</span>
                  <input type="number" v-model.number="g.close_code" class="input input-sm" placeholder="1000">
                </label>
              </div>
            </article>
          </div>

          <div class="ws-unsolicited">
            <div class="advanced-section-head">
              <div><h4>{{ $t('开场主动推送') }}</h4><p>{{ $t('连接建立后立即发送，无需客户端先发消息。') }}</p></div>
              <button class="btn btn-sm" @click="addWSFrame(wsUnsolicited)"><icon name="plus" :size="14"/>{{ $t('添加帧') }}</button>
            </div>
            <div v-if="!wsUnsolicited.length" class="key-empty">{{ $t('没有开场消息。') }}</div>
            <div v-else class="ws-frames">
              <div class="ws-frames-head"><span></span><span>{{ $t('帧类型') }}</span><span>{{ $t('延迟 ms') }}</span><span>{{ $t('内容') }}</span><span></span></div>
              <div v-for="(f, fi) in wsUnsolicited" :key="fi" class="ws-frame-row"
                :class="{ dragging: isDragging('unsolicited', fi), 'drag-over': isDragOver('unsolicited', fi) }"
                @dragover="wsDragOver('unsolicited', fi, $event)" @drop.prevent="wsDrop('unsolicited', fi)" @dragend="wsDragEnd">
                <span class="drag-handle" draggable="true" :title="$t('拖拽调整帧顺序')" @dragstart.stop="wsDragStart('unsolicited', wsUnsolicited, fi, $event)"><icon name="grip" :size="13"/></span>
                <select v-model="f.kind" class="select select-sm">
                  <option value="text">{{ $t('文本') }}</option>
                  <option value="binary">{{ $t('二进制') }}</option>
                </select>
                <input type="number" min="0" v-model.number="f.delay_ms" class="input input-sm">
                <textarea v-model="f.data" class="code-input ws-frame-data" rows="1" spellcheck="false" :placeholder="wsFramePlaceholder(f.kind)"></textarea>
                <div class="ws-frame-ops">
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('上移')" @click="moveItem(wsUnsolicited, fi, -1)"><icon name="chevronUp" :size="13"/></button>
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('下移')" @click="moveItem(wsUnsolicited, fi, 1)"><icon name="chevronDown" :size="13"/></button>
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('删除帧')" @click="wsUnsolicited.splice(fi, 1)"><icon name="close" :size="13"/></button>
                </div>
              </div>
            </div>
          </div>
        </section>

        <section class="card fallback-card">
          <header class="card-head">
            <div>
              <h3>{{ $t('失败默认响应') }}</h3>
              <p>{{ $t('三种模式下回源失败、上游返回 5xx、拦截未命中缓存或缓存本身是 5xx 时返回；状态码、Headers 与 Body 全部来自这里。') }}</p>
            </div>
            <div class="inline-actions">
              <button class="btn btn-sm" @click="openFallbackPicker"><icon name="database" :size="14"/>{{ $t('从缓存选择') }}</button>
              <label class="switch-line compact"><input type="checkbox" v-model="draft.fallback.enabled"><span class="mini-switch"></span><span>{{ $t('启用') }}</span></label>
            </div>
          </header>
          <div v-if="!draft.fallback.enabled" class="pane-empty">
            {{ $t('未启用：失败时直接返回 502；拦截模式未命中缓存也会返回 502。') }}
          </div>
          <div v-else class="fallback-editor">
            <div class="fallback-row">
              <label class="field mini-field">
                <span>{{ $t('状态码') }}</span>
                <input type="number" min="100" max="599" v-model.number="draft.fallback.status" class="input">
              </label>
              <label class="field mini-field grow">
                <span>Content-Type</span>
                <input v-model="draft.fallback.content_type" class="input mono" placeholder="application/json">
              </label>
              <label class="field mini-field grow">
                <span>{{ $t('来源备注') }}</span>
                <input v-model="draft.fallback.source_note" class="input" :placeholder="$t('例如：来自某次缓存响应')">
              </label>
            </div>
            <div class="field-block">
              <label class="field-label">{{ $t('响应 Body') }}</label>
              <textarea v-model="draft.fallback.body" class="code-input fallback-code" spellcheck="false"
                :placeholder="$t('未命中缓存时返回给调用方的 JSON 或文本')"></textarea>
            </div>
            <div class="fallback-headers">
              <div class="advanced-section-head">
                <div><h4>{{ $t('响应 Headers') }}</h4><p>{{ $t('Content-Type 由上方字段生成，逐跳 Header 已自动过滤。') }}</p></div>
                <button class="btn btn-sm" @click="addFallbackHeader"><icon name="plus" :size="14"/>{{ $t('添加') }}</button>
              </div>
              <div v-if="!draft.fallback.headers.length" class="key-empty">{{ $t('没有额外响应头。') }}</div>
              <div v-else class="fallback-header-list">
                <div v-for="(h, i) in draft.fallback.headers" :key="i" class="fallback-header-row">
                  <input v-model="h.name" class="input mono" placeholder="X-Header">
                  <input v-model="h.value" class="input mono" placeholder="value">
                  <button class="btn btn-ghost btn-icon btn-sm" @click="draft.fallback.headers.splice(i, 1)"><icon name="close" :size="14"/></button>
                </div>
              </div>
            </div>
            <div v-if="draft.fallback.source_hash" class="fallback-source">
              <icon name="database" :size="14"/>
              <span>{{ $t('来源缓存') }} <code class="mono">{{ truncate(draft.fallback.source_hash, 24) }}</code></span>
              <button class="btn btn-sm btn-ghost" @click="actions.openCacheEntry(draft.fallback.source_hash)"><icon name="external" :size="13"/>{{ $t('查看') }}</button>
              <button class="btn btn-sm btn-ghost" @click="clearFallback">{{ $t('清空内容') }}</button>
            </div>
          </div>
        </section>

        <div class="editor-lower-grid">
          <section class="card validation-card">
            <header class="card-head">
              <div>
                <h3>{{ $t('校验与预览') }}</h3>
                <p>{{ report?.summary || $t('保存前会再次校验') }}</p>
              </div>
              <span class="validation-chip" :class="validating ? 'is-checking' : valid ? 'is-valid' : 'is-invalid'">
                <icon :name="validating ? 'refresh' : valid ? 'checkCircle' : 'xCircle'" :size="14" :class="{ spin: validating }"/>
                {{ validating ? $t('校验中') : valid ? $t('通过') : $t('未通过') }}
              </span>
            </header>
            <div v-if="errors.length" class="messages">
              <div v-for="msg in errors" :key="msg" class="message error"><icon name="xCircle" :size="15"/><span>{{ msg }}</span></div>
            </div>
            <div v-if="warnings.length" class="messages">
              <div v-for="msg in warnings" :key="msg" class="message warning"><icon name="alert" :size="15"/><span>{{ msg }}</span></div>
            </div>
            <div v-if="!errors.length && !warnings.length" class="messages">
              <div class="message success"><icon name="checkCircle" :size="15"/><span>{{ $t('规则结构、变量来源与上游映射均已通过。') }}</span></div>
            </div>

            <div class="preview-block">
              <div class="preview-tabs">
                <button :class="{ active: previewTab === 'sample' }" @click="previewTab = 'sample'">{{ $t('示例请求') }}</button>
                <button :class="{ active: previewTab === 'upstream' }" @click="previewTab = 'upstream'">{{ $t('预览上游请求') }}</button>
                <div class="toolbar-spacer"></div>
                <button class="btn btn-sm btn-ghost" @click="tryRule"><icon name="play" :size="14"/>{{ $t('生成试用请求') }}</button>
              </div>
              <template v-if="previewTab === 'sample'">
                <div v-if="!sample" class="pane-empty">{{ $t('暂无示例请求。请先修复校验错误。') }}</div>
                <template v-else>
                  <div class="preview-line">
                    <method-badge :method="sample.method"/>
                    <code class="mono">{{ sample.url }}</code>
                    <copy-button :text="sample.url" label="URL" icon-only/>
                  </div>
                  <table v-if="sampleHeaders.length" class="table kv-table preview-table">
                    <tbody><tr v-for="h in sampleHeaders" :key="h[0]"><td class="mono">{{ h[0] }}</td><td class="mono wrap">{{ h[1] }}</td></tr></tbody>
                  </table>
                  <json-block v-if="sample.body" :text="sample.body" :empty-text="$t('（无 Body）')"/>
                </template>
              </template>
              <template v-else>
                <div v-if="!upstreamPreview" class="pane-empty">{{ $t('暂无上游预览。请先修复校验错误。') }}</div>
                <template v-else>
                  <div class="preview-line">
                    <method-badge :method="upstreamPreview.method"/>
                    <code class="mono">{{ upstreamPreview.url }}</code>
                    <copy-button :text="upstreamPreview.url" label="URL" icon-only/>
                  </div>
                  <table v-if="upHeaders.length" class="table kv-table preview-table">
                    <tbody><tr v-for="h in upHeaders" :key="h[0]"><td class="mono">{{ h[0] }}</td><td class="mono wrap">{{ h[1] }}</td></tr></tbody>
                  </table>
                  <json-block v-if="upstreamPreview.body" :text="upstreamPreview.body" :empty-text="$t('（无 Body）')"/>
                </template>
              </template>
            </div>
          </section>

          <section class="card advanced-card">
            <header class="card-head">
              <div><h3>{{ $t('缓存与高级') }}</h3><p>{{ $t('Key、TTL 与状态码过滤') }}</p></div>
            </header>
            <div class="advanced-body">
              <div class="settings-grid">
                <div class="setting">
                  <label class="switch-line"><input type="checkbox" v-model="draft.cache_enabled"><span class="mini-switch"></span><span>{{ $t('启用响应缓存') }}</span></label>
                  <p class="field-hint">{{ cacheHint }}</p>
                </div>
                <div class="setting">
                  <label class="field-label">{{ $t('优先级') }}</label>
                  <input type="number" v-model.number="draft.priority" class="input" placeholder="0">
                  <p class="field-hint">{{ $t('数字越小越先匹配。') }}</p>
                </div>
                <div v-if="draft.cache_enabled" class="setting">
                  <label class="field-label">{{ $t('TTL（秒）') }}</label>
                  <input type="number" min="0" v-model.number="draft.cache_ttl" class="input" :placeholder="$t('0 = 永不过期')">
                  <p class="field-hint">{{ $t('0 表示永不过期。') }}</p>
                </div>
                <div v-if="draft.cache_enabled" class="setting span-2">
                  <label class="field-label">{{ $t('SSE 回放方式') }}</label>
                  <div class="segmented">
                    <button :class="{ active: draft.sse_replay === 'burst' }" @click="draft.sse_replay = 'burst'">{{ $t('立即全部推送') }}</button>
                    <button :class="{ active: draft.sse_replay === 'interval' }" @click="draft.sse_replay = 'interval'">{{ $t('按原事件间隔') }}</button>
                  </div>
                  <p class="field-hint">{{ $t('首次请求会边转发边录制完整 SSE 流，断开前整体缓存；命中后按此方式回放。') }}</p>
                </div>
                <div v-if="draft.cache_enabled" class="setting span-2">
                  <label class="field-label">{{ $t('仅缓存这些状态码') }}</label>
                  <input :value="statusText" class="input mono" :placeholder="$t('留空 = 全部 2xx，例如 200, 203')"
                    @input="statusText = $event.target.value" @change="applyStatusText(statusText)" @keydown.enter="applyStatusText(statusText)">
                  <p class="field-hint">{{ $t('逗号分隔。空值表示仅缓存成功响应。') }}</p>
                </div>
              </div>

              <div class="advanced-section">
                <div class="advanced-section-head">
                  <div><h4>{{ $t('缓存 Key 组成') }}</h4><p>{{ $t('留空使用默认 Key。') }}</p></div>
                  <button class="btn btn-sm" @click="addKeyPart"><icon name="plus" :size="14"/>{{ $t('添加') }}</button>
                </div>
                <div v-if="!draft.key_parts.length" class="key-empty">
                  {{ $t('默认：方法 + 全部变量 + 最终 URL + Body 哈希 + 敏感透传 Header。') }}
                </div>
                <div v-else class="key-list">
                  <div v-for="(kp, i) in draft.key_parts" :key="i" class="key-row">
                    <select v-model="kp.source" class="select select-sm" @change="onKeySourceChange(kp)">
                      <option v-for="s in KEY_SOURCES" :key="s.value" :value="s.value">{{ $t(s.label) }}</option>
                    </select>
                    <input v-if="!keyInfo(kp.source).noName" v-model="kp.name" class="input input-sm mono" :placeholder="$t(keyInfo(kp.source).placeholder)">
                    <span v-else class="key-no-name">{{ $t('无需名称') }}</span>
                    <label class="check-line compact"><input type="checkbox" v-model="kp.required"><span>{{ $t('缺失时绕过') }}</span></label>
                    <button class="btn btn-ghost btn-icon btn-sm" @click="draft.key_parts.splice(i, 1)"><icon name="close" :size="14"/></button>
                  </div>
                </div>
              </div>

              <div class="advanced-actions">
                <button v-if="!isNew" class="btn btn-danger btn-sm" @click="removeRule"><icon name="trash" :size="14"/>{{ $t('删除规则') }}</button>
                <span class="muted tiny">{{ $t('保存与取消在页面底部的固定工具栏') }}</span>
              </div>
            </div>
          </section>
        </div>

        <footer class="editor-footer">
          <span class="footer-status" :class="valid ? 'ok' : 'bad'">
            <icon :name="valid ? 'checkCircle' : 'xCircle'" :size="15"/>
            {{ valid ? $t('规则可保存') : (errorCount ? $t('{n} 个错误需要修复', { n: errorCount }) : $t('等待校验')) }}
          </span>
          <span class="footer-hint">{{ modeInfo.label }} · {{ effectiveLocalPath }} · {{ $t('{n} 变量', { n: variables.length }) }} · {{ draft.cache_enabled ? $t('缓存 {ttl}', { ttl: draft.cache_ttl ? draft.cache_ttl + 's' : $t('永久') }) : $t('不缓存') }}</span>
          <div class="toolbar-spacer"></div>
          <button class="btn btn-primary btn-sm" :disabled="saving || validating" @click="save">
            <icon :name="saving ? 'refresh' : 'check'" :size="15" :class="{ spin: saving }"/>{{ saving ? $t('保存中') : $t('保存') }}
          </button>
          <button class="btn btn-sm" @click="back">{{ $t('取消') }}</button>
        </footer>
      </template>
    </template>

    <side-drawer :open="fbPickerOpen" :title="$t('从缓存选择默认响应')" :subtitle="$t('选中后会填充状态码、Headers 与 Body')" wide @close="fbPickerOpen = false">
      <template #eyebrow><span class="eyebrow">{{ $t('缓存条目') }}</span></template>
      <div class="search-box fb-search">
        <icon name="search" :size="16"/>
        <input v-model="fbQuery" class="search-input" :placeholder="$t('搜索 Key、目标 URL、规则名…')" @input="searchFallback">
        <button v-if="fbQuery" class="search-clear" @click="fbQuery = ''; loadFallbackEntries()" :title="$t('清空')"><icon name="close" :size="13"/></button>
      </div>
      <div v-if="fbError" class="alert alert-error"><icon name="alert" :size="17"/><span>{{ fbError }}</span></div>
      <div v-if="fbLoading" class="drawer-loading"><span class="spinner"></span><span>{{ $t('读取缓存条目…') }}</span></div>
      <div v-else-if="!fbEntries.length" class="card-empty">
        <empty-state icon="database" :title="$t('没有可用缓存')" :description="$t('先通过规则代理请求并产生缓存条目，再回来挑选。')"/>
      </div>
      <div v-else class="table-wrap fb-table">
        <table class="table">
          <thead><tr><th>{{ $t('状态') }}</th><th>{{ $t('方法') }}</th><th>{{ $t('规则 / Key') }}</th><th class="num">{{ $t('大小') }}</th><th>{{ $t('创建') }}</th><th></th></tr></thead>
          <tbody>
            <tr v-for="e in fbEntries" :key="e.key_hash" class="clickable" @click="pickFallback(e)">
              <td><status-badge :status="e.status"/></td>
              <td><method-badge :method="e.method"/></td>
              <td class="key-cell">
                <span class="cell-strong">{{ $name(e.rule_name || '—') }}</span>
                <code class="mono sub" :title="e.key_display">{{ truncate(e.key_display || e.target_url, 58) }}</code>
              </td>
              <td class="num muted">{{ fmtBytes(e.body_size) }}</td>
              <td class="muted small nowrap">{{ fmtRelative(e.created_at) }}</td>
              <td class="row-actions"><span class="btn btn-sm btn-ghost">{{ $t('选用') }}</span></td>
            </tr>
          </tbody>
        </table>
      </div>
      <template #footer>
        <span class="muted small">{{ $t('共 {n} 条', { n: fbEntries.length }) }}</span>
        <div class="toolbar-spacer"></div>
        <button class="btn" @click="fbPickerOpen = false">{{ $t('关闭') }}</button>
      </template>
    </side-drawer>

    <teleport to="body">
      <div v-if="importOpen" class="modal-backdrop" @click.self="closeImport">
        <div class="modal-panel card import-modal" role="dialog" aria-modal="true">
          <header class="modal-panel-head">
            <div>
              <span class="eyebrow">{{ $t('上游请求') }}</span>
              <h3>{{ importMeta.title }}</h3>
            </div>
            <button class="btn btn-ghost btn-icon" @click="closeImport" :title="$t('关闭')"><icon name="close" :size="16"/></button>
          </header>
          <div class="modal-panel-body">
            <p class="field-hint">{{ importMeta.hint }}</p>
            <textarea v-model="importText" class="code-input import-code" spellcheck="false"
              :placeholder="importMeta.placeholder"></textarea>
            <label v-if="importKind === 'curl' && curlCandidates.length > 1" class="field-block">
              <span class="field-label">{{ $t('检测到 {n} 条 curl，选择要导入的一条', { n: curlCandidates.length }) }}</span>
              <select v-model.number="importPick" class="select">
                <option v-for="(c, i) in curlCandidates" :key="i" :value="i">{{ i + 1 }}. {{ c.method }} {{ truncate(c.url, 110) }}</option>
              </select>
            </label>
            <label v-if="importKind === 'curl'" class="field-block">
              <span class="field-label">{{ $t('手动指定 URL（识别失败时填写）') }}</span>
              <input v-model="importURL" class="input mono" placeholder="https://api.example.com/v1/users/\${id}" spellcheck="false">
            </label>
            <div v-if="importError" class="alert alert-error"><icon name="alert" :size="17"/><span>{{ importError }}</span></div>
          </div>
          <footer class="modal-panel-foot">
            <button class="btn" @click="closeImport">{{ $t('取消') }}</button>
            <button class="btn btn-primary" :disabled="!importText.trim()" @click="applyImport">
              <icon name="check" :size="15"/>{{ $t('写入配置') }}
            </button>
          </footer>
        </div>
      </div>
    </teleport>

    <div v-if="acOpen" class="var-autocomplete" :style="acStyle" @mousedown.prevent>
      <div class="var-ac-head">
        <span>{{ $t('插入变量') }}</span>
        <span v-if="acPrefix" class="mono">{{ acPrefix }}</span>
      </div>
      <button v-for="(item, i) in acItems" :key="item.name" type="button" class="var-ac-item"
        :class="{ active: i === acIndex }" @mouseenter="acIndex = i" @mousedown.prevent="pickVar(item)">
        <code class="mono">{{ '$' + '{' + item.name + '}' }}</code>
        <small :class="{ 'var-ac-new': item.isNew }">{{ item.isNew ? $t('新建') : item.tag }}</small>
      </button>
      <div v-if="!acItems.length" class="var-ac-empty">{{ $t('继续输入以新建变量') }}</div>
    </div>
  </div>`,
};
