/* 管理 API 与调试请求 */

import { t } from './i18n.js';

const BASE = 'api';

/* 管理端令牌：启动时若带了 -admin-token（或 MOCK_ADMIN_TOKEN），
   /admin/api/* 会返回 401，这里提示输入并把令牌存到 localStorage + Cookie
   （Cookie 让直接打开的下载链接也能带上凭据）。未启用令牌时下面的逻辑完全不介入。 */
const TOKEN_KEY = 'mock_admin_token';

function adminToken() {
  try { return localStorage.getItem(TOKEN_KEY) || ''; } catch { return ''; }
}

export function setAdminToken(token) {
  const value = String(token || '').trim();
  try {
    if (value) localStorage.setItem(TOKEN_KEY, value);
    else localStorage.removeItem(TOKEN_KEY);
  } catch { /* 忽略：隐私模式下无法写 localStorage */ }
  document.cookie = value
    ? `${TOKEN_KEY}=${encodeURIComponent(value)}; path=/; SameSite=Lax`
    : `${TOKEN_KEY}=; path=/; Max-Age=0; SameSite=Lax`;
}

export function getAdminToken() {
  return adminToken();
}

/* 401 时询问令牌；同一页面会话内只问一次，取消后不再打扰。 */
let tokenPrompted = false;

function promptAdminToken() {
  if (tokenPrompted) return false;
  tokenPrompted = true;
  const input = window.prompt(t('管理端已启用令牌，请输入启动参数 -admin-token（或环境变量 MOCK_ADMIN_TOKEN）的值：'));
  if (!input || !input.trim()) return false;
  setAdminToken(input);
  return true;
}

/* 需要直接 fetch（上传/下载）时使用的鉴权头。 */
function authHeaders() {
  const token = adminToken();
  return token ? { Authorization: 'Bearer ' + token } : {};
}

async function request(path, { method = 'GET', body, headers } = {}) {
  const init = { method, headers: { ...(headers || {}) } };
  const token = adminToken();
  if (token) init.headers['Authorization'] = 'Bearer ' + token;
  if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(BASE + path, init);
  } catch (e) {
    throw new Error(t('无法连接管理接口：{msg}', { msg: e.message }));
  }
  if (res.status === 401 && promptAdminToken()) {
    return request(path, { method, body, headers });
  }
  const text = await res.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch { data = text; }
  }
  if (!res.ok) {
    const msg = (data && (data.error || data.message)) || (typeof data === 'string' ? data : '') || `HTTP ${res.status}`;
    const err = new Error(msg);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

export const api = {
  stats: () => request('/stats'),

  groups: () => request('/groups'),
  createGroup: (group) => request('/groups', { method: 'POST', body: group }),
  updateGroup: (id, group) => request('/groups/' + encodeURIComponent(id), { method: 'PUT', body: group }),
  deleteGroup: (id) => request('/groups/' + encodeURIComponent(id), { method: 'DELETE' }),
  groupCachePreview: (id, targetDbId = '') => request(
    '/groups/' + encodeURIComponent(id) + '/cache-preview' + (targetDbId ? '?target_db_id=' + encodeURIComponent(targetDbId) : ''),
  ),
  migrateGroupDB: (id, targetDbId) => request('/groups/' + encodeURIComponent(id) + '/migrate-db', {
    method: 'POST', body: { target_db_id: targetDbId || '' },
  }),

  config: () => request('/config'),
  updateConfig: (payload) => request('/config', { method: 'PUT', body: payload }),
  clearAdminToken: () => request('/config/clear-token', { method: 'POST' }),
  sqliteDBs: () => request('/sqlite-dbs'),
  createSQLiteDB: (payload) => request('/sqlite-dbs', { method: 'POST', body: payload }),
  deleteSQLiteDB: (id) => request('/sqlite-dbs/' + encodeURIComponent(id), { method: 'DELETE' }),
  setDefaultSQLiteDB: (id, confirm = false) => request('/sqlite-dbs/' + encodeURIComponent(id) + '/set-default', {
    method: 'POST', body: { confirm: !!confirm },
  }),
  defaultPreview: (id) => request('/sqlite-dbs/' + encodeURIComponent(id) + '/default-preview'),
  migrationState: () => request('/migrations'),
  resumeMigration: () => request('/migrations/resume', { method: 'POST', body: {} }),
  checkpointWAL: () => request('/maintenance/checkpoint', { method: 'POST', body: {} }),

  rules: () => request('/rules'),
  createRule: (rule) => request('/rules', { method: 'POST', body: rule }),
  updateRule: (id, rule) => request('/rules/' + encodeURIComponent(id), { method: 'PUT', body: rule }),
  deleteRule: (id) => request('/rules/' + encodeURIComponent(id), { method: 'DELETE' }),
  duplicateRule: (id, name = '', upstreamURL = '') => request('/rules/' + encodeURIComponent(id) + '/duplicate', {
    method: 'POST', body: { name, upstream_url: upstreamURL },
  }),
  validateRule: (rule) => request('/rules/validate', { method: 'POST', body: rule }),
  aiSchema: () => request('/ai/schema'),
  aiPreview: (payload) => request('/ai/preview', { method: 'POST', body: payload }),
  aiApply: (payload) => request('/ai/apply', { method: 'POST', body: payload }),
  datasets: () => request('/datasets'),
  datasetDetail: (id, limit = 50) => request('/datasets/' + encodeURIComponent(id) + '?limit=' + encodeURIComponent(limit)),
  createDataset: (payload) => request('/datasets', { method: 'POST', body: payload }),
  deleteDataset: (id, force = false) => request('/datasets/' + encodeURIComponent(id) + (force ? '?force=1' : ''), { method: 'DELETE' }),
  resetDataset: (id, payload = {}) => request('/datasets/' + encodeURIComponent(id) + '/reset', { method: 'POST', body: payload }),

  entries: ({ limit = 50, offset = 0, ruleId = '', method = '', q = '' } = {}) => {
    const p = new URLSearchParams({ limit: String(limit), offset: String(offset) });
    if (ruleId) p.set('rule_id', ruleId);
    if (method) p.set('method', method);
    if (q) p.set('q', q);
    return request('/entries?' + p.toString());
  },
  batchDeleteEntries: (payload) => request('/entries/batch-delete', { method: 'POST', body: payload }),
  entry: (hash) => request('/entries/' + encodeURIComponent(hash)),
  updateEntry: (hash, payload) => request('/entries/' + encodeURIComponent(hash), { method: 'PUT', body: payload }),
  updateEntrySSE: (hash, blocks, delays) => request('/entries/' + encodeURIComponent(hash) + '/sse', {
    method: 'PUT', body: { blocks, delays },
  }),
  entryVariants: (hash) => request('/entries/' + encodeURIComponent(hash) + '/variants'),
  variant: (hash, id) => request('/entries/' + encodeURIComponent(hash) + '/variants/' + encodeURIComponent(id)),
  createVariant: (hash, from = 'original', name = '') => request('/entries/' + encodeURIComponent(hash) + '/variants', {
    method: 'POST', body: { from, name },
  }),
  updateVariant: (hash, id, payload) => request('/entries/' + encodeURIComponent(hash) + '/variants/' + encodeURIComponent(id), {
    method: 'PUT', body: payload,
  }),
  deleteVariant: (hash, id) => request('/entries/' + encodeURIComponent(hash) + '/variants/' + encodeURIComponent(id), { method: 'DELETE' }),
  reorderVariants: (hash, ids) => request('/entries/' + encodeURIComponent(hash) + '/variants/reorder', {
    method: 'POST', body: { ids },
  }),
  deleteEntry: (hash) => request('/entries/' + encodeURIComponent(hash), { method: 'DELETE' }),
  copyEntry: (hash, vars) => request('/entries/' + encodeURIComponent(hash) + '/copy', {
    method: 'POST', body: { vars },
  }),
  flush: (ruleId = '') => request('/flush', { method: 'POST', body: ruleId ? { rule_id: ruleId } : {} }),

  exportPack: async (payload) => {
    let res;
    try {
      res = await fetch(BASE + '/export', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...authHeaders() },
        body: JSON.stringify(payload),
      });
    } catch (e) {
      throw new Error(t('无法连接管理接口：{msg}', { msg: e.message }));
    }
    if (!res.ok) {
      let msg = `HTTP ${res.status}`;
      try { const data = await res.json(); msg = data.error || msg; } catch { /* keep */ }
      throw new Error(msg);
    }
    return res.blob();
  },
  importPack: async (file) => {
    let res;
    try {
      res = await fetch(BASE + '/import', {
        method: 'POST',
        headers: { 'Content-Type': 'application/octet-stream', ...authHeaders() },
        body: file,
      });
    } catch (e) {
      throw new Error(t('无法连接管理接口：{msg}', { msg: e.message }));
    }
    const text = await res.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch { data = text; }
    }
    if (!res.ok) {
      const msg = (data && (data.error || data.message)) || (typeof data === 'string' ? data : '') || `HTTP ${res.status}`;
      throw new Error(msg);
    }
    return data;
  },

  logs: ({ limit = 20, offset = 0, q = '', method = '', cache = '' } = {}) => {
    const p = new URLSearchParams({ limit: String(limit), offset: String(offset) });
    if (q) p.set('q', q);
    if (method) p.set('method', method);
    if (cache) p.set('cache', cache);
    return request('/logs?' + p.toString());
  },
  clearLogs: () => request('/logs', { method: 'DELETE' }),
};

export async function sendRequest({ method, url, headers, body }) {
  const init = { method, headers: { ...(headers || {}) } };
  const m = String(method || 'GET').toUpperCase();
  if (body && m !== 'GET' && m !== 'HEAD') init.body = body;
  const t0 = performance.now();
  let res;
  try {
    res = await fetch(url, init);
  } catch (e) {
    const err = new Error(e.message || t('请求失败'));
    err.network = true;
    err.duration = performance.now() - t0;
    throw err;
  }
  const text = await res.text();
  const duration = performance.now() - t0;
  const headerRows = [];
  res.headers.forEach((value, name) => headerRows.push([name, value]));
  const size = new Blob([text]).size;
  return {
    ok: res.ok,
    status: res.status,
    statusText: res.statusText,
    headers: headerRows,
    body: text,
    duration,
    size,
    url: res.url || url,
    cache: res.headers.get('x-cache') || '',
    cacheKey: res.headers.get('x-cache-key') || '',
    contentType: res.headers.get('content-type') || '',
  };
}
